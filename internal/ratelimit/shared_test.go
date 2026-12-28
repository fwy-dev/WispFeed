package ratelimit

import (
	"context"
	"testing"
	"time"
)

// 通过键过期自动回收闲置令牌桶
func TestSharedBucketExpires(t *testing.T) {
	s, _ := shared(t, 3, 60)
	s.Allow(context.Background(), "ann")
	ttl := s.rdb.PTTL(context.Background(), "ratelimit:test:ann").Val()
	if ttl <= 0 || ttl > 3*time.Second {
		t.Fatalf("the bucket expires in %v, want within three seconds", ttl)
	}
}

// 实例时钟落后时不能倒退桶的时间
func TestSharedClockBehind(t *testing.T) {
	s, clock := shared(t, 1, 60)
	ask := func() bool {
		res, err := s.Allow(context.Background(), "ann")
		if err != nil {
			t.Fatal(err)
		}
		return res.Allowed
	}
	if !ask() {
		t.Fatal("the first request was refused")
	}
	*clock = clock.Add(-10 * time.Second) // 模拟慢十秒的第二台服务器
	if ask() {
		t.Fatal("a clock that runs behind got a token")
	}
	*clock = clock.Add(10*time.Second + 500*time.Millisecond) // 首台服务器的时钟推进半秒
	if ask() {
		t.Fatal("half a second bought a whole token")
	}
}
