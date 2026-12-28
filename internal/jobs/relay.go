package jobs

import (
	"context"
	"fmt"
	"log/slog"
	"sync/atomic"
	"time"

	"github.com/fwy-dev/WispFeed/internal/platform/mq"
	"github.com/prometheus/client_golang/prometheus"
	"gorm.io/gorm"
)

// Relay 将 PostgreSQL 本地事务 Outbox（jobs 表）中的指定事件投递到 RabbitMQ；
// 若 MQ 不可用或发布确认失败，则自动降级回本地 Worker 处理器执行。确认超时可能重复投递，业务处理器仍需幂等。
type Relay struct {
	worker    *Worker
	bus       mq.Publisher
	routed    map[string]string // job kind -> RabbitMQ routing key
	relayed   atomic.Int64
	fallbacks atomic.Int64
}

func NewRelay(worker *Worker, bus mq.Publisher, routed map[string]string) *Relay {
	cp := make(map[string]string, len(routed))
	for k, v := range routed {
		cp[k] = v
	}
	return &Relay{
		worker: worker,
		bus:    bus,
		routed: cp,
	}
}

func (r *Relay) Relayed() int64   { return r.relayed.Load() }
func (r *Relay) Fallbacks() int64 { return r.fallbacks.Load() }

func (r *Relay) RegisterMetrics(reg prometheus.Registerer) {
	if reg == nil {
		return
	}
	_ = reg.Register(prometheus.NewCounterFunc(prometheus.CounterOpts{
		Name: "feed_outbox_relayed_total",
		Help: "Outbox jobs confirmed published to MQ by Relay.",
	}, func() float64 { return float64(r.relayed.Load()) }))
	_ = reg.Register(prometheus.NewCounterFunc(prometheus.CounterOpts{
		Name: "feed_outbox_mq_fallbacks_total",
		Help: "Outbox jobs that fell back to local execution because MQ publish failed.",
	}, func() float64 { return float64(r.fallbacks.Load()) }))
}

// RelayOne 领取一条到期 Outbox 任务：属于 MQ 路由类型的优先发 MQ，MQ 异常时自动降级本地执行。
func (r *Relay) RelayOne(ctx context.Context) (bool, error) {
	return r.worker.runOne(ctx, r.publish)
}

// 只负责投递决策，领取、回收、重试与完成结算均复用 Worker。
func (r *Relay) publish(ctx context.Context, j job) bool {
	key, ok := r.routed[j.kind]
	if !ok || r.bus == nil {
		return false
	}
	eventID := fmt.Sprintf("outbox:%s:%d", j.kind, j.id)
	if err := r.bus.Publish(ctx, key, eventID, j.payload); err != nil {
		r.fallbacks.Add(1)
		slog.Warn("mq publish failed, falling back to local handler", "job_id", j.id, "kind", j.kind, "routing_key", key, "error", err)
		return false
	}
	r.relayed.Add(1)
	return true
}

func (r *Relay) Run(ctx context.Context, n int, poll, timeout, grace time.Duration) {
	r.worker.run(ctx, n, poll, timeout, grace, r.RelayOne)
}

// IdempotentConsumer 用唯一键串行化同一事件的并发投递。只有处理成功才提交标记。
// 处理器使用自己的事务，若业务提交后、标记提交前进程崩溃，重投仍依赖业务幂等。
func IdempotentConsumer(db *gorm.DB, consumer string, fn Handler) mq.ConsumerHandler {
	return func(ctx context.Context, eventID string, payload []byte) error {
		if eventID == "" {
			return fn(ctx, payload)
		}
		return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			res := tx.Exec(`
    insert into mq_processed_events (consumer,event_id)
    values (?,?) on conflict do nothing`, consumer, eventID)
			if res.Error != nil || res.RowsAffected == 0 {
				return res.Error
			}
			return fn(ctx, payload)
		})
	}
}
