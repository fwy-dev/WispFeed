package notify

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"regexp"
	"time"

	"github.com/fwy-dev/WispFeed/internal/live"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
)

var mentionPattern = regexp.MustCompile(`(?:^|[^a-z0-9_])@([a-z0-9_]{3,20})`)

type repository struct {
	db  *gorm.DB
	rdb *redis.Client
}

func NewRepository(db *gorm.DB, rdb *redis.Client) Repository {
	return &repository{db: db, rdb: rdb}
}

// StoreLike 在同事务内按 (post_id, actor_id) 去重，并将同一帖子的未读点赞聚合折叠到单条通知行，避免爆款帖子引发通知风暴。
func (r *repository) StoreLike(ctx context.Context, a LikeArgs) (*Notice, error) {
	var notice *Notice
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// 使用事务级建议锁串行化同一帖子的点赞聚合，避免并发写入分裂出多条未读行
		if err := tx.Exec("select pg_advisory_xact_lock(7001, ?)", a.Post).Error; err != nil {
			return err
		}
		var recipient int64
		err := tx.Raw("select user_id from posts where id = ?", a.Post).Row().Scan(&recipient)
		if errors.Is(err, sql.ErrNoRows) || recipient == a.Liker {
			return nil
		}
		if err != nil {
			return err
		}
		var actor string
		if err := tx.Raw("select handle from users where id = ?", a.Liker).Row().Scan(&actor); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil
			}
			return err
		}

		// 同一用户对同一帖子的点赞只计入一次通知（兼容重试与重复投递）
		dedup := tx.Exec(`
			insert into notification_like_actors (post_id, actor_id)
			values (?, ?)
			on conflict do nothing`, a.Post, a.Liker)
		if dedup.Error != nil {
			return dedup.Error
		}
		if dedup.RowsAffected == 0 {
			return nil
		}

		// 若该帖已有一条未读点赞通知，则原地聚合折叠（保留最近 3 位点赞者）
		var existing struct {
			ID           int64
			ActorCount   int
			RecentActors []byte
		}
		res := tx.Raw(`
			select id, actor_count, recent_actors
			from notifications
			where user_id = ? and post_id = ? and kind = 'like' and read_at is null
			order by id desc
			limit 1
			for update`, recipient, a.Post).Scan(&existing)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected > 0 {
			var recent []string
			_ = json.Unmarshal(existing.RecentActors, &recent)
			nextRecent := prependActor(recent, actor, 3)
			nextJSON, _ := json.Marshal(nextRecent)
			nextCount := existing.ActorCount + 1
			if err := tx.Exec(`
				update notifications
				set actor_id = ?, actor_count = ?, recent_actors = ?::jsonb, created_at = now()
				where id = ?`, a.Liker, nextCount, string(nextJSON), existing.ID).Error; err != nil {
				return err
			}
			notice = &Notice{
				ID:         existing.ID,
				Recipient:  recipient,
				PostID:     a.Post,
				Kind:       Like,
				Actor:      actor,
				ActorCount: nextCount,
			}
			return nil
		}

		initialJSON, _ := json.Marshal([]string{actor})
		var id int64
		if err := tx.Raw(`
			insert into notifications (user_id, kind, actor_id, post_id, actor_count, recent_actors)
			values (?, 'like', ?, ?, 1, ?::jsonb)
			returning id`, recipient, a.Liker, a.Post, string(initialJSON)).Row().Scan(&id); err != nil {
			return err
		}
		notice = &Notice{
			ID:         id,
			Recipient:  recipient,
			PostID:     a.Post,
			Kind:       Like,
			Actor:      actor,
			ActorCount: 1,
		}
		return nil
	})
	return notice, err
}

func prependActor(existing []string, actor string, limit int) []string {
	out := make([]string, 0, min(len(existing)+1, limit))
	out = append(out, actor)
	for _, h := range existing {
		if h == actor {
			continue
		}
		out = append(out, h)
		if len(out) >= limit {
			break
		}
	}
	return out
}

