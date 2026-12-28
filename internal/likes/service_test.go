package likes

import (
	"context"
	"errors"
	"slices"
	"testing"
)

type likeStore struct {
	Repository
	changed       bool
	queueErr      error
	notifications int
	deltas        []int
}

func (r *likeStore) Transaction(_ context.Context, fn func(Writer) error) error { return fn(r) }
func (r *likeStore) Add(int64, int64) (bool, error)                             { return r.changed, nil }
func (r *likeStore) Remove(int64, int64) (bool, error)                          { return r.changed, nil }
func (r *likeStore) EnqueueNotification(context.Context, int64, int64) error {
	r.notifications++
	return r.queueErr
}
func (r *likeStore) Delta(_ int64, change int) error {
	r.deltas = append(r.deltas, change)
	return nil
}

func TestServiceLikeSideEffects(t *testing.T) {
	repo := &likeStore{}
	svc := NewService(repo)
	for _, changed := range []bool{false, true} {
		repo.changed = changed
		if err := svc.Like(t.Context(), 1, 2); err != nil {
			t.Fatal(err)
		}
		if err := svc.Unlike(t.Context(), 1, 2); err != nil {
			t.Fatal(err)
		}
		if !changed && (repo.notifications != 0 || len(repo.deltas) != 0) {
			t.Fatal("duplicate request triggered side effects")
		}
	}
	if repo.notifications != 1 || !slices.Equal(repo.deltas, []int{1, -1}) {
		t.Fatalf("notifications=%d deltas=%v", repo.notifications, repo.deltas)
	}
	repo.queueErr = errors.New("queue full")
	if err := svc.Like(t.Context(), 1, 2); !errors.Is(err, repo.queueErr) || len(repo.deltas) != 2 {
		t.Fatalf("failed enqueue: %v deltas=%v", err, repo.deltas)
	}
}
