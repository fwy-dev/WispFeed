// feed 包查询关注账号的帖子
package feed

import (
	"context"
	"time"

	"github.com/fwy-dev/WispFeed/internal/pagination"
	"github.com/fwy-dev/WispFeed/internal/posts"
)

// 首页帖子包含作者用户名
type Post struct {
	ID          int64              `json:"id"`
	Handle      string             `json:"handle"`
	AvatarURL   string             `json:"avatar_url,omitempty"`
	Body        string             `json:"body"`
	CreatedAt   time.Time          `json:"created_at"`
	Likes       int                `json:"likes"`
	Liked       bool               `json:"liked"` // 当前用户是否点赞
	Comments    int                `json:"comments"`
	Attachments []posts.Attachment `json:"media" gorm:"-"`
}

// 首页最后一页的游标为空
type Page struct {
	NextCursor *int64 `json:"next_cursor"`
	Posts      []Post `json:"posts"`
}

type Repository interface {
	List(ctx context.Context, viewer int64, before int64, count int) ([]Post, error)
}

type Service struct{ repo Repository }

func NewService(repo Repository) *Service { return &Service{repo: repo} }

func (s *Service) List(ctx context.Context, viewer int64, q pagination.Query) (Page, error) {
	before, count := q.Bounds()
	rows, err := s.repo.List(ctx, viewer, before, count)
	if err != nil {
		return Page{}, err
	}
	items, next := pagination.Split(q, rows, func(p Post) int64 { return p.ID })
	return Page{Posts: items, NextCursor: next}, nil
}
