package cache_test

import (
	"context"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fwy-dev/WispFeed/internal/platform/cache"
	"github.com/fwy-dev/WispFeed/internal/platform/testdb"
	"github.com/redis/go-redis/v9"
)

type sample struct {
	ID   int64  `json:"id"`
	Body string `json:"body"`
}

func newSampleCache(rdb *redis.Client, channel string) *cache.Tiered[int64, sample] {
	return cache.NewTiered[int64, sample](cache.Options[int64]{
		Name:              "sample",
		Prefix:            "test:sample:",
		Redis:             rdb,
		KeyFunc:           func(id int64) string { return strconv.FormatInt(id, 10) },
		L1Cap:             16,
		L1TTL:             5 * time.Second,
		L1Jitter:          time.Millisecond,
		L2TTL:             time.Minute,
		L2Jitter:          time.Second,
		NegativeTTL:       10 * time.Second,
		L2Timeout:         100 * time.Millisecond,
		LoadTimeout:       2 * time.Second,
		InvalidateChannel: channel,
	})
}

func TestTieredL1L2L3AndSingleflight(t *testing.T) {
	rdb := testdb.Redis(t)
	ctx := t.Context()
	c := newSampleCache(rdb, "")

	// 1) 并发 30 个请求同时打向未命中热点 Key -> singleflight 合并为 1 次 L3 回源
	var loads atomic.Int64
	gate := make(chan struct{})
	const workers = 30
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-gate
			v, ok, err := c.Get(ctx, 42, func(_ context.Context, id int64) (sample, bool, error) {
				loads.Add(1)
				time.Sleep(30 * time.Millisecond)
				return sample{ID: id, Body: "hot post"}, true, nil
			})
			if err != nil || !ok || v.Body != "hot post" {
				errs <- err
			}
		}()
	}
	close(gate)
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent Get failed: %v", err)
	}
	if loads.Load() != 1 {
		t.Fatalf("expected 1 L3 DB load under singleflight, got %d", loads.Load())
	}
	st := c.Stats()
	if st.L3Hits != 1 || st.SingleflightShared == 0 {
		t.Fatalf("unexpected stats after breakdown test: %+v", st)
	}

	// 2) 第二次读取应直接命中 L1（0 次 Redis / 0 次 DB）
	beforeL1 := c.Stats().L1Hits
	v, ok, err := c.Get(ctx, 42, func(context.Context, int64) (sample, bool, error) {
		t.Fatal("should hit L1, not L3")
		return sample{}, false, nil
	})
	if err != nil || !ok || v.ID != 42 {
		t.Fatalf("L1 lookup failed: %+v %v %v", v, ok, err)
	}
	if c.Stats().L1Hits != beforeL1+1 {
		t.Fatalf("expected L1Hits=%d, got %+v", beforeL1+1, c.Stats())
	}

	// 3) 清空 L1，应命中 L2 Redis 并自动回填 L1
	beforeL2 := c.Stats().L2Hits
	c.ClearLocal()
	v, ok, err = c.Get(ctx, 42, func(context.Context, int64) (sample, bool, error) {
		t.Fatal("should hit L2 Redis, not L3")
		return sample{}, false, nil
	})
	if err != nil || !ok || v.Body != "hot post" {
		t.Fatalf("L2 lookup failed: %+v %v %v", v, ok, err)
	}
	if c.Stats().L2Hits != beforeL2+1 {
		t.Fatalf("expected L2Hits=%d, got %+v", beforeL2+1, c.Stats())
	}

	// 4) 防缓存穿透：不存在的 ID 只查 1 次 DB，后续在 L1/L2 直接命中空值占位
	var missLoads atomic.Int64
	for i := range 3 {
		if i == 2 {
			c.ClearLocal() // 验证 L2 Redis 也缓存了空值占位
		}
		_, ok, err := c.Get(ctx, 99999, func(context.Context, int64) (sample, bool, error) {
			missLoads.Add(1)
			return sample{}, false, nil
		})
		if err != nil || ok {
			t.Fatalf("expected not found, got ok=%v err=%v", ok, err)
		}
	}
	if missLoads.Load() != 1 {
		t.Fatalf("expected 1 DB query for missing key, got %d", missLoads.Load())
	}
	if c.Stats().NegativeHits != 2 {
		t.Fatalf("expected NegativeHits=2 (L1 + L2), got %+v", c.Stats())
	}
}

