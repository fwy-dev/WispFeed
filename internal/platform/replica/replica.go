// replica 包根据写入新鲜度和副本延迟分配读请求
package replica

import (
	"context"
	"log/slog"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
)

// 用户写入后强制读主库的时长
const Fresh = 10 * time.Second

// 为查询选择主库或只读副本
type Reads struct {
	primary *gorm.DB
	replica *gorm.DB // 未配置副本时全部读取主库
	rdb     *redis.Client
	usable  atomic.Bool // 副本可访问且延迟可接受
}

func New(primary, replica *gorm.DB, rdb *redis.Client) *Reads {
	return &Reads{primary: primary, replica: replica, rdb: rdb}
}

// 在 Redis 中跨实例共享用户最近写入标记
func key(user int64) string {
	return "wrote:" + strconv.FormatInt(user, 10)
}

// 写前设置标记，确保响应后的读取能看到新数据
func (r *Reads) Wrote(ctx context.Context, user int64) {
	// Redis 故障时读取也会回退到主库
	r.rdb.Set(ctx, key(user), 1, Fresh)
}

// 为当前用户选择连接池，零表示匿名
func (r *Reads) For(ctx context.Context, user int64) *gorm.DB {
	if r.replica == nil || !r.usable.Load() {
		return r.primary
	}
	if user != 0 {
		// 无法判断最近是否有写入时优先读主库
		if n, err := r.rdb.Exists(ctx, key(user)).Result(); err != nil || n > 0 {
			return r.primary
		}
	}
	return r.replica
}

// 允许的最大复制延迟须小于写后读主库的时间窗口
const Behind = 3 * time.Second

// 每秒探测一次副本，直到取消
func (r *Reads) Watch(ctx context.Context) {
	for r.replica != nil {
		r.check(ctx)
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
		}
	}
}

// 检查目标确为副本且已经追上或延迟足够小
func (r *Reads) check(ctx context.Context) {
	var ok bool
	err := r.replica.WithContext(ctx).Raw(`
		select pg_is_in_recovery() and coalesce(
			pg_last_wal_receive_lsn() = pg_last_wal_replay_lsn()
			or now() - pg_last_xact_replay_timestamp() < ? * interval '1 second', false)`,
		Behind.Seconds()).Row().Scan(&ok)
	ok = err == nil && ok
	if r.usable.Swap(ok) == ok {
		return
	}
	if ok {
		slog.Info("reads go to the replica")
	} else {
		slog.Warn("reads go to the primary", "error", err)
	}
}
