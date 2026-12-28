package feed

import (
	"context"
	"math"
	"testing"

	"github.com/fwy-dev/WispFeed/internal/pagination"
)

type feedStore struct {
	rows           []Post
	viewer, before int64
	count          int
}

func (r *feedStore) List(ctx context.Context, viewer, before int64, count int) ([]Post, error) {
	r.viewer, r.before, r.count = viewer, before, count
	return r.rows, nil
}

func TestServiceFeedCursor(t *testing.T) {
	repo := &feedStore{rows: []Post{{ID: 8}, {ID: 6}, {ID: 1}}}
	svc := NewService(repo)
	page, err := svc.List(t.Context(), 4, pagination.Query{Cursor: 9, Limit: 2})
	if err != nil || repo.viewer != 4 || repo.before != 9 || repo.count != 3 {
		t.Fatalf("query=%+v err=%v", repo, err)
	}
	if len(page.Posts) != 2 || page.NextCursor == nil || *page.NextCursor != 6 {
		t.Fatalf("wrong lookahead: %+v", page)
	}
	repo.rows = repo.rows[:2]
	page, err = svc.List(t.Context(), 4, pagination.Query{Limit: 2})
	if err != nil || repo.before != math.MaxInt64 || len(page.Posts) != 2 || page.NextCursor != nil {
		t.Fatalf("exactly one page: %+v err=%v", page, err)
	}
	repo.rows = nil
	for limit, count := range map[int]int{-1: 21, 0: 21, 1000: 101} {
		page, err = svc.List(t.Context(), 4, pagination.Query{Limit: limit})
		if err != nil || page.Posts == nil || page.NextCursor != nil || repo.count != count {
			t.Errorf("limit %d: page=%+v count=%d err=%v", limit, page, repo.count, err)
		}
	}
}
