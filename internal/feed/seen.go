package feed

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"github.com/fwy-dev/WispFeed/internal/platform/httpx"
	"github.com/fwy-dev/WispFeed/internal/users"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
)

const (
	seenHistory = 1000
	seenWindow  = 7 * 24 * time.Hour
	seenBatch   = 50
)

// 只影响推荐，关注流和公开时间线不使用此记录。
type Seen struct {
	DB    *gorm.DB
	Redis *redis.Client
}

func seenKey(uid int64) string { return "seen:user:" + strconv.FormatInt(uid, 10) }

func (s *Seen) List(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	ctx, cancel := context.WithTimeout(c.Request.Context(), 300*time.Millisecond)
	defer cancel()
	// 长期活跃的账号会持续续期，读取时仍要按成员分数排除过期记录。
	minScore := time.Now().Add(-seenWindow).UnixMilli()
	members, err := s.Redis.ZRevRangeByScore(ctx, seenKey(users.ID(ctx)), &redis.ZRangeBy{
		Min: "(" + strconv.FormatInt(minScore, 10), Max: "+inf", Count: seenHistory,
	}).Result()
	if err != nil {
		httpx.Error(c, http.StatusServiceUnavailable, "history unavailable")
		return
	}
	ids := make([]int64, 0, len(members))
	for _, raw := range members {
		if id, err := strconv.ParseInt(raw, 10, 64); err == nil && id > 0 {
			ids = append(ids, id)
		}
	}
	httpx.JSON(c, http.StatusOK, gin.H{"post_ids": ids})
}

func (s *Seen) Record(c *gin.Context) {
	var body struct {
		IDs []int64 `json:"post_ids"`
	}
	if err := httpx.Decode(c, &body); err != nil || len(body.IDs) == 0 || len(body.IDs) > seenBatch {
		httpx.Error(c, http.StatusBadRequest, "invalid post_ids")
		return
	}
	for _, id := range body.IDs {
		if id <= 0 {
			httpx.Error(c, http.StatusBadRequest, "invalid post_ids")
			return
		}
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 500*time.Millisecond)
	defer cancel()
	// 批量确认已发布的帖子，忽略已删除或不存在的 ID。同批重复 ID 只返回一次。
	var ids []int64
	if err := s.DB.WithContext(ctx).Table("posts").Where("id IN ?", body.IDs).Pluck("id", &ids).Error; err != nil {
		httpx.ServerError(c, err)
		return
	}
	if len(ids) > 0 {
		key := seenKey(users.ID(ctx))
		now := time.Now()
		entries := make([]redis.Z, 0, len(ids))
		for _, id := range ids {
			entries = append(entries, redis.Z{Score: float64(now.UnixMilli()), Member: id})
		}
		_, err := s.Redis.TxPipelined(ctx, func(p redis.Pipeliner) error {
			p.ZAddArgs(ctx, key, redis.ZAddArgs{GT: true, Members: entries})
			p.ZRemRangeByScore(ctx, key, "-inf", strconv.FormatInt(now.Add(-seenWindow).UnixMilli(), 10))
			p.ZRemRangeByRank(ctx, key, 0, -seenHistory-1)
			p.Expire(ctx, key, seenWindow)
			return nil
		})
		if err != nil {
			httpx.Error(c, http.StatusServiceUnavailable, "history unavailable")
			return
		}
	}
	c.Status(http.StatusNoContent)
}
