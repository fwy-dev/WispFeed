package metrics

import (
	"context"
	"database/sql"
	"errors"
	"net"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/redis/go-redis/v9"
)

// 指标可读取的数值类型
type number interface {
	~int | ~int32 | ~int64 | ~uint32 | ~float64
}

// 注册按需读取的可升降指标
func Gauge[N number](reg prometheus.Registerer, name, help string, read func() N, labels ...string) {
	opts := prometheus.GaugeOpts{Name: name, Help: help, ConstLabels: pairs(labels)}
	reg.MustRegister(prometheus.NewGaugeFunc(opts, func() float64 { return float64(read()) }))
}

// 注册按需读取的单调递增计数器
func Counter[N number](reg prometheus.Registerer, name, help string, read func() N, labels ...string) {
	opts := prometheus.CounterOpts{Name: name, Help: help, ConstLabels: pairs(labels)}
	reg.MustRegister(prometheus.NewCounterFunc(opts, func() float64 { return float64(read()) }))
}

func pairs(labels []string) prometheus.Labels {
	set := prometheus.Labels{}
	for i := 0; i+1 < len(labels); i += 2 {
		set[labels[i]] = labels[i+1]
	}
	return set
}

// 导出主库数据库连接池统计（默认 role="primary"）
func Pool(reg prometheus.Registerer, db *sql.DB) {
	PoolWithRole(reg, db, "primary")
}

// PoolWithRole 按主从角色（primary / replica）导出数据库连接池使用量与等待统计。
func PoolWithRole(reg prometheus.Registerer, db *sql.DB, role string) {
	if reg == nil || db == nil {
		return
	}
	if role == "" {
		role = "primary"
	}
	Gauge(reg, "feed_db_pool_in_use_connections", "Connections that a query holds right now.",
		func() int { return db.Stats().InUse }, "role", role)
	Gauge(reg, "feed_db_pool_idle_connections", "Connections that are open, with nothing to do.",
		func() int { return db.Stats().Idle }, "role", role)
	Gauge(reg, "feed_db_pool_max_connections", "The most connections this pool opens.",
		func() int { return db.Stats().MaxOpenConnections }, "role", role)
	Counter(reg, "feed_db_pool_waits_total", "Queries that found no free connection, and waited.",
		func() int64 { return db.Stats().WaitCount }, "role", role)
	Counter(reg, "feed_db_pool_wait_seconds_total", "How long those queries waited, added up.",
		func() float64 { return db.Stats().WaitDuration.Seconds() }, "role", role)
}

// 记录 Redis 命令耗时和错误数
func Redis(reg prometheus.Registerer, rdb *redis.Client) {
	h := redisHook{
		duration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "feed_redis_call_seconds",
			Help:    "How long a call to Redis took, by command. A pipeline is one call.",
			Buckets: []float64{.0001, .00025, .0005, .001, .0025, .005, .01, .025, .05, .1, .25, 1, 5},
		}, []string{"command"}),
		errors: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "feed_redis_errors_total",
			Help: "Commands to Redis that failed, by command.",
		}, []string{"command"}),
	}
	reg.MustRegister(h.duration, h.errors)
	rdb.AddHook(h)
	Gauge(reg, "feed_redis_pool_connections", "Connections to Redis that are open.",
		func() uint32 { return rdb.PoolStats().TotalConns })
	Gauge(reg, "feed_redis_pool_idle_connections", "Connections to Redis with nothing to do.",
		func() uint32 { return rdb.PoolStats().IdleConns })
	Counter(reg, "feed_redis_pool_timeouts_total", "Commands that gave up waiting for a connection.",
		func() uint32 { return rdb.PoolStats().Timeouts })
}

// 在每次 Redis 命令前后执行采集逻辑
type redisHook struct {
	duration *prometheus.HistogramVec
	errors   *prometheus.CounterVec
}

func (h redisHook) observe(command string, start time.Time, err error) {
	h.duration.WithLabelValues(command).Observe(time.Since(start).Seconds())
	// 忽略键不存在等符合预期的 Redis 响应
	if err != nil && !errors.Is(err, redis.Nil) && !redis.HasErrorPrefix(err, "NOSCRIPT") {
		h.errors.WithLabelValues(command).Inc()
	}
}

func (h redisHook) DialHook(next redis.DialHook) redis.DialHook {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		return next(ctx, network, addr)
	}
}

func (h redisHook) ProcessHook(next redis.ProcessHook) redis.ProcessHook {
	return func(ctx context.Context, cmd redis.Cmder) error {
		start := time.Now()
		err := next(ctx, cmd)
		h.observe(cmd.Name(), start, err)
		return err
	}
}

func (h redisHook) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return func(ctx context.Context, cmds []redis.Cmder) error {
		start := time.Now()
		err := next(ctx, cmds)
		h.observe("pipeline", start, err)
		return err
	}
}

// 返回任务结束回调，记录排队和运行时间
func Jobs(reg prometheus.Registerer) func(kind string, waited, ran time.Duration, err error) {
	ended := prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "feed_jobs_total",
		Help: "Jobs that ended, by kind and result.",
	}, []string{"kind", "result"})
	wait := prometheus.NewHistogram(prometheus.HistogramOpts{
		Name:    "feed_job_wait_seconds",
		Help:    "How long a job sat in the queue before a worker started it.",
		Buckets: []float64{.01, .05, .25, 1, 5, 15, 60, 300},
	})
	run := prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "feed_job_run_seconds",
		Help:    "How long a job's handler took, by kind.",
		Buckets: []float64{.001, .0025, .005, .01, .025, .05, .1, .25, 1, 5},
	}, []string{"kind"})
	reg.MustRegister(ended, wait, run)
	return func(kind string, waited, ran time.Duration, err error) {
		result := "done"
		if err != nil {
			result = "failed"
		}
		ended.WithLabelValues(kind, result).Inc()
		wait.Observe(waited.Seconds())
		run.WithLabelValues(kind).Observe(ran.Seconds())
	}
}
