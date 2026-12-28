// timeline 包用 Redis 有序集合维护读者的首页帖子 ID，内置 singleflight 防击穿、随机 TTL 防雪崩与 Redis 故障降级。
package timeline

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"math/rand/v2"
	"slices"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/fwy-dev/WispFeed/internal/live"
	"github.com/fwy-dev/WispFeed/internal/platform/cache"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/redis/go-redis/v9"
	"golang.org/x/sync/singleflight"
	"gorm.io/gorm"
)

// 每条时间线保留的最大帖子数
const Max = 800

// 时间线基础过期时间与防雪崩随机抖动窗口
const (
	ttl       = 7 * 24 * time.Hour
	ttlJitter = 12 * time.Hour
)

type Store struct {
	db             *gorm.DB
	rdb            *redis.Client
	big            int // 达到该粉丝数后改为读时拉取
	redisTimeout   time.Duration
	sf             singleflight.Group
	fallbacks      atomic.Int64
	sfShared       atomic.Int64
	celebHits      atomic.Int64
	celebMisses    atomic.Int64
	timelineHits   atomic.Int64
	timelineMisses atomic.Int64
	rebuilds       atomic.Int64
	sqlReads       atomic.Int64
	visibility     prometheus.Histogram
}

func New(db *gorm.DB, rdb *redis.Client, big int) *Store {
	return &Store{
		db:           db,
		rdb:          rdb,
		big:          big,
		redisTimeout: 100 * time.Millisecond,
		visibility: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name:    "feed_post_visibility_seconds",
			Help:    "End-to-end delay from post creation to fan-out or celebrity cache visibility.",
			Buckets: []float64{.01, .025, .05, .1, .25, .5, 1, 2.5, 5, 10, 30},
		}),
	}
}

func (s *Store) Fallbacks() int64          { return s.fallbacks.Load() }
func (s *Store) SingleflightShared() int64 { return s.sfShared.Load() }
func (s *Store) CelebrityHits() int64      { return s.celebHits.Load() }
func (s *Store) CelebrityMisses() int64    { return s.celebMisses.Load() }

// RegisterMetrics 暴露时间线命中/重建/降级、大 V 发帖缓存命中与发帖可见延迟指标。
func (s *Store) RegisterMetrics(reg prometheus.Registerer) {
	if reg == nil {
		return
	}
	_ = reg.Register(prometheus.NewCounterFunc(prometheus.CounterOpts{
		Name: "feed_timeline_hits_total",
		Help: "Timeline reads that hit the reader ZSET cache in Redis.",
	}, func() float64 { return float64(s.timelineHits.Load()) }))
	_ = reg.Register(prometheus.NewCounterFunc(prometheus.CounterOpts{
		Name: "feed_timeline_misses_total",
		Help: "Timeline reads that missed the reader ZSET cache and triggered a rebuild.",
	}, func() float64 { return float64(s.timelineMisses.Load()) }))
	_ = reg.Register(prometheus.NewCounterFunc(prometheus.CounterOpts{
		Name: "feed_timeline_rebuilds_total",
		Help: "Timeline ZSET cache rebuilds executed against PostgreSQL.",
	}, func() float64 { return float64(s.rebuilds.Load()) }))
	_ = reg.Register(prometheus.NewCounterFunc(prometheus.CounterOpts{
		Name: "feed_timeline_sql_reads_total",
		Help: "Timeline database fromFollows queries (fallbacks, deep pagination, or celebrity SQL merge).",
	}, func() float64 { return float64(s.sqlReads.Load()) }))
	_ = reg.Register(prometheus.NewCounterFunc(prometheus.CounterOpts{
		Name: "feed_timeline_fallbacks_total",
		Help: "Timeline reads that fell back to PostgreSQL because Redis failed or timed out.",
	}, func() float64 { return float64(s.fallbacks.Load()) }))
	_ = reg.Register(prometheus.NewCounterFunc(prometheus.CounterOpts{
		Name: "feed_timeline_singleflight_shared_total",
		Help: "Concurrent timeline rebuild requests coalesced via singleflight.",
	}, func() float64 { return float64(s.sfShared.Load()) }))
	_ = reg.Register(prometheus.NewCounterFunc(prometheus.CounterOpts{
		Name: "feed_celebrity_cache_hits_total",
		Help: "Celebrity author timeline ZSET cache hits during pull-merge.",
	}, func() float64 { return float64(s.celebHits.Load()) }))
	_ = reg.Register(prometheus.NewCounterFunc(prometheus.CounterOpts{
		Name: "feed_celebrity_cache_misses_total",
		Help: "Celebrity author timeline ZSET cache misses before choosing a refill or a database read.",
	}, func() float64 { return float64(s.celebMisses.Load()) }))
	if s.visibility != nil {
		_ = reg.Register(s.visibility)
	}
}

