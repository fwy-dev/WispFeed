package cache

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/redis/go-redis/v9"
	"golang.org/x/sync/singleflight"
)

// ResetChannel 在整批数据替换后通知各实例清空本地缓存，普通写入仍按键失效。
const ResetChannel = "cache:inv:reset"

const nullSentinel = "__CACHE_NULL__"

// Options 定义三级缓存的容量、TTL、随机抖动、超时降级与跨实例失效频道。
type Options[K comparable] struct {
	Name              string
	Prefix            string
	Redis             *redis.Client
	KeyFunc           func(K) string
	L1Cap             int
	L1TTL             time.Duration
	L1Jitter          time.Duration
	L2TTL             time.Duration
	L2Jitter          time.Duration
	NegativeTTL       time.Duration
	L2Timeout         time.Duration
	LoadTimeout       time.Duration
	InvalidateChannel string
}

// Stats 暴露各级命中、空值拦截、singleflight 合并与 Redis 降级计数，便于观测与测试断言。
type Stats struct {
	L1Hits             int64
	L2Hits             int64
	L3Hits             int64
	L3Misses           int64
	NegativeHits       int64
	SingleflightShared int64
	L2Fallbacks        int64
	Invalidations      int64
}

type counters struct {
	l1Hits        atomic.Int64
	l2Hits        atomic.Int64
	l3Hits        atomic.Int64
	l3Misses      atomic.Int64
	negativeHits  atomic.Int64
	sfShared      atomic.Int64
	l2Fallbacks   atomic.Int64
	invalidations atomic.Int64
}

// Tiered 实现 L1(进程内 LRU) -> L2(Redis, 带超时降级) -> L3(DB + singleflight) 三级缓存。
type Tiered[K comparable, V any] struct {
	opts  Options[K]
	local *Local[V]
	sf    singleflight.Group
	stat  counters
}

func NewTiered[K comparable, V any](opts Options[K]) *Tiered[K, V] {
	if opts.L1Cap <= 0 {
		opts.L1Cap = 4096
	}
	if opts.L1TTL <= 0 {
		opts.L1TTL = 5 * time.Second
	}
	if opts.L1Jitter < 0 {
		opts.L1Jitter = 0
	} else if opts.L1Jitter == 0 {
		opts.L1Jitter = 2 * time.Second
	}
	if opts.L2TTL <= 0 {
		opts.L2TTL = 5 * time.Minute
	}
	if opts.L2Jitter < 0 {
		opts.L2Jitter = 0
	} else if opts.L2Jitter == 0 {
		opts.L2Jitter = 60 * time.Second
	}
	if opts.NegativeTTL <= 0 {
		opts.NegativeTTL = 30 * time.Second
	}
	if opts.L2Timeout <= 0 {
		opts.L2Timeout = 50 * time.Millisecond
	}
	if opts.LoadTimeout <= 0 {
		opts.LoadTimeout = 3 * time.Second
	}
	return &Tiered[K, V]{
		opts:  opts,
		local: NewLocal[V](opts.L1Cap),
	}
}

func (t *Tiered[K, V]) fullKey(key K) string {
	return t.opts.Prefix + t.opts.KeyFunc(key)
}

func (t *Tiered[K, V]) l1NegTTL() time.Duration {
	return min(t.opts.L1TTL, t.opts.NegativeTTL)
}

func (t *Tiered[K, V]) Stats() Stats {
	return Stats{
		L1Hits:             t.stat.l1Hits.Load(),
		L2Hits:             t.stat.l2Hits.Load(),
		L3Hits:             t.stat.l3Hits.Load(),
		L3Misses:           t.stat.l3Misses.Load(),
		NegativeHits:       t.stat.negativeHits.Load(),
		SingleflightShared: t.stat.sfShared.Load(),
		L2Fallbacks:        t.stat.l2Fallbacks.Load(),
		Invalidations:      t.stat.invalidations.Load(),
	}
}

func (t *Tiered[K, V]) L1Len() int {
	return t.local.Len()
}

// ClearLocal 清空当前实例的 L1 本地缓存，用于重连自愈或测试隔离。
func (t *Tiered[K, V]) ClearLocal() {
	t.local.Clear()
}

type singleResult[V any] struct {
	val   V
	found bool
}

