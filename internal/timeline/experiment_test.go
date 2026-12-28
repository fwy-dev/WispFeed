package timeline

import (
	"math"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/fwy-dev/WispFeed/internal/platform/testdb"
)

// 读者 1 同时关注普通号 2 和若干大号。不走 bcrypt，保证固定的数据分布。
func mixedTimeline(t *testing.T, authors, perAuthor int) *Store {
	t.Helper()
	db, rd := testdb.New(t), testdb.Redis(t)
	run := func(stmt string, args ...any) {
		t.Helper()
		if err := db.Exec(stmt, args...).Error; err != nil {
			t.Fatal(err)
		}
	}
	run("insert into users(handle,password_hash,followers_count) select 'user'||i,'!',least(i-1,2) from generate_series(1,?) i", authors+2)
	run("insert into follows(follower_id,followee_id) select 1,i from generate_series(2,?) i", authors+2)
	run("insert into follows(follower_id,followee_id) select 2,i from generate_series(3,?) i", authors+2)
	run("insert into posts(user_id,body) select u,'post' from generate_series(1,?) i cross join generate_series(2,?) u order by i,u", perAuthor, authors+2)
	run("analyze users,follows,posts")
	return New(db, rd, 2)
}

// 只测大号 ID 召回。每次冷读前独立清理作者键，计时不含清理和造数。
func TestPullExperiment(t *testing.T) {
	if os.Getenv("FEED_EXPERIMENT") != "1" {
		t.Skip("opt in with FEED_EXPERIMENT=1")
	}
	ctx := t.Context()
	for _, authors := range []int{1, 4, 16, 64} {
		s := mixedTimeline(t, authors, 40)
		const n = 21
		sql := func() ([]int64, error) { return s.fromFollows(ctx, s.db, 1, math.MaxInt64, n, s.big) }
		pull := func() ([]int64, error) { return s.pullCelebrities(ctx, s.db, 1, math.MaxInt64, n) }
		want, err := sql()
		if err != nil {
			t.Fatal(err)
		}
		keys := make([]string, authors)
		for i := range keys {
			keys[i] = authorKey(int64(i + 3))
		}
		for _, mode := range []string{"sql", "all-cold", "cold", "all-warm", "warm"} {
			f := pull
			if mode == "all-cold" || mode == "all-warm" {
				f = func() ([]int64, error) { return s.pullWithBudget(ctx, s.db, 1, math.MaxInt64, n, authors) }
			}
			if mode == "sql" {
				f = sql
			}
			// 热读预先确保每个作者键都已填好，避免把逐步预热阶段混入稳定态。
			if mode == "warm" || mode == "all-warm" {
				for i := range keys {
					if err := s.buildAuthorCache(ctx, int64(i+3)); err != nil {
						t.Fatal(err)
					}
				}
				if n, err := s.rdb.Exists(ctx, keys...).Result(); err != nil || n != int64(authors) {
					t.Fatalf("warm keys=%d err=%v", n, err)
				}
			}
			var times []int64
			for i := 0; i < 55; i++ {
				if mode == "cold" || mode == "all-cold" {
					if err := s.rdb.Del(ctx, keys...).Err(); err != nil {
						t.Fatal(err)
					}
				}
				start := time.Now()
				got, err := f()
				elapsed := time.Since(start).Microseconds()
				if err != nil || !slices.Equal(want, got) {
					t.Fatalf("%s: got %v (%v), want %v", mode, got, err, want)
				}
				if i >= 5 {
					times = append(times, elapsed)
				}
			}
			slices.Sort(times)
			t.Logf("authors=%d mode=%s p50=%dus p95=%dus", authors, mode, times[24], times[47])
		}
	}
}
