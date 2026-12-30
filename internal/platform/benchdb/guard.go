// Package benchdb 限制造数与签发测试令牌的目标，禁止使用宿主机连接和额外的 DSN 覆盖参数。
package benchdb

import (
	"errors"
	"regexp"

	"gorm.io/gorm"
)

var (
	benchURL      = regexp.MustCompile(`^postgres://bench_owner:[0-9a-f]{64}@bench-postgres:5432/feed_bench\?sslmode=disable&connect_timeout=5$`)
	markerFormat  = regexp.MustCompile(`^[0-9a-f]{64}$`)
	benchRedisURL = "redis://redis:6379/0"
	benchMinIOURL = "http://minio:9000"
	benchBucket   = "feed-bench-media"
)

func Validate(dsn, marker string) error {
	if !benchURL.MatchString(dsn) || !markerFormat.MatchString(marker) {
		return errors.New("拒绝访问，必须使用 feed_bench 专用连接和环境标记")
	}
	return nil
}

// ValidateRedis 限制造数工具只能连接 feed_bench 隔离网络内的专用 Redis 实例。
func ValidateRedis(url string) error {
	if url == "" {
		return nil
	}
	if url != benchRedisURL {
		return errors.New("拒绝访问非隔离 Redis，必须使用 feed_bench 专用地址 redis://redis:6379/0")
	}
	return nil
}

// ValidateMinIO 限制造数工具只能向 feed_bench 隔离对象存储桶写入或清理媒体。
func ValidateMinIO(endpoint, bucket string) error {
	if endpoint == "" {
		return nil
	}
	if endpoint != benchMinIOURL || bucket != benchBucket {
		return errors.New("拒绝访问非隔离对象存储，必须使用 feed_bench 专用 MinIO 与 feed-bench-media 桶")
	}
	return nil
}

// Verify 要求实际连接来自隔离网络，命中指定主库和首次初始化时写入的随机标记。
// 重置数据时必须在写事务内调用。缺表、权限异常和不匹配均直接退出。
func Verify(db *gorm.DB, marker string) error {
	var ok bool
	err := db.Raw(`select current_database()='feed_bench' and current_user='bench_owner'
		and inet_server_addr()='172.29.43.10'::inet and inet_server_port()=5432
		and inet_client_addr() << '172.29.43.0/24'::cidr and not pg_is_in_recovery()
		and exists (select 1 from bench_guard.identity where name=current_database() and marker=?)`, marker).Row().Scan(&ok)
	if err != nil || !ok {
		return errors.New("压测主库身份或环境标记校验失败，已终止")
	}
	return nil
}

// UsersFile 读取当前用户表的物理文件编号。PostgreSQL 在 TRUNCATE 时换新文件，
// 两个独立入口即使造出相同数量的用户，也能识别上一次重置留下的摘要。
func UsersFile(db *gorm.DB) (int64, error) {
	var id int64
	err := db.Raw("select pg_relation_filenode('public.users')::bigint").Row().Scan(&id)
	return id, err
}