// 读者在 Redis 中的时间线键
func key(user int64) string {
	return "timeline:" + strconv.FormatInt(user, 10)
}

// 只向已存在的时间线写入，未访问的读者不提前建缓存
var add = redis.NewScript(`
if redis.call('EXISTS', KEYS[1]) == 0 then
	return 0
end
redis.call('ZADD', KEYS[1], ARGV[1], ARGV[1])
return redis.call('ZREMRANGEBYRANK', KEYS[1], 1, -ARGV[2] - 1)`)

// 向作者的关注者推送帖子；大账号同步更新其作者发帖缓存供读扩散合并。
func (s *Store) Push(ctx context.Context, author, post int64) error {
	var followersCount int
	var createdAt time.Time
	err := s.db.WithContext(ctx).Raw(`
		select u.followers_count, p.created_at
		from users u
		join posts p on p.user_id = u.id and p.id = ?
		where u.id = ?`,
		post, author).Row().Scan(&followersCount, &createdAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil // 已删除的帖子无需再投递。
	}
	if err != nil {
		return err
	} // 查询失败要交还 Worker 安排重试。
	observeVisibility := func() {
		if s.visibility != nil && !createdAt.IsZero() {
			if d := time.Since(createdAt).Seconds(); d >= 0 {
				s.visibility.Observe(d)
			}
		}
	}
	if followersCount >= s.big {
		if err := s.pushAuthorPost(ctx, author, post); err != nil {
			return err
		}
		observeVisibility()
		return nil
	}
	var followers []int64
	err = s.db.WithContext(ctx).Raw(`
		select follower_id
		from follows
		where followee_id = ?`, author).Scan(&followers).Error
	if err != nil {
		return err
	}
	if len(followers) == 0 {
		observeVisibility()
		return nil
	}
	// 预加载脚本后按哈希批量调用
	if err := add.Load(ctx, s.rdb).Err(); err != nil {
		return err
	}
	news := live.Event{Kind: "post", Data: fmt.Appendf(nil, `{"post_id":%d}`, post)}
	pipe := s.rdb.Pipeline()
	for _, id := range followers {
		add.EvalSha(ctx, pipe, []string{key(id)}, post, Max)
		live.Publish(ctx, pipe, id, news)
	}
	if _, err = pipe.Exec(ctx); err != nil {
		return err
	}
	observeVisibility()
	return nil
}

// 向关注者分发单条帖子的任务类型
const FanOut = "fanout"

// 分发任务的参数
type FanOutArgs struct {
	Author int64 `json:"author"`
	Post   int64 `json:"post"`
}

// 解析任务并推送帖子
func (s *Store) RunFanOut(ctx context.Context, payload []byte) error {
	var a FanOutArgs
	if err := json.Unmarshal(payload, &a); err != nil {
		return err
	}
	return s.Push(ctx, a.Author, a.Post)
}

// 按 ID 降序读取游标之前的帖子；缓存缺失时通过 singleflight 合并回源重建，Redis 故障时自动降级直查数据库。
func (s *Store) Page(ctx context.Context, db *gorm.DB, user, cursor int64, n int) ([]int64, error) {
	if s.rdb == nil {
		s.fallbacks.Add(1)
		return s.fromFollows(ctx, db, user, cursor, n, 0)
	}
	below := redis.ZRangeArgs{
		Key: key(user), Start: "(" + strconv.FormatInt(cursor, 10), Stop: 0,
		ByScore: true, Rev: true, Count: int64(n),
	}
	rctx, cancel := context.WithTimeout(ctx, s.redisTimeout)
	var ids []int64
	err := s.rdb.ZRangeArgs(rctx, below).ScanSlice(&ids)
	cancel()

	if err == nil && len(ids) == 0 { // 连占位标记都不存在，需通过 singleflight 合并重建时间线
		s.timelineMisses.Add(1)
		if buildErr := s.build(ctx, user); buildErr == nil {
			rctx2, cancel2 := context.WithTimeout(ctx, s.redisTimeout)
			err = s.rdb.ZRangeArgs(rctx2, below).ScanSlice(&ids)
			cancel2()
		} else {
			err = buildErr
		}
	} else if err == nil {
		s.timelineHits.Add(1)
	}
	if err != nil {
		// Redis 不可用或超时时自动降级直查数据库，避免核心关注流直接返回 500。
		s.fallbacks.Add(1)
		slog.Warn("timeline redis unavailable, falling back to database", "user", user, "error", err)
		return s.fromFollows(ctx, db, user, cursor, n, 0)
	}
	if len(ids) < n || ids[n-1] <= 0 { // 已到缓存末尾，剩余部分从数据库读取
		return s.fromFollows(ctx, db, user, cursor, n, 0)
	}
	pulled, err := s.pullCelebrities(ctx, db, user, cursor, n)
	if err != nil {
		return nil, err
	}
	return merge(ids, pulled, n), nil
}

