package users

import (
	"context"
	"time"

	"github.com/fwy-dev/WispFeed/internal/platform/cache"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/redis/go-redis/v9"
)

// ProfileCache 为公开主页 GET /users/:handle 提供三级缓存（防穿透空值、防击穿 singleflight、防雪崩随机 TTL）。
type ProfileCache struct {
	profiles *cache.Tiered[string, Profile]
}

func NewProfileCache(rdb *redis.Client) *ProfileCache {
	return &ProfileCache{
		profiles: cache.NewTiered[string, Profile](cache.Options[string]{
			Name:              "user_profile",
			Prefix:            "user:profile:",
			Redis:             rdb,
			KeyFunc:           func(handle string) string { return handle },
			L1Cap:             4096,
			L1TTL:             5 * time.Second,
			L1Jitter:          2 * time.Second,
			L2TTL:             2 * time.Minute,
			L2Jitter:          30 * time.Second,
			NegativeTTL:       30 * time.Second,
			L2Timeout:         50 * time.Millisecond,
			LoadTimeout:       3 * time.Second,
			InvalidateChannel: "cache:inv:user_profile",
		}),
	}
}

func (pc *ProfileCache) Subscribe(ctx context.Context) {
	if pc == nil {
		return
	}
	go pc.profiles.SubscribeInvalidations(ctx)
}

func (pc *ProfileCache) RegisterMetrics(reg prometheus.Registerer) {
	if pc == nil {
		return
	}
	pc.profiles.RegisterMetrics(reg)
}

func (pc *ProfileCache) Invalidate(ctx context.Context, handles ...string) {
	if pc == nil || len(handles) == 0 {
		return
	}
	pc.profiles.Invalidate(ctx, handles...)
}

func (pc *ProfileCache) Stats() cache.Stats {
	if pc == nil {
		return cache.Stats{}
	}
	return pc.profiles.Stats()
}

func (pc *ProfileCache) ClearLocal() {
	if pc == nil {
		return
	}
	pc.profiles.ClearLocal()
}
