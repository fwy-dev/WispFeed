package posts

import (
	"context"
	"database/sql"
	"encoding/json"

	"github.com/fwy-dev/WispFeed/internal/jobs"
	"github.com/fwy-dev/WispFeed/internal/platform/replica"
	"github.com/fwy-dev/WispFeed/internal/timeline"
	"gorm.io/gorm"
)

type repository struct {
	db    *gorm.DB
	reads *replica.Reads
	cache *EntityCache
}

func NewRepository(db *gorm.DB, reads *replica.Reads) Repository {
	return &repository{db: db, reads: reads}
}

// NewCachedRepository 创建接入 L1/L2/L3 实体缓存的帖子仓库。
func NewCachedRepository(db *gorm.DB, reads *replica.Reads, ec *EntityCache) Repository {
	return &repository{db: db, reads: reads, cache: ec}
}

// 唯一索引在绑定附件之前裁决并发请求。只有插入成功的事务才能认领附件、入队。
func (r *repository) SaveWithFanOut(ctx context.Context, post *Post, requestID *string, mediaIDs ...int64) (bool, error) {
	created := false
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		err := tx.Raw(`
            insert into posts(user_id, body, client_request_id) values (?, ?, ?)
            on conflict (user_id, client_request_id) where client_request_id is not null
            do nothing returning id, created_at`, post.UserID, post.Body, requestID).Row().Scan(&post.ID, &post.CreatedAt)
		if err == sql.ErrNoRows {
			return replayPost(tx, post, requestID, mediaIDs)
		}
		if err != nil {
			return err
		}
		created = true
		if len(mediaIDs) > 0 {
			// 一次绑定全部附件。并发等待后重新检查归属和绑定状态，数量不符则全部回滚
			ids, err := json.Marshal(mediaIDs)
			if err != nil {
				return err
			}
			result := tx.Raw(`
				with claimed as (
					update post_media m
					set post_id = ?, position = selected.ord - 1
					from jsonb_array_elements_text(?::jsonb) with ordinality as selected(id, ord)
					where m.id = selected.id::bigint and m.user_id = ?
					  and m.post_id is null and m.status = ?
					returning m.*
				)
				select * from claimed order by position`,
				post.ID, string(ids), post.UserID, MediaReady).Scan(&post.Media)
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected != int64(len(mediaIDs)) {
				return ErrInvalidMedia
			}
		}
		args := timeline.FanOutArgs{Author: post.UserID, Post: post.ID}
		return jobs.Enqueue(ctx, tx, timeline.FanOut, args)
	})
	// 发布前读者可能已查询过这个顺序 ID。提交后清除两层空值缓存。
	if created && err == nil && r.cache != nil {
		r.cache.InvalidatePost(ctx, post.ID)
	}
	return created && err == nil, err
}

// READ COMMITTED 下用下一条语句读取刚提交的胜出记录，并锁住父行，避免读取附件期间删帖。
func replayPost(tx *gorm.DB, post *Post, requestID *string, mediaIDs []int64) error {
	err := tx.Raw(`select id, created_at from posts
        where user_id = ? and client_request_id = ? and body = ? for key share`,
		post.UserID, requestID, post.Body).Row().Scan(&post.ID, &post.CreatedAt)
	if err == sql.ErrNoRows {
		return ErrRequestConflict
	}
	if err != nil {
		return err
	}
	if err := tx.Where("post_id = ?", post.ID).Order("position").Find(&post.Media).Error; err != nil {
		return err
	}
	if len(post.Media) != len(mediaIDs) {
		return ErrRequestConflict
	}
	for i, m := range post.Media {
		if m.ID != mediaIDs[i] {
			return ErrRequestConflict
		}
	}
	return nil
}

func (r *repository) List(ctx context.Context, me int64, handle string, cursor int64, count int) ([]Listed, error) {
	// 先查作者 ID，便于数据库按索引顺序读取指定数量的帖子
	posts := []Listed{}
	db := r.reads.For(ctx, me)
	err := db.WithContext(ctx).Raw(`
		select p.id, p.user_id, p.body, p.created_at, u.handle,
			case when u.avatar_key is not null and u.avatar_key <> '' then '/' || u.avatar_key else '' end as avatar_url,
			p.likes_count as likes, p.comments_count as comments,
			case when ? > 0 then exists (select 1 from likes where post_id = p.id and user_id = ?) else false end as liked
		from posts p
		join users u on u.id = p.user_id
		where p.user_id = (select id from users where handle = ?) and p.id < ?
		order by p.id desc
		limit ?`, me, me, handle, cursor, count).Scan(&posts).Error
	if err != nil {
		return nil, err
	}
	return r.withAttachments(ctx, db, posts)
}

