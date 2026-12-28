// posts 包负责帖子写入和列表查询
package posts

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/fwy-dev/WispFeed/internal/pagination"
)

// 列表项包含作者、点赞数、评论数和当前用户的点赞状态
type Listed struct {
	Published
	Handle    string `json:"handle"`
	AvatarURL string `json:"avatar_url,omitempty"`
	Likes     int    `json:"likes"`
	Liked     bool   `json:"liked"`
	Comments  int    `json:"comments"`
}

// 用户帖子分页，末页游标为空
type Page struct {
	NextCursor *int64   `json:"next_cursor"`
	Posts      []Listed `json:"posts"`
}

// 点赞榜双字段游标：按 (likes_count DESC, id DESC) 稳定翻页，避免同赞数重复或漏项
type LikesCursor struct {
	Likes int   `json:"likes"`
	ID    int64 `json:"id"`
}

// 点赞榜分页结果，末页双字段游标为空
type LikesPage struct {
	NextCursor *LikesCursor `json:"next_cursor"`
	Posts      []Listed     `json:"posts"`
}

type Repository interface {
	Delete(ctx context.Context, author, id int64) error
	SaveWithFanOut(ctx context.Context, post *Post, requestID *string, mediaIDs ...int64) (created bool, err error)
	List(ctx context.Context, viewer int64, handle string, before int64, count int) ([]Listed, error)
	Latest(ctx context.Context, viewer int64, before int64, count int) ([]Listed, error)
	ListVideos(ctx context.Context, viewer int64, before int64, count int) ([]Listed, error)
	ListLiked(ctx context.Context, viewer int64, before int64, count int) ([]Listed, error)
	MostLiked(ctx context.Context, viewer int64, cursor *LikesCursor, count int) ([]Listed, error)
	ByIDs(ctx context.Context, viewer int64, ids []int64) ([]Listed, error)
	Get(ctx context.Context, viewer, id int64) (Listed, error)
}

type Service struct {
	repo     Repository
	onChange func(ctx context.Context, author, postID int64, deleted bool)
}

func NewService(repo Repository) *Service { return &Service{repo: repo} }

func (s *Service) WithOnChange(fn func(ctx context.Context, author, postID int64, deleted bool)) *Service {
	s.onChange = fn
	return s
}

var (
	ErrInvalidRequestID = errors.New("invalid post request id")
	ErrRequestConflict  = errors.New("post request id reused")
	requestIDPattern    = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)
	ErrInvalidBody      = errors.New("a post needs text or media, with at most 280 characters")
	ErrInvalidMedia     = errors.New("media must be ready, unused and owned by the author")
)

// 接受正文或有序附件，也支持两者同时提交
func (s *Service) Create(ctx context.Context, author int64, body string, mediaIDs ...int64) (Post, error) {
	post, _, err := s.CreateWithRequestID(ctx, author, body, nil, mediaIDs...)
	return post, err
}

// CreateWithRequestID 仅在首次提交成功后通知缓存。未传编号时每次都是独立发布。
func (s *Service) CreateWithRequestID(ctx context.Context, author int64, body string, requestID *string, mediaIDs ...int64) (Post, bool, error) {
	if requestID != nil && !requestIDPattern.MatchString(*requestID) {
		return Post{}, false, ErrInvalidRequestID
	}
	if utf8.RuneCountInString(body) > 280 || (strings.TrimSpace(body) == "" && len(mediaIDs) == 0) {
		return Post{}, false, ErrInvalidBody
	}
	seen := make(map[int64]bool, len(mediaIDs))
	for _, id := range mediaIDs {
		if id <= 0 || seen[id] {
			return Post{}, false, ErrInvalidMedia
		}
		seen[id] = true
	}
	post := Post{UserID: author, Body: body}
	created, err := s.repo.SaveWithFanOut(ctx, &post, requestID, mediaIDs...)
	if err != nil {
		return Post{}, false, err
	}
	if created && s.onChange != nil {
		s.onChange(ctx, author, post.ID, false)
	}
	return post, created, nil
}

func (s *Service) List(ctx context.Context, viewer int64, handle string, q pagination.Query) (Page, error) {
	before, count := q.Bounds()
	rows, err := s.repo.List(ctx, viewer, handle, before, count)
	if err != nil {
		return Page{}, err
	}
	items, next := pagination.Split(q, rows, func(p Listed) int64 { return p.ID })
	return Page{Posts: items, NextCursor: next}, nil
}

// Explore 按时间倒序返回全站最新帖子；viewer 为 0 时按游客返回 liked=false。
func (s *Service) Explore(ctx context.Context, viewer int64, q pagination.Query) (Page, error) {
	before, count := q.Bounds()
	rows, err := s.repo.Latest(ctx, viewer, before, count)
	if err != nil {
		return Page{}, err
	}
	items, next := pagination.Split(q, rows, func(p Listed) int64 { return p.ID })
	return Page{Posts: items, NextCursor: next}, nil
}

// Videos 按时间倒序返回至少含有一个已就绪视频附件的帖子，供竖屏短视频滑屏页使用。
func (s *Service) Videos(ctx context.Context, viewer int64, q pagination.Query) (Page, error) {
	before, count := q.Bounds()
	rows, err := s.repo.ListVideos(ctx, viewer, before, count)
	if err != nil {
		return Page{}, err
	}
	items, next := pagination.Split(q, rows, func(p Listed) int64 { return p.ID })
	return Page{Posts: items, NextCursor: next}, nil
}

// Liked 按帖子 ID 倒序返回当前登录用户点赞过的帖子，复用三级实体缓存回填。
func (s *Service) Liked(ctx context.Context, viewer int64, q pagination.Query) (Page, error) {
	before, count := q.Bounds()
	rows, err := s.repo.ListLiked(ctx, viewer, before, count)
	if err != nil {
		return Page{}, err
	}
	items, next := pagination.Split(q, rows, func(p Listed) int64 { return p.ID })
	return Page{Posts: items, NextCursor: next}, nil
}

// Show 返回单条帖子详情与当前访问者的点赞状态。
func (s *Service) Show(ctx context.Context, viewer, id int64) (Listed, error) {
	return s.repo.Get(ctx, viewer, id)
}

// MostLiked 按 (likes_count DESC, id DESC) 双字段游标分页返回点赞榜。
func (s *Service) MostLiked(ctx context.Context, viewer int64, cursor *LikesCursor, limit int) (LikesPage, error) {
	if limit < 1 {
		limit = 20
	}
	limit = min(limit, 100)
	rows, err := s.repo.MostLiked(ctx, viewer, cursor, limit+1)
	if err != nil {
		return LikesPage{}, err
	}
	if rows == nil {
		return LikesPage{Posts: []Listed{}}, nil
	}
	if len(rows) <= limit {
		return LikesPage{Posts: rows}, nil
	}
	last := rows[limit-1]
	return LikesPage{
		Posts:      rows[:limit],
		NextCursor: &LikesCursor{Likes: last.Likes, ID: last.ID},
	}, nil
}

// ByIDs 批量加载帖子并保持传入 ID 顺序，用于热榜快照回填。
func (s *Service) ByIDs(ctx context.Context, viewer int64, ids []int64) ([]Listed, error) {
	if len(ids) == 0 {
		return []Listed{}, nil
	}
	return s.repo.ByIDs(ctx, viewer, ids)
}

var ErrNoPost = errors.New("no such post")

func (s *Service) Delete(ctx context.Context, author, id int64) error {
	err := s.repo.Delete(ctx, author, id)
	if err == nil && s.onChange != nil {
		s.onChange(ctx, author, id, true)
	}
	return err
}