// Get 按 L1 -> L2 -> L3(singleflight) 顺序读取单个实体；不存在的键会写入短期空值缓存防穿透。
func (t *Tiered[K, V]) Get(
	ctx context.Context,
	key K,
	load func(context.Context, K) (V, bool, error),
) (V, bool, error) {
	fk := t.fullKey(key)

	// L1：进程内 LRU
	if val, hit, neg := t.local.Get(fk); hit {
		if neg {
			t.stat.negativeHits.Add(1)
			var zero V
			return zero, false, nil
		}
		t.stat.l1Hits.Add(1)
		return val, true, nil
	}

	// L2：Redis（带 50ms 短超时，故障时自动降级回源 L3）
	if t.opts.Redis != nil {
		rctx, cancel := context.WithTimeout(ctx, t.opts.L2Timeout)
		raw, err := t.opts.Redis.Get(rctx, fk).Result()
		cancel()
		switch {
		case err == nil:
			if raw == nullSentinel {
				t.local.SetNegative(fk, JitteredTTL(t.l1NegTTL(), t.opts.L1Jitter))
				t.stat.negativeHits.Add(1)
				var zero V
				return zero, false, nil
			}
			var val V
			if uErr := json.Unmarshal([]byte(raw), &val); uErr == nil {
				t.local.Set(fk, val, JitteredTTL(t.opts.L1TTL, t.opts.L1Jitter))
				t.stat.l2Hits.Add(1)
				return val, true, nil
			}
		case !errors.Is(err, redis.Nil):
			t.stat.l2Fallbacks.Add(1)
		}
	}

	// L3：singleflight 合并并发回源，脱离首个调用方取消信号避免牵连同批次等待者
	res, err, shared := t.sf.Do("k:"+fk, func() (any, error) {
		if val, hit, neg := t.local.Get(fk); hit {
			if neg {
				return singleResult[V]{found: false}, nil
			}
			return singleResult[V]{val: val, found: true}, nil
		}
		loadCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), t.opts.LoadTimeout)
		defer cancel()
		val, found, err := load(loadCtx, key)
		if err != nil {
			return nil, err
		}
		if !found {
			t.stat.l3Misses.Add(1)
			t.setNegative(loadCtx, fk)
			return singleResult[V]{found: false}, nil
		}
		t.stat.l3Hits.Add(1)
		t.setPositive(loadCtx, fk, val)
		return singleResult[V]{val: val, found: true}, nil
	})
	if shared {
		t.stat.sfShared.Add(1)
	}
	if err != nil {
		var zero V
		return zero, false, err
	}
	out := res.(singleResult[V])
	return out.val, out.found, nil
}