func (r *repository) Latest(ctx context.Context, me int64, cursor int64, count int) ([]Listed, error) {
	posts := []Listed{}
	db := r.reads.For(ctx, me)
	err := db.WithContext(ctx).Raw(`
		select p.id, p.user_id, p.body, p.created_at, u.handle,
			case when u.avatar_key is not null and u.avatar_key <> '' then '/' || u.avatar_key else '' end as avatar_url,
			p.likes_count as likes, p.comments_count as comments,
			case when ? > 0 then exists (select 1 from likes where post_id = p.id and user_id = ?) else false end as liked
		from posts p
		join users u on u.id = p.user_id
		where p.id < ?
		order by p.id desc
		limit ?`, me, me, cursor, count).Scan(&posts).Error
	if err != nil {
		return nil, err
	}
	return r.withAttachments(ctx, db, posts)
}

// ListVideos 仅返回带有至少一个已就绪视频附件的帖子，按 ID 倒序游标分页。
func (r *repository) ListVideos(ctx context.Context, me int64, cursor int64, count int) ([]Listed, error) {
	posts := []Listed{}
	db := r.reads.For(ctx, me)
	err := db.WithContext(ctx).Raw(`
		select p.id, p.user_id, p.body, p.created_at, u.handle,
			case when u.avatar_key is not null and u.avatar_key <> '' then '/' || u.avatar_key else '' end as avatar_url,
			p.likes_count as likes, p.comments_count as comments,
			case when ? > 0 then exists (select 1 from likes where post_id = p.id and user_id = ?) else false end as liked
		from posts p
		join users u on u.id = p.user_id
		where p.id < ?
		  and exists (
		      select 1 from post_media pm
		      where pm.post_id = p.id and pm.media_type = ? and pm.status = ?
		  )
		order by p.id desc
		limit ?`, me, me, cursor, MediaVideo, MediaReady, count).Scan(&posts).Error
	if err != nil {
		return nil, err
	}
	return r.withAttachments(ctx, db, posts)
}

// ListLiked 按帖子 ID 倒序查询当前用户赞过的帖子，并复用三级缓存回填详情。
func (r *repository) ListLiked(ctx context.Context, me int64, cursor int64, count int) ([]Listed, error) {
	var ids []int64
	db := r.reads.For(ctx, me)
	err := db.WithContext(ctx).Raw(`
		select post_id
		from likes
		where user_id = ? and post_id < ?
		order by post_id desc
		limit ?`, me, cursor, count).Scan(&ids).Error
	if err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return []Listed{}, nil
	}
	return r.ByIDs(ctx, me, ids)
}

// MostLiked 使用 (likes_count, id) 元组比较实现双字段游标分页。
func (r *repository) MostLiked(ctx context.Context, me int64, cursor *LikesCursor, count int) ([]Listed, error) {
	posts := []Listed{}
	db := r.reads.For(ctx, me)
	var err error
	if cursor == nil {
		err = db.WithContext(ctx).Raw(`
			select p.id, p.user_id, p.body, p.created_at, u.handle,
				case when u.avatar_key is not null and u.avatar_key <> '' then '/' || u.avatar_key else '' end as avatar_url,
				p.likes_count as likes, p.comments_count as comments,
				case when ? > 0 then exists (select 1 from likes where post_id = p.id and user_id = ?) else false end as liked
			from posts p
			join users u on u.id = p.user_id
			order by p.likes_count desc, p.id desc
			limit ?`, me, me, count).Scan(&posts).Error
	} else {
		err = db.WithContext(ctx).Raw(`
			select p.id, p.user_id, p.body, p.created_at, u.handle,
				case when u.avatar_key is not null and u.avatar_key <> '' then '/' || u.avatar_key else '' end as avatar_url,
				p.likes_count as likes, p.comments_count as comments,
				case when ? > 0 then exists (select 1 from likes where post_id = p.id and user_id = ?) else false end as liked
			from posts p
			join users u on u.id = p.user_id
			where (p.likes_count, p.id) < (?, ?)
			order by p.likes_count desc, p.id desc
			limit ?`, me, me, cursor.Likes, cursor.ID, count).Scan(&posts).Error
	}
	if err != nil {
		return nil, err
	}
	return r.withAttachments(ctx, db, posts)
}

