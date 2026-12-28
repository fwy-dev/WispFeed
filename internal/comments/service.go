// comments 包负责帖子评论、二级回复、删除和计数维护
package comments

import (
	"context"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/fwy-dev/WispFeed/internal/hot"
	"github.com/fwy-dev/WispFeed/internal/pagination"
)

var (
	ErrInvalidBody = errors.New("a comment needs 1 to 280 characters")
	ErrNoPost      = errors.New("no such post")
	ErrNoComment   = errors.New("no such comment")
	ErrForbidden   = errors.New("not allowed to delete this comment")
)

type Repository interface {
	Create(ctx context.Context, author, postID int64, body string, parentID *int64) (Item, error)
	ListRoot(ctx context.Context, viewer, postID, before int64, count int) ([]Item, error)
	ListReplies(ctx context.Context, viewer, rootID, after int64, count int) ([]Item, error)
	Delete(ctx context.Context, actor, commentID int64) (postID int64, removed int64, err error)
}

type Service struct {
	repo       Repository
	hot        hot.Recorder
	invalidate func(context.Context, ...int64)
}

func NewService(repo Repository) *Service { return &Service{repo: repo} }

func (s *Service) WithHot(rec hot.Recorder) *Service {
	s.hot = rec
	return s
}

func (s *Service) WithInvalidator(fn func(context.Context, ...int64)) *Service {
	s.invalidate = fn
	return s
}

func (s *Service) Create(ctx context.Context, author, postID int64, body string, parentID *int64) (Item, error) {
	if strings.TrimSpace(body) == "" || utf8.RuneCountInString(body) > 280 {
		return Item{}, ErrInvalidBody
	}
	if postID < 1 {
		return Item{}, ErrNoPost
	}
	if parentID != nil && *parentID < 1 {
		return Item{}, ErrNoComment
	}
	item, err := s.repo.Create(ctx, author, postID, body, parentID)
	if err == nil {
		if s.hot != nil {
			s.hot.Record(ctx, postID, hot.CommentWeight)
		}
		if s.invalidate != nil {
			s.invalidate(ctx, postID)
		}
	}
	return item, err
}

func (s *Service) List(ctx context.Context, viewer, postID int64, q pagination.Query) (Page, error) {
	if postID < 1 {
		return Page{}, ErrNoPost
	}
	before, count := q.Bounds()
	rows, err := s.repo.ListRoot(ctx, viewer, postID, before, count)
	if err != nil {
		return Page{}, err
	}
	items, next := pagination.Split(q, rows, func(c Item) int64 { return c.ID })
	return Page{Comments: items, NextCursor: next}, nil
}

func (s *Service) Replies(ctx context.Context, viewer, rootID int64, q pagination.Query) (Page, error) {
	if rootID < 1 {
		return Page{}, ErrNoComment
	}
	after, count := q.AfterBounds()
	rows, err := s.repo.ListReplies(ctx, viewer, rootID, after, count)
	if err != nil {
		return Page{}, err
	}
	items, next := pagination.Split(q, rows, func(c Item) int64 { return c.ID })
	return Page{Comments: items, NextCursor: next}, nil
}

func (s *Service) Delete(ctx context.Context, actor, commentID int64) error {
	if commentID < 1 {
		return ErrNoComment
	}
	postID, removed, err := s.repo.Delete(ctx, actor, commentID)
	if err == nil && removed > 0 {
		if s.hot != nil {
			s.hot.Record(ctx, postID, -hot.CommentWeight*float64(removed))
		}
		if s.invalidate != nil {
			s.invalidate(ctx, postID)
		}
	}
	return err
}