// 合并 ID 并降序去重，最多保留指定条数
func merge(a, b []int64, n int) []int64 {
	ids := slices.Concat(a, b)
	slices.SortFunc(ids, func(x, y int64) int { return cmp.Compare(y, x) })
	ids = slices.Compact(ids)
	return ids[:min(n, len(ids))]
}

// 直接查询满足粉丝阈值的关注账号并合并最新帖子
func (s *Store) fromFollows(
	ctx context.Context, db *gorm.DB, user, cursor int64, n, atLeast int,
) ([]int64, error) {
	s.sqlReads.Add(1)
	var ids []int64
	err := db.WithContext(ctx).Raw(`
		select p.id
		from follows f
		join users u on u.id = f.followee_id and u.followers_count >= ?
		cross join lateral (
			select id
			from posts
			where user_id = f.followee_id and id < ?
			order by id desc
			limit ?
		) p
		where f.follower_id = ?
		order by p.id desc
		limit ?`, atLeast, cursor, n, user, n).Scan(&ids).Error
	return ids, err
}

// build 使用 singleflight 合并同一读者的并发重建请求，避免热点用户时间线过期瞬间击穿主库。
func (s *Store) build(ctx context.Context, user int64) error {
	_, err, shared := s.sf.Do(strconv.FormatInt(user, 10), func() (any, error) {
		buildCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		return nil, s.buildOnce(buildCtx, user)
	})
	if shared {
		s.sfShared.Add(1)
	}
	return err
}

// 重建期间保留一个负数标记，允许并发分发写入。中途失败时标记自行过期。
// 取关删键或另一轮重建后，旧请求不能再把过时的关注关系回填到新键。
var beginFill = redis.NewScript(`
if redis.call('EXISTS',KEYS[1]) == 1 then return 0 end
redis.call('ZADD',KEYS[1],0,ARGV[1])
redis.call('EXPIRE',KEYS[1],10)
return 1`)

var finishFill = redis.NewScript(`
if redis.call('ZREM',KEYS[1],ARGV[1]) == 0 then return 0 end
redis.call('ZADD',KEYS[1],0,'0')
for i=4,#ARGV do redis.call('ZADD',KEYS[1],ARGV[i],ARGV[i]) end
redis.call('ZREMRANGEBYRANK',KEYS[1],1,-ARGV[2]-1)
redis.call('EXPIRE',KEYS[1],ARGV[3])
return 1`)

func (s *Store) fill(ctx context.Context, name string, ttl time.Duration, load func() ([]int64, error)) error {
	marker := -1 - rand.Int64()
	rctx, cancel := context.WithTimeout(ctx, s.redisTimeout)
	started, err := beginFill.Run(rctx, s.rdb, []string{name}, marker).Int()
	cancel()
	if err != nil || started == 0 {
		return err
	}
	ids, err := load()
	if err != nil {
		return err
	}
	args := []any{marker, Max, int64(ttl / time.Second)}
	for _, id := range ids {
		args = append(args, id)
	}
	rctx, cancel = context.WithTimeout(ctx, 2*s.redisTimeout)
	defer cancel()
	return finishFill.Run(rctx, s.rdb, []string{name}, args...).Err()
}

func (s *Store) buildOnce(ctx context.Context, user int64) error {
	s.rebuilds.Add(1)
	return s.fill(ctx, key(user), cache.JitteredTTL(ttl, ttlJitter), func() ([]int64, error) {
		return s.fromFollows(ctx, s.db, user, math.MaxInt64, Max, 0)
	})
}

// 移除读者缓存，下次读取时重建；Redis 短暂异常时不阻断主流程。
func (s *Store) Drop(ctx context.Context, user int64) error {
	if s.rdb == nil {
		return nil
	}
	rctx, cancel := context.WithTimeout(ctx, s.redisTimeout)
	defer cancel()
	return s.rdb.Del(rctx, key(user)).Err()
}
