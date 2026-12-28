package metrics

import (
	"context"
	"log/slog"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"gorm.io/gorm"
)

// 采集器在抓取时查询 PostgreSQL 的任务积压量与慢 SQL 概要
type Queue struct {
	db            *gorm.DB
	jobs          *prometheus.Desc
	oldest        *prometheus.Desc
	deltas        *prometheus.Desc
	slowCount     *prometheus.Desc
	slowMaxMeanMS *prometheus.Desc
}

func NewQueue(db *gorm.DB) *Queue {
	return &Queue{
		db:            db,
		jobs:          prometheus.NewDesc("feed_queue_jobs", "Jobs in the queue.", []string{"status"}, nil),
		oldest:        prometheus.NewDesc("feed_queue_oldest_seconds", "The oldest job's wait.", nil, nil),
		deltas:        prometheus.NewDesc("feed_like_deltas", "Likes not yet in a post's count.", nil, nil),
		slowCount:     prometheus.NewDesc("feed_pg_slow_statements", "Normalized SQL statements in pg_stat_statements with mean_exec_time >= 20ms.", nil, nil),
		slowMaxMeanMS: prometheus.NewDesc("feed_pg_slow_query_max_mean_ms", "Highest mean_exec_time (ms) among SQL statements with >= 5 calls.", nil, nil),
	}
}

func (q *Queue) Describe(ch chan<- *prometheus.Desc) {
	ch <- q.jobs
	ch <- q.oldest
	ch <- q.deltas
	ch <- q.slowCount
	ch <- q.slowMaxMeanMS
}

func (q *Queue) Collect(ch chan<- prometheus.Metric) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	var waiting, running, dead, oldest, deltas float64
	err := q.db.WithContext(ctx).Raw(`
		select count(*) filter (where status = 'waiting'),
			count(*) filter (where status = 'running'),
			count(*) filter (where status = 'dead'),
			coalesce(extract(epoch from now() - min(created_at) filter (where status <> 'dead')), 0),
			(select count(*) from like_deltas)
		from jobs`).Row().Scan(&waiting, &running, &dead, &oldest, &deltas)
	if err != nil {
		slog.Error("the queue was not measured", "error", err)
		return
	}
	gauge := func(d *prometheus.Desc, v float64, labels ...string) {
		ch <- prometheus.MustNewConstMetric(d, prometheus.GaugeValue, v, labels...)
	}
	gauge(q.jobs, waiting, "waiting")
	gauge(q.jobs, running, "running")
	gauge(q.jobs, dead, "dead")
	gauge(q.oldest, oldest)
	gauge(q.deltas, deltas)

	// pg_stat_statements 已启用时采集慢 SQL 摘要；测试库未安装扩展时静默返回 0。
	var slowCount, slowMax float64
	if err := q.db.WithContext(ctx).Raw(`
		select count(*) filter (where mean_exec_time >= 20),
			coalesce(max(mean_exec_time), 0)
		from pg_stat_statements
		where calls >= 5 and dbid = (select oid from pg_database where datname = current_database())`).Row().Scan(&slowCount, &slowMax); err == nil {
		gauge(q.slowCount, slowCount)
		gauge(q.slowMaxMeanMS, slowMax)
	}
}
