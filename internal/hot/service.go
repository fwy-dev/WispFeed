package hot

import (
	"context"
	"time"

	"github.com/fwy-dev/WispFeed/internal/posts"
)

// PostReader 由 posts.Service 满足，负责批量回填帖子和降级查询点赞榜。
type PostReader interface {
	ByIDs(ctx context.Context, viewer int64, ids []int64) ([]posts.Listed, error)
	MostLiked(ctx context.Context, viewer int64, cursor *posts.LikesCursor, limit int) (posts.LikesPage, error)
}

// Item 在帖子结构上补充近期热度分。
type Item struct {
	posts.Listed
	HotScore float64 `json:"hot_score"`
}

// Page 包含热榜列表、快照时间戳 as_of、下一页偏移量和降级游标。
type Page struct {
	Posts      []Item             `json:"posts"`
	AsOf       int64              `json:"as_of"`
	NextOffset *int               `json:"next_offset"`
	NextCursor *posts.LikesCursor `json:"next_cursor,omitempty"`
	HasMore    bool               `json:"has_more"`
	Source     string             `json:"source"` // "window" 或 "fallback"
}

type Service struct {
	store *Store
	posts PostReader
	now   func() time.Time
}

func NewService(store *Store, posts PostReader) *Service {
	return &Service{store: store, posts: posts, now: time.Now}
}

func (s *Service) List(ctx context.Context, viewer int64, reqAsOf int64, offset, limit int, fallbackCursor *posts.LikesCursor) (Page, error) {
	if limit < 1 {
		limit = 20
	}
	limit = min(limit, 100)
	if offset < 0 {
		offset = 0
	}

	if fallbackCursor == nil && s.store != nil {
		asOf := s.now().UTC().Truncate(time.Minute)
		if reqAsOf > 0 {
			asOf = time.Unix(reqAsOf, 0).UTC().Truncate(time.Minute)
		}
		entries, hasMore, ok := s.store.SnapshotPage(ctx, asOf, offset, limit)
		if ok && len(entries) > 0 {
			ids := make([]int64, len(entries))
			scores := make(map[int64]float64, len(entries))
			for i, e := range entries {
				ids[i] = e.PostID
				scores[e.PostID] = e.Score
			}
			hydrated, err := s.posts.ByIDs(ctx, viewer, ids)
			if err != nil {
				return Page{}, err
			}
			items := make([]Item, 0, len(hydrated))
			for _, p := range hydrated {
				items = append(items, Item{Listed: p, HotScore: scores[p.ID]})
			}
			var nextOffset *int
			if hasMore {
				n := offset + len(entries)
				nextOffset = &n
			}
			return Page{
				Posts:      items,
				AsOf:       asOf.Unix(),
				NextOffset: nextOffset,
				HasMore:    hasMore,
				Source:     "window",
			}, nil
		}
	}
	// 快照过期或 Redis 断开时结束当前分页。不能把累计点赞榜的第一页接到热榜中间。
	if fallbackCursor == nil && offset > 0 {
		return Page{Posts: []Item{}, AsOf: reqAsOf, Source: "window"}, nil
	}

	// Redis 不可用或窗口暂无互动数据时，降级为点赞榜双字段游标分页。
	fallback, err := s.posts.MostLiked(ctx, viewer, fallbackCursor, limit)
	if err != nil {
		return Page{}, err
	}
	items := make([]Item, 0, len(fallback.Posts))
	for _, p := range fallback.Posts {
		items = append(items, Item{Listed: p, HotScore: float64(p.Likes)})
	}
	return Page{
		Posts:      items,
		AsOf:       0,
		NextCursor: fallback.NextCursor,
		HasMore:    fallback.NextCursor != nil,
		Source:     "fallback",
	}, nil
}