func TestTieredGetManyAndL2Fallback(t *testing.T) {
	// 指向不可达的 Redis 端口，验证 L2 超时自动降级到 L3 而不报错
	deadRdb := redis.NewClient(&redis.Options{
		Addr:        "127.0.0.1:1",
		DialTimeout: 20 * time.Millisecond,
		MaxRetries:  0,
	})
	t.Cleanup(func() { _ = deadRdb.Close() })

	c := newSampleCache(deadRdb, "")
	var batchCalls atomic.Int64
	got, err := c.GetMany(t.Context(), []int64{1, 2, 3}, func(_ context.Context, ids []int64) (map[int64]sample, error) {
		batchCalls.Add(1)
		return map[int64]sample{
			1: {ID: 1, Body: "one"},
			2: {ID: 2, Body: "two"},
		}, nil
	})
	if err != nil {
		t.Fatalf("expected graceful fallback to L3, got err: %v", err)
	}
	if len(got) != 2 || got[1].Body != "one" || got[2].Body != "two" {
		t.Fatalf("unexpected GetMany result: %+v", got)
	}
	if c.Stats().L2Fallbacks < 1 || batchCalls.Load() != 1 {
		t.Fatalf("expected L2 fallback and 1 L3 batch call, stats=%+v calls=%d", c.Stats(), batchCalls.Load())
	}

	// 再次查询 [1, 2, 3] 应全部由 L1（2 命中 + 1 空值）直接返回，不再触发 L3
	got2, err := c.GetMany(t.Context(), []int64{1, 2, 3}, func(context.Context, []int64) (map[int64]sample, error) {
		t.Fatal("should be served completely from L1")
		return nil, nil
	})
	if err != nil || len(got2) != 2 {
		t.Fatalf("L1 GetMany failed: %+v %v", got2, err)
	}
}

func TestTieredCrossInstancePubSubInvalidation(t *testing.T) {
	rdb := testdb.Redis(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	const ch = "test:cache:inv:sample"
	instA := newSampleCache(rdb, ch)
	instB := newSampleCache(rdb, ch)
	go instB.SubscribeInvalidations(ctx)

	// 等待订阅生效后再预热实例 B 的 L1 缓存
	time.Sleep(100 * time.Millisecond)
	_, ok, err := instB.Get(ctx, 7, func(_ context.Context, id int64) (sample, bool, error) {
		return sample{ID: id, Body: "v1"}, true, nil
	})
	if err != nil || !ok {
		t.Fatalf("warm instB failed: %v %v", ok, err)
	}

	// 实例 A 主动失效 key=7，实例 B 的 L1 应通过 Pub/Sub 被同步清除
	instA.Invalidate(ctx, 7)

	deadline := time.Now().Add(2 * time.Second)
	for {
		v, ok, err := instB.Get(ctx, 7, func(_ context.Context, id int64) (sample, bool, error) {
			return sample{ID: id, Body: "v2"}, true, nil
		})
		if err == nil && ok && v.Body == "v2" {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("instB L1 did not receive Pub/Sub invalidation in time, got %+v", v)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func TestLocalLRUEviction(t *testing.T) {
	l := cache.NewLocal[int](2)
	l.Set("a", 1, time.Minute)
	l.Set("b", 2, time.Minute)
	// 访问 "a" 使其成为最近使用，插入 "c" 时应淘汰 "b"
	if v, ok, _ := l.Get("a"); !ok || v != 1 {
		t.Fatalf("expected a=1, got %v %v", v, ok)
	}
	l.Set("c", 3, time.Minute)
	if _, ok, _ := l.Get("b"); ok {
		t.Fatal("expected LRU key b to be evicted")
	}
	if v, ok, _ := l.Get("a"); !ok || v != 1 {
		t.Fatalf("expected a to remain, got %v %v", v, ok)
	}
	if v, ok, _ := l.Get("c"); !ok || v != 3 {
		t.Fatalf("expected c to exist, got %v %v", v, ok)
	}
}

func TestDatasetResetClearsLocalCache(t *testing.T) {
	ctx := t.Context()
	rdb := testdb.Redis(t)
	c := newSampleCache(rdb, "test:cache:reset")
	go c.SubscribeInvalidations(ctx)
	deadline := time.Now().Add(3 * time.Second)
	for {
		n, err := rdb.PubSubNumSub(ctx, cache.ResetChannel).Result()
		if err != nil {
			t.Fatal(err)
		}
		if n[cache.ResetChannel] > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("未订阅重置通知")
		}
		time.Sleep(10 * time.Millisecond)
	}
	value := "before"
	load := func(_ context.Context, id int64) (sample, bool, error) { return sample{ID: id, Body: value}, true, nil }
	if _, ok, err := c.Get(ctx, 1, load); err != nil || !ok {
		t.Fatal("预热失败", err)
	}
	if err := rdb.Del(ctx, "test:sample:1").Err(); err != nil {
		t.Fatal(err)
	}
	if err := rdb.Publish(ctx, cache.ResetChannel, "reset").Err(); err != nil {
		t.Fatal(err)
	}
	value = "after"
	for time.Now().Before(deadline) {
		got, ok, err := c.Get(ctx, 1, load)
		if err != nil {
			t.Fatal(err)
		}
		if ok && got.Body == "after" {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("数据集重置后仍命中旧的本地缓存")
}