// GetMany 批量读取实体：L1 内存过滤 -> L2 Redis 单次 MGet -> L3 singleflight 批量回源与管道回填。
func (t *Tiered[K, V]) GetMany(
	ctx context.Context,
	keys []K,
	loadBatch func(context.Context, []K) (map[K]V, error),
) (map[K]V, error) {
	out := make(map[K]V, len(keys))
	if len(keys) == 0 {
		return out, nil
	}

	// 去重
	unique := make([]K, 0, len(keys))
	seen := make(map[K]struct{}, len(keys))
	for _, k := range keys {
		if _, ok := seen[k]; ok {
			continue
		}
		seen[k] = struct{}{}
		unique = append(unique, k)
	}

	// L1 过滤
	missedL1 := make([]K, 0, len(unique))
	for _, k := range unique {
		fk := t.fullKey(k)
		if val, hit, neg := t.local.Get(fk); hit {
			if neg {
				t.stat.negativeHits.Add(1)
			} else {
				t.stat.l1Hits.Add(1)
				out[k] = val
			}
			continue
		}
		missedL1 = append(missedL1, k)
	}
	if len(missedL1) == 0 {
		return out, nil
	}

	// L2 Redis 单次 MGet
	var missedL2 []K
	if t.opts.Redis != nil {
		rkeys := make([]string, len(missedL1))
		for i, k := range missedL1 {
			rkeys[i] = t.fullKey(k)
		}
		rctx, cancel := context.WithTimeout(ctx, t.opts.L2Timeout)
		vals, err := t.opts.Redis.MGet(rctx, rkeys...).Result()
		cancel()
		if err != nil {
			t.stat.l2Fallbacks.Add(1)
			missedL2 = missedL1
		} else {
			for i, raw := range vals {
				k := missedL1[i]
				fk := rkeys[i]
				s, ok := raw.(string)
				if !ok {
					missedL2 = append(missedL2, k)
					continue
				}
				if s == nullSentinel {
					t.local.SetNegative(fk, JitteredTTL(t.l1NegTTL(), t.opts.L1Jitter))
					t.stat.negativeHits.Add(1)
					continue
				}
				var v V
				if uErr := json.Unmarshal([]byte(s), &v); uErr != nil {
					missedL2 = append(missedL2, k)
					continue
				}
				t.local.Set(fk, v, JitteredTTL(t.opts.L1TTL, t.opts.L1Jitter))
				t.stat.l2Hits.Add(1)
				out[k] = v
			}
		}
	} else {
		missedL2 = missedL1
	}

	if len(missedL2) == 0 {
		return out, nil
	}

	// 单键回源复用 Get 的单键 singleflight，与单帖详情并发请求合并
	if len(missedL2) == 1 {
		k := missedL2[0]
		v, found, err := t.Get(ctx, k, func(c context.Context, single K) (V, bool, error) {
			m, err := loadBatch(c, []K{single})
			if err != nil {
				var zero V
				return zero, false, err
			}
			got, ok := m[single]
			return got, ok, nil
		})
		if err != nil {
			return nil, err
		}
		if found {
			out[k] = v
		}
		return out, nil
	}

	// 批量回源：按排序后的键构造稳定 batch singleflight key，一次 SQL + 一次 Redis Pipeline
	sorted := make([]string, len(missedL2))
	for i, k := range missedL2 {
		sorted[i] = t.opts.KeyFunc(k)
	}
	slices.Sort(sorted)
	sfKey := "b:" + t.opts.Prefix + strings.Join(sorted, ",")

	res, err, shared := t.sf.Do(sfKey, func() (any, error) {
		loadCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), t.opts.LoadTimeout)
		defer cancel()
		loaded, err := loadBatch(loadCtx, missedL2)
		if err != nil {
			return nil, err
		}
		var pipe redis.Pipeliner
		if t.opts.Redis != nil {
			pipe = t.opts.Redis.Pipeline()
		}
		for _, k := range missedL2 {
			fk := t.fullKey(k)
			if v, ok := loaded[k]; ok {
				t.stat.l3Hits.Add(1)
				t.local.Set(fk, v, JitteredTTL(t.opts.L1TTL, t.opts.L1Jitter))
				if pipe != nil {
					if b, mErr := json.Marshal(v); mErr == nil {
						pipe.Set(loadCtx, fk, b, JitteredTTL(t.opts.L2TTL, t.opts.L2Jitter))
					}
				}
			} else {
				t.stat.l3Misses.Add(1)
				t.local.SetNegative(fk, JitteredTTL(t.l1NegTTL(), t.opts.L1Jitter))
				if pipe != nil {
					pipe.Set(loadCtx, fk, nullSentinel, JitteredTTL(t.opts.NegativeTTL, t.opts.L1Jitter))
				}
			}
		}
		if pipe != nil {
			pctx, pcancel := context.WithTimeout(loadCtx, t.opts.L2Timeout*2)
			_, _ = pipe.Exec(pctx)
			pcancel()
		}
		return loaded, nil
	})
	if shared {
		t.stat.sfShared.Add(1)
	}
	if err != nil {
		return nil, err
	}
	for k, v := range res.(map[K]V) {
		out[k] = v
	}
	return out, nil
}

func (t *Tiered[K, V]) setPositive(ctx context.Context, fk string, val V) {
	t.local.Set(fk, val, JitteredTTL(t.opts.L1TTL, t.opts.L1Jitter))
	if t.opts.Redis == nil {
		return
	}
	b, err := json.Marshal(val)
	if err != nil {
		return
	}
	rctx, cancel := context.WithTimeout(ctx, t.opts.L2Timeout)
	defer cancel()
	_ = t.opts.Redis.Set(rctx, fk, b, JitteredTTL(t.opts.L2TTL, t.opts.L2Jitter)).Err()
}

