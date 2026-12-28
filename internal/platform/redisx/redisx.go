// redisx 包初始化 Redis 客户端
package redisx

import (
	"context"

	"github.com/redis/go-redis/v9"
	"github.com/redis/go-redis/v9/logging"
)

// 解析连接地址并检查 Redis 是否响应
func Connect(ctx context.Context, url string) (*redis.Client, error) {
	opt, err := redis.ParseURL(url)
	if err != nil {
		return nil, err
	}
	// 启用上下文截止时间
	opt.ContextTimeoutEnabled = true
	logging.Disable()
	rdb := redis.NewClient(opt)
	if err := rdb.Ping(ctx).Err(); err != nil {
		rdb.Close()
		return nil, err
	}
	return rdb, nil
}
