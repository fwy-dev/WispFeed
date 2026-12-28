package ratelimit

import (
	"context"
	"log/slog"
	"sync/atomic"
	"time"
)

// 优先使用共享限流器，故障时暂时切换到本机
type Fallback struct {
	Allower                // 共享的 Redis 令牌桶
	spare    Allower       // 进程内备用令牌桶
	patience time.Duration // 共享限流器响应期限
	pause    time.Duration // 故障后的暂停时长
	now      func() time.Time
	until    atomic.Int64 // 暂停截止时间的纳秒时间戳，零表示未暂停
}

// 组合共享限流器和备用限流器
func NewFallback(shared, spare Allower) *Fallback {
	return &Fallback{
		Allower:  shared,
		spare:    spare,
		patience: 250 * time.Millisecond,
		pause:    time.Second,
		now:      time.Now,
	}
}

// 从共享桶或备用桶扣除令牌
func (f *Fallback) Allow(ctx context.Context, key string) (Result, error) {
	now, until := f.now(), f.until.Load()
	next := now.Add(f.pause).UnixNano()
	if until != 0 && (now.UnixNano() < until || !f.until.CompareAndSwap(until, next)) {
		return f.spare.Allow(ctx, key)
	}
	brief, cancel := context.WithTimeout(ctx, f.patience)
	defer cancel()
	res, err := f.Allower.Allow(brief, key)
	name, _ := f.Policy()
	if err == nil {
		if until != 0 {
			f.until.Store(0)
			slog.Info("rate limit is shared again", "limit", name)
		}
		return res, nil
	}
	if ctx.Err() != nil {
		return Result{}, ctx.Err()
	}
	if until == 0 && f.until.CompareAndSwap(0, next) {
		slog.Warn("rate limit falls back to this server's memory", "limit", name, "error", err)
	}
	return f.spare.Allow(ctx, key)
}

// 使用备用限流器期间返回 1
func (f *Fallback) Away() int {
	if f.until.Load() != 0 {
		return 1
	}
	return 0
}
