package users

import (
	"context"
	"errors"
	"slices"
	"testing"
)

type followStore struct {
	Repository
	target     int64
	steps      []string
	writeError error
	cacheError error
}

func (r *followStore) ByHandle(context.Context, string) (int64, error) { return r.target, nil }
func (r *followStore) Follow(context.Context, int64, int64) (bool, error) {
	r.steps = append(r.steps, "follow")
	return true, r.writeError
}
func (r *followStore) Unfollow(context.Context, int64, int64) (int, bool, error) {
	r.steps = append(r.steps, "unfollow")
	return 0, true, r.writeError
}
func (r *followStore) AfterUnfollow(context.Context, int64, int) error {
	r.steps = append(r.steps, "after-unfollow")
	return r.cacheError
}
func (r *followStore) Drop(_ context.Context, user int64) error {
	if user != 1 {
		return errors.New("wrong timeline")
	}
	r.steps = append(r.steps, "drop")
	return r.cacheError
}

func TestServiceFollowInvalidation(t *testing.T) {
	repo := &followStore{target: 1}
	svc := NewService(repo, repo, nil)
	if err := svc.Follow(t.Context(), 1, "alice"); !errors.Is(err, ErrSelfFollow) || len(repo.steps) != 0 {
		t.Fatalf("self follow: %v steps=%v", err, repo.steps)
	}
	repo.target = 2
	repo.writeError = errors.New("write failed")
	if err := svc.Follow(t.Context(), 1, "bob"); !errors.Is(err, repo.writeError) || !slices.Equal(repo.steps, []string{"follow"}) {
		t.Fatalf("failed follow: %v steps=%v", err, repo.steps)
	}
	repo.writeError = nil
	repo.steps = nil
	if err := svc.Follow(t.Context(), 1, "bob"); err != nil {
		t.Fatal(err)
	}
	if err := svc.Unfollow(t.Context(), 1, "bob"); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(repo.steps, []string{"follow", "drop", "unfollow", "drop", "after-unfollow"}) {
		t.Fatalf("unexpected invalidation order: %v", repo.steps)
	}
}

func TestCommittedFollowSurvivesCacheFailure(t *testing.T) {
	repo := &followStore{target: 2, cacheError: errors.New("redis unavailable")}
	svc := NewService(repo, repo, nil)
	if err := svc.Follow(t.Context(), 1, "bob"); err != nil {
		t.Fatalf("committed follow returned %v", err)
	}
	if err := svc.Unfollow(t.Context(), 1, "bob"); err != nil {
		t.Fatalf("committed unfollow returned %v", err)
	}
	if !slices.Equal(repo.steps, []string{"follow", "drop", "unfollow", "drop", "after-unfollow"}) {
		t.Fatalf("an invalidation step was skipped: %v", repo.steps)
	}

	repo.writeError = errors.New("write failed")
	repo.steps = nil
	if err := svc.Unfollow(t.Context(), 1, "bob"); !errors.Is(err, repo.writeError) || !slices.Equal(repo.steps, []string{"unfollow"}) {
		t.Fatalf("failed unfollow: %v steps=%v", err, repo.steps)
	}
}
