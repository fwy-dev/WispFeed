package posts

import (
	"context"
	"strconv"
	"time"

	"github.com/fwy-dev/WispFeed/internal/platform/cache"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/redis/go-redis/v9"
)

const (
	postInvalidateChannel = "cache:inv:post_entity"
	userInvalidateChannel = "cache:inv:user_brief"
)

// CachedPost 保存跨访问者共享的帖子数据（不含个性化 liked，也不冗余易变的作者头像/用户名）。
type CachedPost struct {
	Published
	Likes    int `json:"likes"`
	Comments int `json:"comments"`
}

// AuthorBrief 保存作者公开资料；改名或换头像时仅需 O(1) 失效单条用户键，无需扫描其所有帖子。
type AuthorBrief struct {
	ID        int64  `json:"id"`
	Handle    string `json:"handle"`
	AvatarURL string `json:"avatar_url,omitempty"`
}

// EntityCache 封装帖子与作者资料的 L1(本地 LRU) + L2(Redis) + L3(DB + singleflight) 三级缓存。
type EntityCache struct {
	posts *cache.Tiered[int64, CachedPost]
	users *cache.Tiered[int64, AuthorBrief]
}

func NewEntityCache(rdb *redis.Client) *EntityCache {
	keyFn := func(id int64) string { return strconv.FormatInt(id, 10) }
	return &EntityCache{
		posts: cache.NewTiered[int64, CachedPost](cache.Options[int64]{
			Name:              "post_entity",
			Prefix:            "post:entity:",
			Redis:             rdb,
			KeyFunc:           keyFn,
			L1Cap:             4096,
			L1TTL:             5 * time.Second,
			L1Jitter:          2 * time.Second,
			L2TTL:             5 * time.Minute,
			L2Jitter:          60 * time.Second,
			NegativeTTL:       30 * time.Second,
			L2Timeout:         50 * time.Millisecond,
			LoadTimeout:       3 * time.Second,
			InvalidateChannel: postInvalidateChannel,
		}),
		users: cache.NewTiered[int64, AuthorBrief](cache.Options[int64]{
			Name:              "user_brief",
			Prefix:            "user:brief:",
			Redis:             rdb,
			KeyFunc:           keyFn,
			L1Cap:             4096,
			L1TTL:             10 * time.Second,
			L1Jitter:          3 * time.Second,
			L2TTL:             10 * time.Minute,
			L2Jitter:          120 * time.Second,
			NegativeTTL:       30 * time.Second,
			L2Timeout:         50 * time.Millisecond,
			LoadTimeout:       3 * time.Second,
			InvalidateChannel: userInvalidateChannel,
		}),
	}
}

// Subscribe 启动跨实例失效监听，使多实例部署下的 L1 本地缓存能够实时同步失效。
func (ec *EntityCache) Subscribe(ctx context.Context) {
	if ec == nil {
		return
	}
	go ec.posts.SubscribeInvalidations(ctx)
	go ec.users.SubscribeInvalidations(ctx)
}

func (ec *EntityCache) RegisterMetrics(reg prometheus.Registerer) {
	if ec == nil {
		return
	}
	ec.posts.RegisterMetrics(reg)
	ec.users.RegisterMetrics(reg)
}

func (ec *EntityCache) InvalidatePost(ctx context.Context, ids ...int64) {
	if ec == nil {
		return
	}
	ec.posts.Invalidate(ctx, ids...)
}

func (ec *EntityCache) InvalidateUser(ctx context.Context, ids ...int64) {
	if ec == nil {
		return
	}
	ec.users.Invalidate(ctx, ids...)
}

func (ec *EntityCache) PostStats() cache.Stats {
	if ec == nil {
		return cache.Stats{}
	}
	return ec.posts.Stats()
}

func (ec *EntityCache) UserStats() cache.Stats {
	if ec == nil {
		return cache.Stats{}
	}
	return ec.users.Stats()
}

func (ec *EntityCache) ClearLocal() {
	if ec == nil {
		return
	}
	ec.posts.ClearLocal()
	ec.users.ClearLocal()
}
