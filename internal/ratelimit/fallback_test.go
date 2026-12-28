package ratelimit

import (
	"context"
	"errors"
	"testing"
	"time"
)

// 可模拟故障的限流器
type flaky struct {
	*Limiter
	down  bool
	asked int
}

func (f *flaky) Allow(ctx context.Context, key string) (Result, error) {
	f.asked++
	if f.down {
		return Result{}, errors.New("redis is away")
	}
	return f.Limiter.Allow(ctx, key)
}

// 组装可注入故障的测试限流器
func fallback() (*Fallback, *flaky, *time.Time) {
	clock := noon
	now := func() time.Time { return clock }
	first, spare := &flaky{Limiter: New("test", 2, 60)}, New("test", 2, 60)
	first.now, spare.now = now, now
	f := NewFallback(first, spare)
	f.now = now
	return f, first, &clock
}

func TestFallback(t *testing.T) {
	f, first, clock := fallback()
	steps := []struct {
		wait  time.Duration
		down  bool // 主限流器是否暂停
		left  int  // 本次响应的桶中剩余令牌
		asked int  // 主限流器累计调用次数
	}{
		{0, false, 1, 1},           // 共享桶从两个令牌扣除一个
		{0, true, 1, 2},            // 主限流器失败后改用备用桶
		{0, true, 0, 2},            // 一秒内跳过主限流器
		{time.Second, true, 0, 3},  // 冷却后首次探测仍失败，再次回退
		{time.Second, false, 1, 4}, // 主限流器恢复，其令牌桶已有两秒补充时间
		{0, false, 0, 5},           // 恢复后每次请求都访问共享桶
	}
	for i, s := range steps {
		*clock = clock.Add(s.wait)
		first.down = s.down
		res, err := f.Allow(context.Background(), "ann")
		if err != nil || !res.Allowed || res.Remaining != s.left || first.asked != s.asked {
			t.Fatalf("step %d: got %+v (%v) after asking %d times, want %d left after %d",
				i+1, res, err, first.asked, s.left, s.asked)
		}
	}
}

// 模拟 Redis 长时间无响应
type stuck struct{ Allower }

func (stuck) Allow(ctx context.Context, _ string) (Result, error) {
	<-ctx.Done()
	return Result{}, ctx.Err()
}

func TestFallbackDoesNotWait(t *testing.T) {
	f, first, _ := fallback()
	f.Allower, f.patience = stuck{first}, time.Millisecond
	began := time.Now()
	res, err := f.Allow(context.Background(), "ann")
	if err != nil || !res.Allowed {
		t.Fatalf("got %+v (%v), want a yes from the spare", res, err)
	}
	if took := time.Since(began); took > time.Second {
		t.Fatalf("the answer took %v", took)
	}
}