// 关注通知：不通知自己，且对同一对关注者去重。
func (r *repository) StoreFollow(ctx context.Context, a FollowArgs) (*Notice, error) {
	if a.Follower == a.Followee || a.Follower < 1 || a.Followee < 1 {
		return nil, nil
	}
	var id int64
	var actor string
	err := r.db.WithContext(ctx).Raw(`
		with told as (
			insert into notifications (user_id, kind, actor_id)
			select ?, 'follow', ?
			where exists (select 1 from follows where follower_id = ? and followee_id = ?)
			on conflict (user_id, actor_id) where kind = 'follow' do nothing
			returning id
		)
		select told.id, a.handle from told join users a on a.id = ?`,
		a.Followee, a.Follower, a.Follower, a.Followee, a.Follower).Row().Scan(&id, &actor)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &Notice{ID: id, Recipient: a.Followee, Kind: Follow, Actor: actor}, nil
}

func extractMentions(body string) []string {
	matches := mentionPattern.FindAllStringSubmatch(body, -1)
	if len(matches) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(matches))
	out := make([]string, 0, min(len(matches), 10))
	for _, m := range matches {
		h := m[1]
		if seen[h] {
			continue
		}
		seen[h] = true
		out = append(out, h)
		if len(out) == 10 {
			break
		}
	}
	return out
}

// 为评论、回复和评论内 @提及 写入通知；同一评论不会对同一接收者重复发多条通知。
func (r *repository) StoreComment(ctx context.Context, a CommentArgs) ([]Notice, error) {
	type srcRow struct {
		CommentID     int64
		PostID        int64
		ActorID       int64
		Actor         string
		PostAuthorID  int64
		ReplyToUserID *int64
		Body          string
	}
	var src srcRow
	res := r.db.WithContext(ctx).Raw(`
		select c.id as comment_id, c.post_id, c.user_id as actor_id, a.handle as actor,
			p.user_id as post_author_id, c.reply_to_user_id, c.body
		from comments c
		join posts p on p.id = c.post_id
		join users a on a.id = c.user_id
		where c.id = ?`, a.Comment).Scan(&src)
	if res.Error != nil || res.RowsAffected == 0 {
		return nil, res.Error
	}

	type row struct {
		ID        int64
		Recipient int64
		PostID    int64
		CommentID int64
		Kind      string
	}
	var rows []row
	err := r.db.WithContext(ctx).Raw(`
		with targets as (
			select c.reply_to_user_id as user_id, 'reply'::text as kind, c.user_id as actor_id, c.post_id, c.id as comment_id
			from comments c
			where c.id = ? and c.reply_to_user_id is not null and c.reply_to_user_id <> c.user_id
			union all
			select p.user_id as user_id, 'comment'::text as kind, c.user_id as actor_id, c.post_id, c.id as comment_id
			from comments c
			join posts p on p.id = c.post_id
			where c.id = ? and p.user_id <> c.user_id
			  and (c.reply_to_user_id is null or c.reply_to_user_id <> p.user_id)
		)
		insert into notifications (user_id, kind, actor_id, post_id, comment_id)
		select user_id, kind, actor_id, post_id, comment_id from targets
		on conflict (user_id, comment_id, kind) where comment_id is not null do nothing
		returning id, user_id as recipient, post_id, comment_id, kind`,
		a.Comment, a.Comment).Scan(&rows).Error
	if err != nil {
		return nil, err
	}

	// 解析评论正文中的 @handle 并排除评论者本人和已收到 reply/comment 通知的接收者
	if handles := extractMentions(src.Body); len(handles) > 0 {
		exclude := []int64{src.ActorID}
		if src.ReplyToUserID != nil {
			exclude = append(exclude, *src.ReplyToUserID)
		}
		if src.PostAuthorID != src.ActorID {
			exclude = append(exclude, src.PostAuthorID)
		}
		var mentionRows []row
		err = r.db.WithContext(ctx).Raw(`
			insert into notifications (user_id, kind, actor_id, post_id, comment_id)
			select u.id, 'mention', ?, ?, ?
			from users u
			where u.handle in ? and u.id not in ?
			on conflict (user_id, comment_id) where kind = 'mention' and comment_id is not null do nothing
			returning id, user_id as recipient, post_id, comment_id, kind`,
			src.ActorID, src.PostID, src.CommentID, handles, exclude).Scan(&mentionRows).Error
		if err != nil {
			return nil, err
		}
		rows = append(rows, mentionRows...)
	}

	notices := make([]Notice, 0, len(rows))
	for _, item := range rows {
		cid := item.CommentID
		notices = append(notices, Notice{
			ID:        item.ID,
			Recipient: item.Recipient,
			PostID:    item.PostID,
			CommentID: &cid,
			Kind:      item.Kind,
			Actor:     src.Actor,
		})
	}
	return notices, nil
}