func (r *repository) ByIDs(ctx context.Context, me int64, ids []int64) ([]Listed, error) {
	if len(ids) == 0 {
		return []Listed{}, nil
	}
	db := r.reads.For(ctx, me)
	if r.cache != nil {
		return r.hydrateCached(ctx, db, me, ids)
	}
	rows := []Listed{}
	err := db.WithContext(ctx).Raw(`
		select p.id, p.user_id, p.body, p.created_at, u.handle,
			case when u.avatar_key is not null and u.avatar_key <> '' then '/' || u.avatar_key else '' end as avatar_url,
			p.likes_count as likes, p.comments_count as comments,
			case when ? > 0 then exists (select 1 from likes where post_id = p.id and user_id = ?) else false end as liked
		from posts p
		join users u on u.id = p.user_id
		where p.id in ?`, me, me, ids).Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	rows, err = r.withAttachments(ctx, db, rows)
	if err != nil {
		return nil, err
	}
	byID := make(map[int64]Listed, len(rows))
	for _, row := range rows {
		byID[row.ID] = row
	}
	ordered := make([]Listed, 0, len(rows))
	for _, id := range ids {
		if item, ok := byID[id]; ok {
			ordered = append(ordered, item)
		}
	}
	return ordered, nil
}

func (r *repository) Get(ctx context.Context, me, id int64) (Listed, error) {
	db := r.reads.For(ctx, me)
	if r.cache != nil {
		post, found, err := r.cache.posts.Get(ctx, id, func(c context.Context, pid int64) (CachedPost, bool, error) {
			loaded, err := r.loadPostEntities(c, r.db, []int64{pid})
			if err != nil {
				return CachedPost{}, false, err
			}
			got, ok := loaded[pid]
			return got, ok, nil
		})
		if err != nil {
			return Listed{}, err
		}
		if !found {
			return Listed{}, ErrNoPost
		}
		author, _, err := r.cache.users.Get(ctx, post.UserID, func(c context.Context, uid int64) (AuthorBrief, bool, error) {
			loaded, err := r.loadAuthors(c, r.db, []int64{uid})
			if err != nil {
				return AuthorBrief{}, false, err
			}
			got, ok := loaded[uid]
			return got, ok, nil
		})
		if err != nil {
			return Listed{}, err
		}
		likedMap, err := r.loadLikedSet(ctx, db, me, []int64{post.ID})
		if err != nil {
			return Listed{}, err
		}
		return Listed{
			Published: post.Published,
			Handle:    author.Handle,
			AvatarURL: author.AvatarURL,
			Likes:     post.Likes,
			Liked:     likedMap[post.ID],
			Comments:  post.Comments,
		}, nil
	}
	var post Listed
	res := db.WithContext(ctx).Raw(`
		select p.id, p.user_id, p.body, p.created_at, u.handle,
			case when u.avatar_key is not null and u.avatar_key <> '' then '/' || u.avatar_key else '' end as avatar_url,
			p.likes_count as likes, p.comments_count as comments,
			case when ? > 0 then exists (select 1 from likes where post_id = p.id and user_id = ?) else false end as liked
		from posts p
		join users u on u.id = p.user_id
		where p.id = ?`, me, me, id).Scan(&post)
	if res.Error != nil {
		return Listed{}, res.Error
	}
	if res.RowsAffected == 0 {
		return Listed{}, ErrNoPost
	}
	attachments, err := LoadAttachments(ctx, db, []int64{post.ID})
	if err != nil {
		return Listed{}, err
	}
	post.Attachments = attachments[post.ID]
	return post, nil
}

