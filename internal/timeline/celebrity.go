package timeline

import (
	"context"
	"math"
	"strconv"
	"time"

	"github.com/fwy-dev/WispFeed/internal/platform/cache"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
)

const (
	authorTTL       = 6 * time.Hour
	authorTTLJitter = 2 * time.Hour
)

func authorKey(user int64) string {
	return "author:posts:" + strconv.FormatInt(user, 10)
}

// pushAuthorPost 若大 V 的作者发帖缓存已存在，则增量写入新帖 ID 并截断到 Max 条。
func (s *Store) pushAuthorPost(ctx context.Context, author, post int64) error {
	if s.rdb == nil {
		return nil
	}
	rctx, cancel := context.WithTimeout(ctx, s.redisTimeout)
	defer cancel()
	return add.Run(rctx, s.rdb, []string{authorKey(author)}, post, Max).Err()
}

// RemoveAuthorPost 在作者删帖时主动从大 V 发帖缓存中剔除该帖子 ID。
func (s *Store) RemoveAuthorPost(ctx context.Context, author, post int64) {
	if s.rdb == nil {
		return
	}
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), s.redisTimeout)
	defer cancel()
	_ = s.rdb.ZRem(rctx, authorKey(author), post).Err()
}

// buildAuthorCache 使用 singleflight 重建大 V 发帖 ZSET，并叠加随机 TTL 防雪崩。
func (s *Store) buildAuthorCache(ctx context.Context, author int64) error {
	_, err, shared := s.sf.Do("author:"+strconv.FormatInt(author, 10), func() (any, error) {
		buildCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()

		return nil, s.fill(buildCtx, authorKey(author), cache.JitteredTTL(authorTTL, authorTTLJitter), func() ([]int64, error) {
			var ids []int64
			err := s.db.WithContext(buildCtx).Raw(`select id from posts where user_id = ? order by id desc limit ?`, author, Max).Scan(&ids).Error
			return ids, err
		})
	})
	if shared {
		s.sfShared.Add(1)
	}
	return err
}

// pullCelebrities 优先从 Redis 大 V 发帖 ZSET 批量拉取并合并，避免每次读扩散都回查 PG LATERAL；
// 若 Redis 故障或缓存已滑到底部，则自动回退到数据库 fromFollows。
func (s *Store) pullCelebrities(ctx context.Context, db *gorm.DB, user, cursor int64, n int) ([]int64, error) {
	return s.pullWithBudget(ctx, db, user, cursor, n, 1)
}

// 对照实验只改变单次重建预算，生产请求固定为 1。
func (s *Store) pullWithBudget(ctx context.Context, db *gorm.DB, user, cursor int64, n, budget int) ([]int64, error) {
	// 首页读多，适合复用作者缓存。历史页的 0 标记无法区分已读完和被截断。
	// 直接按游标取每位作者的 Top N，避免漏掉缓存窗口外的帖子。
	if cursor != math.MaxInt64 || s.rdb == nil {
		return s.fromFollows(ctx, db, user, cursor, n, s.big)
	}
	// 控制一次 Pipeline 的返回量，作者过多时交给数据库合并。
	const maxCachedAuthors = 64
	var celebs []int64
	if err := db.WithContext(ctx).Raw(`
		select f.followee_id
		from follows f
		join users u on u.id = f.followee_id and u.followers_count >= ?
		where f.follower_id = ? limit ?`, s.big, user, maxCachedAuthors+1).Scan(&celebs).Error; err != nil {
		return nil, err
	}
	if len(celebs) == 0 {
		return nil, nil
	}
	if len(celebs) > maxCachedAuthors {
		return s.fromFollows(ctx, db, user, cursor, n, s.big)
	}

	readBatch := func(targets []int64) (map[int64][]int64, error) {
		rctx, cancel := context.WithTimeout(ctx, s.redisTimeout)
		defer cancel()
		pipe := s.rdb.Pipeline()
		cmds := make([]*redis.StringSliceCmd, len(targets))
		for i, author := range targets {
			cmds[i] = pipe.ZRangeArgs(rctx, redis.ZRangeArgs{
				Key:     authorKey(author),
				Start:   "(" + strconv.FormatInt(cursor, 10),
				Stop:    0,
				ByScore: true,
				Rev:     true,
				Count:   int64(n),
			})
		}
		if _, err := pipe.Exec(rctx); err != nil {
			return nil, err
		}
		out := make(map[int64][]int64, len(targets))
		for i, cmd := range cmds {
			var ids []int64
			if err := cmd.ScanSlice(&ids); err != nil {
				return nil, err
			}
			out[targets[i]] = ids
		}
		return out, nil
	}

	got, err := readBatch(celebs)
	if err != nil {
		s.fallbacks.Add(1)
		return s.fromFollows(ctx, db, user, cursor, n, s.big)
	}

	var missed []int64
	for _, author := range celebs {
		if len(got[author]) == 0 {
			missed = append(missed, author)
		}
	}
	s.celebHits.Add(int64(len(celebs) - len(missed)))
	s.celebMisses.Add(int64(len(missed)))
	// 超出预算时用一次集合查询返回完整结果，后续请求继续预热。
	if len(missed) > 0 {
		for _, author := range missed[:min(len(missed), budget)] {
			if err := s.buildAuthorCache(ctx, author); err != nil {
				s.fallbacks.Add(1)
				return s.fromFollows(ctx, db, user, cursor, n, s.big)
			}
		}
		if len(missed) > budget {
			return s.fromFollows(ctx, db, user, cursor, n, s.big)
		}
		refilled, err := readBatch(missed)
		if err != nil {
			s.fallbacks.Add(1)
			return s.fromFollows(ctx, db, user, cursor, n, s.big)
		}
		for _, author := range missed {
			got[author] = refilled[author]
		}
	}

	var merged []int64
	for _, author := range celebs {
		ids := got[author]
		// 键已消失或仍在重建，不能把占位标记解释为没有历史帖。
		if len(ids) == 0 || ids[len(ids)-1] < 0 {
			return s.fromFollows(ctx, db, user, cursor, n, s.big)
		}
		for _, id := range ids {
			if id > 0 {
				merged = append(merged, id)
			}
		}
	}
	return merge(merged, nil, n), nil
}

// AfterUnfollow 只在作者刚跌破阈值时清除剩余读者的旧收件箱。
// 这些收件箱没有收到读扩散期间的帖子。按阈值限量，避免并发涨粉放大写入。
func (s *Store) AfterUnfollow(ctx context.Context, author int64, remaining int) error {
	if s.rdb == nil || remaining < 0 || remaining != s.big-1 {
		return nil
	}
	var followers []int64
	if err := s.db.WithContext(ctx).Raw("select follower_id from follows where followee_id = ? limit ?", author, s.big).Scan(&followers).Error; err != nil {
		return err
	}
	keys := []string{authorKey(author)}
	for _, id := range followers {
		keys = append(keys, key(id))
	}
	rctx, cancel := context.WithTimeout(ctx, s.redisTimeout)
	defer cancel()
	return s.rdb.Del(rctx, keys...).Err()
}
