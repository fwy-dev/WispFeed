package main

import (
	"context"
	"fmt"
	"math/rand/v2"
	"strconv"
	"time"

	"github.com/fwy-dev/WispFeed/internal/hot"
	"github.com/fwy-dev/WispFeed/internal/platform/cache"
	"github.com/redis/go-redis/v9"
)

const (
	seedSeenWindow = 7 * 24 * time.Hour
	seedSeenMax    = 1000
)

// seedRedis 清理旧数据集残留的时间线/实体/已读/热榜缓存，并写入可复现的已读帖子记录与近期热榜桶。
func seedRedis(ctx context.Context, rdb *redis.Client, opts Options, res *seedResult, now time.Time) (RedisSummary, error) {
	if rdb == nil {
		return RedisSummary{Enabled: false, SkippedReason: "REDIS_URL 未配置"}, nil
	}

	start := time.Now()
	// 重置数据集后清理依赖旧帖子/用户 ID 的缓存键，避免缓存污染（前缀与实体/主页缓存完全对齐）。
	prefixes := []string{
		"timeline:*",
		"author:posts:*",
		"seen:user:*",
		"hot:post:*",
		"post:entity:*",
		"user:brief:*",
		"user:profile:*",
	}
	for _, pattern := range prefixes {
		if err := unlinkByPattern(ctx, rdb, pattern); err != nil {
			return RedisSummary{}, fmt.Errorf("clean redis %s: %w", pattern, err)
		}
	}

	// Web 造数不会重启压测 API，Redis 键失效后还要清除各副本的进程内缓存。
	if err := rdb.Publish(ctx, cache.ResetChannel, "reset").Err(); err != nil {
		return RedisSummary{}, fmt.Errorf("通知本地缓存失效: %w", err)
	}
	if opts.SkipRedis {
		return RedisSummary{SkippedReason: "已指定 --skip-redis，旧缓存已清理"}, nil
	}

	r := rand.New(rand.NewPCG(opts.Seed, 6))
	// 选出需要写入已读帖子记录的代表用户：全部大 V + 活跃用户样本 + 6 个路径测试账号。
	seenUsers := make([]int64, 0, min(opts.Users, 2000))
	limitRegular := min(opts.Users-len(res.probeUserIDs), 1994)
	for uid := int64(1); uid <= int64(limitRegular); uid++ {
		seenUsers = append(seenUsers, uid)
	}
	seenUsers = append(seenUsers, res.probeUserIDs...)

	// 候选已读帖子池：热门帖子 + 近期帖子。
	pool := make([]int64, 0, len(res.hotPosts)+len(res.recentPosts))
	seenPool := make(map[int64]struct{}, len(res.hotPosts)+len(res.recentPosts))
	for _, p := range res.hotPosts {
		if _, ok := seenPool[p.id]; !ok {
			seenPool[p.id] = struct{}{}
			pool = append(pool, p.id)
		}
	}
	for _, p := range res.recentPosts {
		if _, ok := seenPool[p.id]; !ok {
			seenPool[p.id] = struct{}{}
			pool = append(pool, p.id)
		}
	}

	var totalSeen int64
	if len(pool) > 0 {
		pipe := rdb.Pipeline()
		pending := 0
		flushPipe := func() error {
			if pending == 0 {
				return nil
			}
			_, err := pipe.Exec(ctx)
			pending = 0
			return err
		}

		for _, uid := range seenUsers {
			count := min(len(pool), 12+r.IntN(48))
			picked := make(map[int64]struct{}, count)
			members := make([]redis.Z, 0, count)
			for len(picked) < count {
				pid := pool[r.IntN(len(pool))]
				if _, dup := picked[pid]; dup {
					continue
				}
				picked[pid] = struct{}{}
				age := time.Duration(1+r.IntN(6*24*60)) * time.Minute
				score := float64(now.Add(-age).UnixMilli())
				members = append(members, redis.Z{Score: score, Member: pid})
			}
			key := "seen:user:" + strconv.FormatInt(uid, 10)
			pipe.ZAddArgs(ctx, key, redis.ZAddArgs{GT: true, Members: members})
			pipe.ZRemRangeByRank(ctx, key, 0, -seedSeenMax-1)
			pipe.Expire(ctx, key, seedSeenWindow)
			totalSeen += int64(len(members))
			pending++
			if pending >= 100 {
				if err := flushPipe(); err != nil {
					return RedisSummary{}, fmt.Errorf("seed seen history: %w", err)
				}
			}
		}
		if err := flushPipe(); err != nil {
			return RedisSummary{}, fmt.Errorf("seed seen history flush: %w", err)
		}
	}

	// 将头部热门帖子的模拟互动写入最近 60 分钟热度桶，使 /explore/hot 立即有真实中文热榜。
	hotCount := min(len(res.hotPosts), 50)
	if hotCount > 0 {
		minuteNow := now.UTC().Truncate(time.Minute)
		pipe := rdb.Pipeline()
		touchedBuckets := make(map[string]struct{}, hot.WindowMinutes)
		for idx := 0; idx < hotCount; idx++ {
			pid := strconv.FormatInt(res.hotPosts[idx].id, 10)
			// 越靠前热度越高，分散落在最近 55 分钟内的 3 个分钟桶中。
			baseScore := float64((hotCount-idx)*6 + 10)
			for b := 0; b < 3; b++ {
				offsetMin := (idx*3 + b*13) % 55
				bucket := "hot:post:1m:" + minuteNow.Add(-time.Duration(offsetMin)*time.Minute).Format("200601021504")
				part := baseScore / 3.0
				pipe.ZIncrBy(ctx, bucket, part, pid)
				touchedBuckets[bucket] = struct{}{}
			}
		}
		for bucket := range touchedBuckets {
			pipe.Expire(ctx, bucket, hot.BucketTTL)
		}
		if _, err := pipe.Exec(ctx); err != nil {
			return RedisSummary{}, fmt.Errorf("seed hot buckets: %w", err)
		}
	}

	fmt.Printf("%-14s %9d keys  %5.1fs (seen=%d entries, hot=%d posts)\n",
		"redis", len(seenUsers), time.Since(start).Seconds(), totalSeen, hotCount)
	return RedisSummary{
		Enabled:     true,
		SeenUsers:   len(seenUsers),
		SeenEntries: totalSeen,
		HotPosts:    hotCount,
	}, nil
}

func unlinkByPattern(ctx context.Context, rdb *redis.Client, pattern string) error {
	var cursor uint64
	for {
		keys, next, err := rdb.Scan(ctx, cursor, pattern, 500).Result()
		if err != nil {
			return err
		}
		if len(keys) > 0 {
			if err := rdb.Unlink(ctx, keys...).Err(); err != nil {
				return err
			}
		}
		cursor = next
		if cursor == 0 {
			return nil
		}
	}
}
