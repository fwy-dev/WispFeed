// ratelimit 包实现令牌桶限流
package ratelimit

import (
	"context"
	"sync"
	"time"
)

// 每个键对应一个独立的令牌桶
type Limiter struct {
	name      string
	burst     int
	perMinute int
	now       func() time.Time

	mu      sync.Mutex
	buckets map[string]bucket
	swept   time.Time
}

// 单个限流键的状态
type bucket struct {
	tokens float64
	seen   time.Time
}

// 按策略名称、速率和容量建立限流器
func New(name string, burst, perMinute int) *Limiter {
	return &Limiter{
		name:      name,
		burst:     burst,
		perMinute: perMinute,
		now:       time.Now,
		buckets:   make(map[string]bucket),
	}
}

// 单次限流结果
type Result struct {
	Allowed    bool
	Remaining  int
	RetryAfter time.Duration
}

// 返回策略名称和令牌配额
func (l *Limiter) Policy() (name string, perMinute int) {
	return l.name, l.perMinute
}

// 令牌充足时从指定桶扣除一个
func (l *Limiter) Allow(_ context.Context, key string) (Result, error) {
	burst, rate := float64(l.burst), float64(l.perMinute)/60
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	if now.Sub(l.swept) >= l.full() {
		l.sweep(now)
	}
	b, ok := l.buckets[key]
	if !ok {
		b = bucket{tokens: burst, seen: now}
	}
	b.tokens = min(burst, b.tokens+now.Sub(b.seen).Seconds()*rate)
	b.seen = now

	var res Result
	if b.tokens >= 1 {
		b.tokens--
		res.Allowed = true
	} else {
		res.RetryAfter = time.Duration((1 - b.tokens) / rate * float64(time.Second))
	}
	res.Remaining = int(b.tokens)
	l.buckets[key] = b
	return res, nil
}

// 空桶补满所需时间
func (l *Limiter) full() time.Duration {
	return time.Duration(l.burst) * time.Minute / time.Duration(l.perMinute)
}

// 移除长时间未使用的桶
func (l *Limiter) sweep(now time.Time) {
	for key, b := range l.buckets {
		if now.Sub(b.seen) >= l.full() {
			delete(l.buckets, key)
		}
	}
	l.swept = now
}