// 共享实体从主库回填，防止把副本延迟放大为数分钟的缓存陈旧。
// hydrateCached 通过三级缓存批量装配帖子实体、作者资料，并按当前访问者叠加 liked 状态。
func (r *repository) hydrateCached(ctx context.Context, db *gorm.DB, me int64, ids []int64) ([]Listed, error) {
	postMap, err := r.cache.posts.GetMany(ctx, ids, func(c context.Context, missing []int64) (map[int64]CachedPost, error) {
		return r.loadPostEntities(c, r.db, missing)
	})
	if err != nil {
		return nil, err
	}
	if len(postMap) == 0 {
		return []Listed{}, nil
	}
	userIDs := make([]int64, 0, len(postMap))
	existingPostIDs := make([]int64, 0, len(postMap))
	for _, id := range ids {
		if p, ok := postMap[id]; ok {
			userIDs = append(userIDs, p.UserID)
			existingPostIDs = append(existingPostIDs, p.ID)
		}
	}
	authorMap, err := r.cache.users.GetMany(ctx, userIDs, func(c context.Context, missing []int64) (map[int64]AuthorBrief, error) {
		return r.loadAuthors(c, r.db, missing)
	})
	if err != nil {
		return nil, err
	}
	likedMap, err := r.loadLikedSet(ctx, db, me, existingPostIDs)
	if err != nil {
		return nil, err
	}
	ordered := make([]Listed, 0, len(existingPostIDs))
	for _, id := range ids {
		p, ok := postMap[id]
		if !ok {
			continue
		}
		author := authorMap[p.UserID]
		ordered = append(ordered, Listed{
			Published: p.Published,
			Handle:    author.Handle,
			AvatarURL: author.AvatarURL,
			Likes:     p.Likes,
			Liked:     likedMap[p.ID],
			Comments:  p.Comments,
		})
	}
	return ordered, nil
}

func (r *repository) loadPostEntities(ctx context.Context, db *gorm.DB, ids []int64) (map[int64]CachedPost, error) {
	if len(ids) == 0 {
		return map[int64]CachedPost{}, nil
	}
	rows := []CachedPost{}
	err := db.WithContext(ctx).Raw(`
		select p.id, p.user_id, p.body, p.created_at,
			p.likes_count as likes, p.comments_count as comments
		from posts p
		where p.id in ?`, ids).Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	foundIDs := make([]int64, len(rows))
	for i, row := range rows {
		foundIDs[i] = row.ID
	}
	attachments, err := LoadAttachments(ctx, db, foundIDs)
	if err != nil {
		return nil, err
	}
	out := make(map[int64]CachedPost, len(rows))
	for _, row := range rows {
		row.Attachments = attachments[row.ID]
		if row.Attachments == nil {
			row.Attachments = []Attachment{}
		}
		out[row.ID] = row
	}
	return out, nil
}

func (r *repository) loadAuthors(ctx context.Context, db *gorm.DB, userIDs []int64) (map[int64]AuthorBrief, error) {
	if len(userIDs) == 0 {
		return map[int64]AuthorBrief{}, nil
	}
	rows := []AuthorBrief{}
	err := db.WithContext(ctx).Raw(`
		select id, handle,
			case when avatar_key is not null and avatar_key <> '' then '/' || avatar_key else '' end as avatar_url
		from users
		where id in ?`, userIDs).Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	out := make(map[int64]AuthorBrief, len(rows))
	for _, row := range rows {
		out[row.ID] = row
	}
	return out, nil
}

func (r *repository) loadLikedSet(ctx context.Context, db *gorm.DB, viewer int64, postIDs []int64) (map[int64]bool, error) {
	out := make(map[int64]bool)
	if viewer <= 0 || len(postIDs) == 0 {
		return out, nil
	}
	var likedIDs []int64
	err := db.WithContext(ctx).Raw(
		`select post_id from likes where user_id = ? and post_id in ?`,
		viewer, postIDs,
	).Scan(&likedIDs).Error
	if err != nil {
		return nil, err
	}
	for _, id := range likedIDs {
		out[id] = true
	}
	return out, nil
}

func (r *repository) withAttachments(ctx context.Context, db *gorm.DB, posts []Listed) ([]Listed, error) {
	ids := make([]int64, len(posts))
	for i, p := range posts {
		ids[i] = p.ID
	}
	attachments, err := LoadAttachments(ctx, db, ids)
	if err != nil {
		return nil, err
	}
	for i, p := range posts {
		posts[i].Attachments = attachments[p.ID]
	}
	return posts, nil
}

// 作者检查和删除使用同一条语句，避免先查后删的竞态。
func (r *repository) Delete(ctx context.Context, author, id int64) error {
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		result := tx.Where("id = ? AND user_id = ?", id, author).Delete(&Post{})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return ErrNoPost
		}
		return tx.Exec("delete from like_deltas where post_id = ?", id).Error
	})
	if err == nil && r.cache != nil {
		r.cache.InvalidatePost(ctx, id)
	}
	return err
}
