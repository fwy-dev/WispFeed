package timeline

import (
	"context"
	"errors"
	"math"
	"slices"
	"testing"
	"time"
)

func TestPullAcrossAuthorWindow(t *testing.T) {
	s := mixedTimeline(t, 1, Max+10)
	ctx := t.Context()
	// 缓存里最后两条、正好越界、远超窗口，都必须和索引查询一致。
	for _, cursor := range []int64{math.MaxInt64, 26, 22, 10} {
		want, err := s.fromFollows(ctx, s.db, 1, cursor, 5, s.big)
		if err != nil {
			t.Fatal(err)
		}
		got, err := s.pullCelebrities(ctx, s.db, 1, cursor, 5)
		if err != nil || !slices.Equal(got, want) {
			t.Errorf("before %d: got %v (%v), want %v", cursor, got, err, want)
		}
	}
}

func TestFanoutDistinguishesMissingFromQueryFailure(t *testing.T) {
	s := mixedTimeline(t, 1, 1)
	if err := s.Push(t.Context(), 3, 999); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := s.Push(ctx, 3, 2); !errors.Is(err, context.Canceled) {
		t.Fatalf("lost database failure: %v", err)
	}
}

func TestColdBudgetAndConcurrentInvalidation(t *testing.T) {
	s := mixedTimeline(t, 4, 10)
	ctx := t.Context()
	for i := 1; i <= 5; i++ {
		got, err := s.pullCelebrities(ctx, s.db, 1, math.MaxInt64, 5)
		if err != nil || !slices.Equal(got, []int64{50, 49, 48, 47, 45}) {
			t.Fatalf("read %d: got %v, err %v", i, got, err)
		}
		n, err := s.rdb.Exists(ctx, authorKey(3), authorKey(4), authorKey(5), authorKey(6)).Result()
		if err != nil || n != int64(min(i, 4)) {
			t.Fatalf("read %d: %d warm authors (%v)", i, n, err)
		}
	}
	if s.CelebrityHits() != 10 {
		t.Fatalf("hits=%d, want 0+1+2+3+4", s.CelebrityHits())
	}
	if err := s.fill(ctx, key(1), time.Hour, func() ([]int64, error) {
		return []int64{10}, s.Drop(ctx, 1)
	}); err != nil {
		t.Fatal(err)
	}
	if n, err := s.rdb.Exists(ctx, key(1)).Result(); err != nil || n != 0 {
		t.Fatalf("stale fill after drop: %d %v", n, err)
	}
}
