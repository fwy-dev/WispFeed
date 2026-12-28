// testdb 包提供真实的 PostgreSQL 和 Redis 测试连接
package testdb

import (
	"cmp"
	"context"
	"errors"
	"net/url"
	"os"
	"testing"

	"github.com/fwy-dev/WispFeed/internal/platform/postgres"
	"github.com/fwy-dev/WispFeed/internal/platform/redisx"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
)

// 按测试端口构造连接地址，测试数据只写入专用库
func postgresURL(name string) string {
	port := cmp.Or(os.Getenv("TEST_POSTGRES_PORT"), "5432")
	user := cmp.Or(os.Getenv("FEED_DB_USER"), "feed")
	password := cmp.Or(os.Getenv("FEED_DB_PASSWORD"), "feed")
	return "postgres://" + url.UserPassword(user, password).String() + "@127.0.0.1:" + port + "/" + url.PathEscape(name) + "?sslmode=disable&connect_timeout=5&pool_max_conns=8"
}

// 迁移并清空 feed_test 后返回 GORM 连接
func New(t *testing.T) *gorm.DB {
	t.Helper()
	ctx := context.Background()

	admin, adminPool, err := postgres.Connect(ctx, postgresURL("postgres"), 0)
	if err != nil {
		t.Fatalf("connect to postgres (did you run make up?): %v", err)
	}
	defer adminPool.Close()
	err = admin.WithContext(ctx).Exec(`create database feed_test`).Error
	var pgErr interface{ SQLState() string }
	if err != nil && !(errors.As(err, &pgErr) && pgErr.SQLState() == "42P04") { // 数据库已存在
		t.Fatalf("create feed_test: %v", err)
	}

	testURL := postgresURL("feed_test")
	if err := postgres.Migrate(testURL); err != nil {
		t.Fatalf("migrate feed_test: %v", err)
	}
	db := Open(t)
	if err := db.WithContext(ctx).Exec(`
		truncate users, direct_messages, user_sessions, posts, post_media, media_staging, media_uploads, media_upload_parts, comments, follows, jobs, likes, like_deltas, like_op_state, notifications, notification_like_actors, mq_processed_events
		restart identity`).Error; err != nil {
		t.Fatalf("empty the tables: %v", err)
	}
	return db
}

// Open 为另一个 API 实例创建独立连接池，保留 New 已初始化的数据。
func Open(t *testing.T) *gorm.DB {
	t.Helper()
	db, pool, err := postgres.Connect(t.Context(), postgresURL("feed_test"), 0)
	if err != nil {
		t.Fatalf("connect to feed_test: %v", err)
	}
	t.Cleanup(func() { pool.Close() })
	return db
}

// 连接并清空 Redis 的 1 号测试库
func Redis(t *testing.T) *redis.Client {
	t.Helper()
	ctx := context.Background()
	rdb, err := redisx.Connect(ctx, "redis://127.0.0.1:"+cmp.Or(os.Getenv("TEST_REDIS_PORT"), "6379")+"/1")
	if err != nil {
		t.Fatalf("connect to redis (did you run make up?): %v", err)
	}
	t.Cleanup(func() { rdb.Close() })
	if err := rdb.FlushDB(ctx).Err(); err != nil {
		t.Fatalf("empty redis database 1: %v", err)
	}
	return rdb
}
