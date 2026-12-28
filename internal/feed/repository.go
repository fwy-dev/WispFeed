package feed

import (
	"context"

	"github.com/fwy-dev/WispFeed/internal/platform/replica"
	"github.com/fwy-dev/WispFeed/internal/posts"
	"github.com/fwy-dev/WispFeed/internal/timeline"
	"gorm.io/gorm"
)

// PostHydrator 负责按 ID 批量回填帖子详情（复用 posts 的 L1/L2/L3 三级缓存）。
type PostHydrator interface {
	ByIDs(ctx context.Context, viewer int64, ids []int64) ([]posts.Listed, error)
}

type repository struct {
	reads    *replica.Reads
	tl       *timeline.Store
	hydrator PostHydrator
}

func NewRepository(reads *replica.Reads, tl *timeline.Store) Repository {
	return &repository{reads: reads, tl: tl}
}

func NewCachedRepository(reads *replica.Reads, tl *timeline.Store, hydrator PostHydrator) Repository {
	return &repository{reads: reads, tl: tl, hydrator: hydrator}
}

func (r *repository) List(ctx context.Context, me int64, cursor int64, count int) ([]Post, error) {
	db := r.reads.For(ctx, me)
	ids, err := r.tl.Page(ctx, db, me, cursor, count)
	if err != nil {
		return nil, err
	}
	// 缓存可能还有已删除的 ID。重建一次并补齐当前页，避免提前丢失下一页游标。
	for attempt := 0; len(ids) > 0 && attempt < 2; attempt++ {
		items, err := r.hydrate(ctx, db, me, ids)
		if err != nil {
			return nil, err
		}
		if len(items) == len(ids) || attempt == 1 {
			return items, nil
		}
		_ = r.tl.Drop(ctx, me)
		ids, err = r.tl.Page(ctx, db, me, cursor, count)
		if err != nil {
			return nil, err
		}
	}
	return []Post{}, nil
}

func (r *repository) hydrate(ctx context.Context, db *gorm.DB, me int64, ids []int64) ([]Post, error) {
	if r.hydrator != nil {
		listed, err := r.hydrator.ByIDs(ctx, me, ids)
		if err != nil {
			return nil, err
		}
		items := make([]Post, len(listed))
		for i, p := range listed {
			items[i] = Post{
				ID:          p.ID,
				Handle:      p.Handle,
				AvatarURL:   p.AvatarURL,
				Body:        p.Body,
				CreatedAt:   p.CreatedAt,
				Likes:       p.Likes,
				Liked:       p.Liked,
				Comments:    p.Comments,
				Attachments: p.Attachments,
			}
		}
		return items, nil
	}

	items := []Post{}
	err := db.WithContext(ctx).Table("posts p").
		Select(`p.id, u.handle,
			case when u.avatar_key is not null and u.avatar_key <> '' then '/' || u.avatar_key else '' end as avatar_url,
			p.body, p.created_at, p.likes_count as likes,
			p.comments_count as comments,
			exists (select 1 from likes where post_id = p.id and user_id = ?) as liked`, me).
		Joins("join users u on u.id = p.user_id").
		Where("p.id IN ?", ids).Order("p.id desc").Scan(&items).Error
	if err != nil {
		return nil, err
	}
	attachments, err := posts.LoadAttachments(ctx, db, ids)
	if err != nil {
		return nil, err
	}
	for i, p := range items {
		items[i].Attachments = attachments[p.ID]
	}
	return items, nil
}
