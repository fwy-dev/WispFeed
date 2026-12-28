package comments

import (
	"context"
	"database/sql"
	"errors"

	"github.com/fwy-dev/WispFeed/internal/jobs"
	"github.com/fwy-dev/WispFeed/internal/notify"
	"github.com/fwy-dev/WispFeed/internal/platform/replica"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type repository struct {
	db    *gorm.DB
	reads *replica.Reads
}

func NewRepository(db *gorm.DB, reads *replica.Reads) Repository {
	return &repository{db: db, reads: reads}
}

// 在同一事务内写入评论/回复、更新帖子与根评论计数，并入队互动通知任务。
func (r *repository) Create(ctx context.Context, author, postID int64, body string, parentID *int64) (Item, error) {
	var created Item
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var postAuthor int64
		err := tx.Raw("select user_id from posts where id = ?", postID).Row().Scan(&postAuthor)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNoPost
		}
		if err != nil {
			return err
		}

		var rootID *int64
		var replyToUserID *int64
		var replyToHandle string
		if parentID != nil {
			var parent Comment
			err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
				Select("id", "post_id", "user_id", "root_id").
				Where("id = ?", *parentID).
				Take(&parent).Error
			if errors.Is(err, gorm.ErrRecordNotFound) || parent.PostID != postID {
				return ErrNoComment
			}
			if err != nil {
				return err
			}
			rid := parent.ID
			if parent.RootID != nil {
				rid = *parent.RootID
				// 回复二级评论时锁定所属根评论，避免与根评论并发删除冲突。
				var rootExists int64
				err := tx.Raw("select id from comments where id = ? and root_id is null for update", rid).Row().Scan(&rootExists)
				if errors.Is(err, sql.ErrNoRows) {
					return ErrNoComment
				}
				if err != nil {
					return err
				}
			}
			rootID = &rid
			uid := parent.UserID
			replyToUserID = &uid
			if err := tx.Raw("select handle from users where id = ?", uid).Row().Scan(&replyToHandle); err != nil {
				return err
			}
		}

		comment := Comment{
			PostID:        postID,
			UserID:        author,
			RootID:        rootID,
			ParentID:      parentID,
			ReplyToUserID: replyToUserID,
			Body:          body,
		}
		if err := tx.Create(&comment).Error; err != nil {
			return err
		}
		if err := tx.Exec("update posts set comments_count = comments_count + 1 where id = ?", postID).Error; err != nil {
			return err
		}
		if rootID != nil {
			if err := tx.Exec("update comments set reply_count = reply_count + 1 where id = ?", *rootID).Error; err != nil {
				return err
			}
		}
		if err := jobs.Enqueue(ctx, tx, notify.Comment, notify.CommentArgs{Comment: comment.ID}); err != nil {
			return err
		}
		var handle, avatarURL string
		if err := tx.Raw(`
			select handle,
				case when avatar_key is not null and avatar_key <> '' then '/' || avatar_key else '' end
			from users where id = ?`, author).Row().Scan(&handle, &avatarURL); err != nil {
			return err
		}
		created = Item{
			ID:         comment.ID,
			PostID:     comment.PostID,
			RootID:     comment.RootID,
			ParentID:   comment.ParentID,
			ReplyTo:    replyToHandle,
			Handle:     handle,
			AvatarURL:  avatarURL,
			Body:       comment.Body,
			ReplyCount: 0,
			CanDelete:  true,
			CreatedAt:  comment.CreatedAt,
		}
		return nil
	})
	return created, err
}

func (r *repository) ListRoot(ctx context.Context, viewer, postID, before int64, count int) ([]Item, error) {
	db := r.reads.For(ctx, viewer)
	var postAuthor int64
	err := db.WithContext(ctx).Raw("select user_id from posts where id = ?", postID).Row().Scan(&postAuthor)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNoPost
	}
	if err != nil {
		return nil, err
	}
	items := []Item{}
	isPostAuthor := viewer > 0 && viewer == postAuthor
	err = db.WithContext(ctx).Raw(`
		select c.id, c.post_id, c.root_id, c.parent_id, u.handle,
			case when u.avatar_key is not null and u.avatar_key <> '' then '/' || u.avatar_key else '' end as avatar_url,
			c.body, c.reply_count, c.created_at,
			(? or c.user_id = ?) as can_delete
		from comments c
		join users u on u.id = c.user_id
		where c.post_id = ? and c.root_id is null and c.id < ?
		order by c.id desc
		limit ?`, isPostAuthor, viewer, postID, before, count).Scan(&items).Error
	return items, err
}

func (r *repository) ListReplies(ctx context.Context, viewer, rootID, after int64, count int) ([]Item, error) {
	db := r.reads.For(ctx, viewer)
	var postAuthor int64
	err := db.WithContext(ctx).Raw(`
		select p.user_id
		from comments c
		join posts p on p.id = c.post_id
		where c.id = ? and c.root_id is null`, rootID).Row().Scan(&postAuthor)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNoComment
	}
	if err != nil {
		return nil, err
	}
	items := []Item{}
	isPostAuthor := viewer > 0 && viewer == postAuthor
	err = db.WithContext(ctx).Raw(`
		select c.id, c.post_id, c.root_id, c.parent_id, coalesce(rt.handle, '') as reply_to,
			u.handle,
			case when u.avatar_key is not null and u.avatar_key <> '' then '/' || u.avatar_key else '' end as avatar_url,
			c.body, c.reply_count, c.created_at,
			(? or c.user_id = ?) as can_delete
		from comments c
		join users u on u.id = c.user_id
		left join users rt on rt.id = c.reply_to_user_id
		where c.root_id = ? and c.id > ?
		order by c.id asc
		limit ?`, isPostAuthor, viewer, rootID, after, count).Scan(&items).Error
	return items, err
}

// 评论作者和帖子作者均可删除。删除根评论时一并删除全部回复并扣减总评论数。
func (r *repository) Delete(ctx context.Context, actor, commentID int64) (int64, int64, error) {
	var postID, removed int64
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var target struct {
			ID         int64
			PostID     int64
			UserID     int64
			RootID     *int64
			PostAuthor int64
		}
		res := tx.Raw(`
			select c.id, c.post_id, c.user_id, c.root_id, p.user_id as post_author
			from comments c
			join posts p on p.id = c.post_id
			where c.id = ?
			for update of c`, commentID).Scan(&target)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return ErrNoComment
		}
		if actor != target.UserID && actor != target.PostAuthor {
			return ErrForbidden
		}
		postID = target.PostID

		if target.RootID == nil {
			children := tx.Exec("delete from comments where root_id = ?", target.ID)
			if children.Error != nil {
				return children.Error
			}
			if err := tx.Exec("delete from comments where id = ?", target.ID).Error; err != nil {
				return err
			}
			removed = 1 + children.RowsAffected
			return tx.Exec(
				"update posts set comments_count = greatest(comments_count - ?, 0) where id = ?",
				removed, target.PostID,
			).Error
		}

		var rootExists int64
		if err := tx.Raw("select id from comments where id = ? for update", *target.RootID).Row().Scan(&rootExists); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrNoComment
			}
			return err
		}
		if err := tx.Exec("delete from comments where id = ?", target.ID).Error; err != nil {
			return err
		}
		if err := tx.Exec(
			"update comments set reply_count = greatest(reply_count - 1, 0) where id = ?",
			*target.RootID,
		).Error; err != nil {
			return err
		}
		removed = 1
		return tx.Exec(
			"update posts set comments_count = greatest(comments_count - 1, 0) where id = ?",
			target.PostID,
		).Error
	})
	return postID, removed, err
}
