package posts

import (
	"context"
	"errors"
	"strings"
	"testing"
)

type postStore struct {
	Repository
	writes int
	err    error
}

func (r *postStore) SaveWithFanOut(ctx context.Context, p *Post, requestID *string, mediaIDs ...int64) (bool, error) {
	r.writes++
	p.ID = 42
	return r.err == nil, r.err
}

func TestServicePostLength(t *testing.T) {
	repo := &postStore{}
	svc := NewService(repo)
	for _, body := range []string{"", "  \n", strings.Repeat("发", 281)} {
		if _, err := svc.Create(t.Context(), 7, body); !errors.Is(err, ErrInvalidBody) {
			t.Fatalf("invalid body: %v", err)
		}
	}
	if repo.writes != 0 {
		t.Fatal("invalid posts reached the repository")
	}
	body := strings.Repeat("发", 280)
	p, err := svc.Create(t.Context(), 7, body)
	if err != nil || p.ID != 42 || p.UserID != 7 || p.Body != body || repo.writes != 1 {
		t.Fatalf("280 Chinese characters: post=%+v writes=%d err=%v", p, repo.writes, err)
	}
	repo.err = errors.New("enqueue failed")
	if p, err := svc.Create(t.Context(), 7, "a"); !errors.Is(err, repo.err) || p.ID != 0 {
		t.Fatalf("returned an uncommitted post: %+v, %v", p, err)
	}
}