func (r *repository) Publish(ctx context.Context, user int64, e live.Event) error {
	return live.Publish(ctx, r.rdb, user, e)
}

func (r *repository) Since(ctx context.Context, user, after int64) ([]Notification, error) {
	var notes []Notification
	err := r.db.WithContext(ctx).Table("notifications n").
		Select("n.id, n.kind, a.handle as actor, n.actor_count, coalesce(n.post_id, 0) as post_id, n.comment_id").
		Joins("join users a on a.id = n.actor_id").
		Where("n.user_id = ? AND n.id > ?", user, after).
		Order("n.id").Scan(&notes).Error
	return notes, err
}

func (r *repository) List(ctx context.Context, user, cursor int64, count int) ([]Notification, error) {
	type listRow struct {
		ID              int64
		Kind            string
		Actor           string
		ActorCount      int
		RecentActorsRaw []byte `gorm:"column:recent_actors"`
		PostID          int64
		CommentID       *int64
		CommentBody     string
		CreatedAt       time.Time
		ReadAt          *time.Time
		Unread          bool
		Body            string
	}
	rows := []listRow{}
	err := r.db.WithContext(ctx).Raw(`
		select n.id, n.kind, a.handle as actor, n.actor_count, n.recent_actors,
			coalesce(n.post_id, 0) as post_id,
			n.comment_id, coalesce(c.body, '') as comment_body, n.created_at, n.read_at,
			n.read_at is null as unread, coalesce(p.body, '') as body
		from notifications n
		join users a on a.id = n.actor_id
		left join posts p on p.id = n.post_id
		left join comments c on c.id = n.comment_id
		where n.user_id = ? and n.id < ?
		order by n.id desc
		limit ?`, user, cursor, count).Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	list := make([]Notification, len(rows))
	for i, row := range rows {
		var recent []string
		if len(row.RecentActorsRaw) > 0 {
			_ = json.Unmarshal(row.RecentActorsRaw, &recent)
		}
		list[i] = Notification{
			ID:           row.ID,
			Kind:         row.Kind,
			Actor:        row.Actor,
			ActorCount:   row.ActorCount,
			RecentActors: recent,
			PostID:       row.PostID,
			CommentID:    row.CommentID,
			CommentBody:  row.CommentBody,
			CreatedAt:    row.CreatedAt,
			ReadAt:       row.ReadAt,
			Unread:       row.Unread,
			Body:         row.Body,
		}
	}
	return list, nil
}

func (r *repository) Unread(ctx context.Context, user int64, limit int) (int, error) {
	var n int
	err := r.db.WithContext(ctx).Raw(`
		select count(*) from (
			select 1
			from notifications
			where user_id = ? and read_at is null
			limit ?
		) unseen`, user, limit).Row().Scan(&n)
	return n, err
}

// 批量已读：将不超过 upTo 的通知逐条写入 read_at，并同步推进 seen_notification。
func (r *repository) Read(ctx context.Context, user, upTo int64) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec(`
			update notifications
			set read_at = now()
			where user_id = ? and id <= ? and read_at is null`, user, upTo).Error; err != nil {
			return err
		}
		return tx.Exec(`
			update users
			set seen_notification = greatest(seen_notification, (
				select coalesce(max(id), 0) from notifications where user_id = ? and id <= ?))
			where id = ?`, user, upTo, user).Error
	})
}

func (r *repository) ReadAll(ctx context.Context, user int64) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec(`
			update notifications
			set read_at = now()
			where user_id = ? and read_at is null`, user).Error; err != nil {
			return err
		}
		return tx.Exec(`
			update users
			set seen_notification = greatest(seen_notification, (
				select coalesce(max(id), 0) from notifications where user_id = ?))
			where id = ?`, user, user).Error
	})
}

// 逐条已读：只更新指定通知，保留其他未读通知不变。
func (r *repository) ReadOne(ctx context.Context, user, id int64) error {
	res := r.db.WithContext(ctx).Exec(`
		update notifications
		set read_at = coalesce(read_at, now())
		where id = ? and user_id = ?`, id, user)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return ErrNotFound
	}
	return nil
}
