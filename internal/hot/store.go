// hot 包实现基于 Redis 分钟时间窗口的滚动热榜与快照稳定分页
package hot

import (
	"context"
	"log/slog"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"
)

const (
	// 滚动热榜统计最近 60 分钟的互动热度
	WindowMinutes = 60
	// 分钟桶保留 2 小时，确保任意 60 分钟窗口合并完整
	BucketTTL = 2 * time.Hour
	// 合并后的快照保留 2 分钟，供翻页稳定读取同一排名视图
	SnapshotTTL = 2 * time.Minute

	// 热度权重：点赞 +1，评论/回复 +2
	LikeWeight    = 1.0
	CommentWeight = 2.0
)

// Recorder 由点赞和评论服务在事务提交后调用，写入近期热度。
type Recorder interface {
	Record(ctx context.Context, postID int64, delta float64)
}

// Entry 表示快照中单个帖子的 ID 及其窗口内热度分。
type Entry struct {
	PostID int64
	Score  float64
}

type Store struct {
	rdb    *redis.Client
	now    func() time.Time
	window int
}

func NewStore(rdb *redis.Client) *Store {
	return &Store{
		rdb:    rdb,
		now:    time.Now,
		window: WindowMinutes,
	}
}

func bucketKey(t time.Time) string {
	return "hot:post:1m:" + t.UTC().Format("200601021504")
}

func snapshotKey(t time.Time) string {
	return "hot:post:merge:1m:" + t.UTC().Format("200601021504")
}

// Record 以尽力而为方式更新当前分钟桶热度；Redis 短暂不可用不影响主业务写入。
func (s *Store) Record(ctx context.Context, postID int64, delta float64) {
	if s == nil || s.rdb == nil || postID <= 0 || delta == 0 {
		return
	}
	opCtx, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancel()

	key := bucketKey(s.now().UTC().Truncate(time.Minute))
	member := strconv.FormatInt(postID, 10)
	pipe := s.rdb.Pipeline()
	pipe.ZIncrBy(opCtx, key, delta, member)
	pipe.Expire(opCtx, key, BucketTTL)
	if _, err := pipe.Exec(opCtx); err != nil {
		slog.Warn("hot score was not recorded", "post_id", postID, "error", err)
	}
}

// 相同分钟只发布一份完整快照。并发首读不能覆盖已读过的排名或看到尚未过滤的中间态。
var buildSnapshot = redis.NewScript(`
if redis.call('EXISTS', KEYS[1]) == 0 then
 redis.call('ZUNIONSTORE', KEYS[1], #KEYS-1, unpack(KEYS, 2))
 redis.call('ZREMRANGEBYSCORE', KEYS[1], '-inf', '0')
 redis.call('EXPIRE', KEYS[1], ARGV[1])
end
return 1`)

// SnapshotPage 按分钟快照 asOf 读取 [offset, offset+limit) 区间；
// 若快照不存在则合并最近 window 个分钟桶并缓存 SnapshotTTL。
func (s *Store) SnapshotPage(ctx context.Context, asOf time.Time, offset, limit int) ([]Entry, bool, bool) {
	if s == nil || s.rdb == nil {
		return nil, false, false
	}
	opCtx, cancel := context.WithTimeout(ctx, 150*time.Millisecond)
	defer cancel()

	minute := asOf.UTC().Truncate(time.Minute)
	dest := snapshotKey(minute)
	// 只有首屏允许创建。后续页沿用旧快照，过期时结束，不能按新分数重建旧 offset。
	if offset == 0 {
		keys := make([]string, 1, s.window+1)
		keys[0] = dest
		for i := range s.window {
			keys = append(keys, bucketKey(minute.Add(-time.Duration(i)*time.Minute)))
		}
		if err := buildSnapshot.Run(opCtx, s.rdb, keys, int64(SnapshotTTL/time.Second)).Err(); err != nil {
			return nil, false, false
		}
	}

	// 多取一条以准确判断 has_more
	zs, err := s.rdb.ZRevRangeWithScores(opCtx, dest, int64(offset), int64(offset+limit)).Result()
	if err != nil {
		return nil, false, false
	}
	hasMore := len(zs) > limit
	if hasMore {
		zs = zs[:limit]
	}
	entries := make([]Entry, 0, len(zs))
	for _, z := range zs {
		raw, ok := z.Member.(string)
		if !ok {
			continue
		}
		id, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || id <= 0 {
			continue
		}
		entries = append(entries, Entry{PostID: id, Score: z.Score})
	}
	return entries, hasMore, true
}