func (t *Tiered[K, V]) setNegative(ctx context.Context, fk string) {
	t.local.SetNegative(fk, JitteredTTL(t.l1NegTTL(), t.opts.L1Jitter))
	if t.opts.Redis == nil {
		return
	}
	rctx, cancel := context.WithTimeout(ctx, t.opts.L2Timeout)
	defer cancel()
	_ = t.opts.Redis.Set(rctx, fk, nullSentinel, JitteredTTL(t.opts.NegativeTTL, t.opts.L1Jitter)).Err()
}

// Invalidate 立即删除本机 L1 与共享 L2，并通过 Pub/Sub 广播给其他 API 实例清空对应 L1 条目。
func (t *Tiered[K, V]) Invalidate(ctx context.Context, keys ...K) {
	if len(keys) == 0 {
		return
	}
	fullKeys := make([]string, len(keys))
	for i, k := range keys {
		fullKeys[i] = t.fullKey(k)
	}
	t.local.Delete(fullKeys...)
	t.stat.invalidations.Add(int64(len(fullKeys)))
	if t.opts.Redis == nil {
		return
	}
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), max(t.opts.L2Timeout*2, 100*time.Millisecond))
	defer cancel()
	pipe := t.opts.Redis.Pipeline()
	pipe.Del(rctx, fullKeys...)
	if t.opts.InvalidateChannel != "" {
		if payload, err := json.Marshal(fullKeys); err == nil {
			pipe.Publish(rctx, t.opts.InvalidateChannel, payload)
		}
	}
	_, _ = pipe.Exec(rctx)
}

// SubscribeInvalidations 监听跨实例失效广播；Redis 断线重连后清空本机 L1 以防止过期脏数据残留。
func (t *Tiered[K, V]) SubscribeInvalidations(ctx context.Context) {
	if t.opts.Redis == nil || t.opts.InvalidateChannel == "" {
		return
	}
	sub := t.opts.Redis.Subscribe(ctx, t.opts.InvalidateChannel, ResetChannel)
	defer sub.Close()
	ch := sub.ChannelWithSubscriptions()
	for {
		select {
		case <-ctx.Done():
			return
		case msg, ok := <-ch:
			if !ok {
				return
			}
			switch got := msg.(type) {
			case *redis.Subscription:
				// 订阅建立或重连后清空本机 L1，避免断网期间遗漏失效通知。
				t.local.Clear()
			case *redis.Message:
				if got.Channel == ResetChannel {
					t.local.Clear()
					continue
				}
				var keys []string
				if err := json.Unmarshal([]byte(got.Payload), &keys); err != nil {
					slog.Warn("bad cache invalidation message", "channel", t.opts.InvalidateChannel, "error", err)
					continue
				}
				t.local.Delete(keys...)
			}
		}
	}
}

// RegisterMetrics 将三级缓存的各级命中率、singleflight 合并与降级指标暴露给 Prometheus。
func (t *Tiered[K, V]) RegisterMetrics(reg prometheus.Registerer) {
	if reg == nil || t.opts.Name == "" {
		return
	}
	name := t.opts.Name
	events := []struct {
		label string
		fn    func() int64
	}{
		{"l1_hit", func() int64 { return t.stat.l1Hits.Load() }},
		{"l2_hit", func() int64 { return t.stat.l2Hits.Load() }},
		{"l3_hit", func() int64 { return t.stat.l3Hits.Load() }},
		{"l3_miss", func() int64 { return t.stat.l3Misses.Load() }},
		{"negative_hit", func() int64 { return t.stat.negativeHits.Load() }},
		{"sf_shared", func() int64 { return t.stat.sfShared.Load() }},
		{"l2_fallback", func() int64 { return t.stat.l2Fallbacks.Load() }},
		{"invalidate", func() int64 { return t.stat.invalidations.Load() }},
	}
	for _, ev := range events {
		fn := ev.fn
		_ = reg.Register(prometheus.NewCounterFunc(prometheus.CounterOpts{
			Name:        "feed_cache_events_total",
			Help:        "Tiered cache lookup, singleflight, fallback and invalidation events.",
			ConstLabels: prometheus.Labels{"cache": name, "event": ev.label},
		}, func() float64 { return float64(fn()) }))
	}
	_ = reg.Register(prometheus.NewGaugeFunc(prometheus.GaugeOpts{
		Name:        "feed_cache_l1_entries",
		Help:        "Current number of entries in the local L1 LRU cache.",
		ConstLabels: prometheus.Labels{"cache": name},
	}, func() float64 { return float64(t.local.Len()) }))
}
