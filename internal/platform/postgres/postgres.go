// postgres 包负责 GORM 连接和版本化迁移
package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"runtime"
	"strconv"
	"time"

	"github.com/fwy-dev/WispFeed/db"
	"github.com/golang-migrate/migrate/v4"
	_ "github.com/golang-migrate/migrate/v4/database/pgx/v5"
	"github.com/golang-migrate/migrate/v4/source/iofs"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// 连接池容量仅在客户端生效，驱动和迁移都不能传给服务端
func parseURL(dsn string) (*url.URL, int, error) {
	u, err := url.Parse(dsn)
	if err != nil {
		return nil, 0, err
	}
	q := u.Query()
	capacity := max(4, runtime.GOMAXPROCS(0))
	if q.Has("pool_max_conns") {
		v := q.Get("pool_max_conns")
		capacity, err = strconv.Atoi(v)
		if err != nil || capacity < 1 {
			return nil, 0, fmt.Errorf("invalid pool_max_conns %q", v)
		}
		q.Del("pool_max_conns")
	}
	u.RawQuery = q.Encode()
	return u, capacity, nil
}

// 调用者负责关闭连接池，后台进程需为并发任务和维护操作预留连接
func Connect(ctx context.Context, dsn string, minCapacity int) (*gorm.DB, *sql.DB, error) {
	u, capacity, err := parseURL(dsn)
	if err != nil {
		return nil, nil, err
	}
	q := u.Query()
	// 对之后建立的每条连接应用相同的计划策略
	q.Set("plan_cache_mode", "force_generic_plan")
	u.RawQuery = q.Encode()
	orm, err := gorm.Open(postgres.Open(u.String()), &gorm.Config{
		DisableAutomaticPing: true, // 由下方调用方上下文控制超时
		TranslateError:       true,
		Logger:               logger.Discard, // 在处理层记录错误，避免输出 SQL 参数
	})
	if err != nil {
		return nil, nil, err
	}
	pool, err := orm.DB()
	if err != nil {
		return nil, nil, err
	}
	capacity = max(capacity, minCapacity)
	pool.SetMaxOpenConns(capacity)
	pool.SetMaxIdleConns(capacity)
	pool.SetConnMaxIdleTime(30 * time.Minute)
	pool.SetConnMaxLifetime(time.Hour)
	if err := pool.PingContext(ctx); err != nil {
		pool.Close()
		return nil, nil, err
	}
	return orm, pool, nil
}

// 按版本应用尚未执行的迁移
func Migrate(dsn string) error {
	u, _, err := parseURL(dsn)
	if err != nil {
		return err
	}
	u.Scheme = "pgx5"
	src, err := iofs.New(db.Migrations, "migrations")
	if err != nil {
		return err
	}
	m, err := migrate.NewWithSourceInstance("iofs", src, u.String())
	if err != nil {
		return err
	}
	defer m.Close()
	if err := m.Up(); err != nil && !errors.Is(err, migrate.ErrNoChange) {
		return err
	}
	return nil
}
