package jobs_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	"github.com/fwy-dev/WispFeed/internal/jobs"
	"github.com/fwy-dev/WispFeed/internal/platform/testdb"
)

type stubBus struct {
	fail      bool
	published []string
}

func (s *stubBus) Publish(_ context.Context, routingKey, eventID string, _ []byte) error {
	if s.fail {
		return errors.New("rabbitmq unreachable")
	}
	s.published = append(s.published, routingKey+"|"+eventID)
	return nil
}

func TestOutboxRelayAndMQFailureFallback(t *testing.T) {
	db := testdb.New(t)
	ctx := t.Context()

	var localRuns atomic.Int64
	w := jobs.NewWorker(db)
	w.Handle("fanout", func(_ context.Context, _ []byte) error {
		localRuns.Add(1)
		return nil
	})
	w.Handle("media.remove", func(_ context.Context, _ []byte) error {
		localRuns.Add(10)
		return nil
	})

	bus := &stubBus{}
	relay := jobs.NewRelay(w, bus, map[string]string{
		"fanout": "feed.fanout",
	})

	// 1) MQ 正常时：路由到 MQ 的 Outbox 任务确认投递后删除，不执行本地处理器
	if err := jobs.Enqueue(ctx, db, "fanout", map[string]int{"post": 1}); err != nil {
		t.Fatal(err)
	}
	ok, err := relay.RelayOne(ctx)
	if err != nil || !ok {
		t.Fatalf("RelayOne(normal) = (%v, %v)", ok, err)
	}
	if len(bus.published) != 1 || relay.Relayed() != 1 || relay.Fallbacks() != 0 || localRuns.Load() != 0 {
		t.Fatalf("unexpected normal relay state: pub=%v relayed=%d fb=%d local=%d",
			bus.published, relay.Relayed(), relay.Fallbacks(), localRuns.Load())
	}

	// 2) MQ 故障时：发布失败自动降级回本地 Worker 处理器执行，任务正常消化且记录降级指标
	bus.fail = true
	if err := jobs.Enqueue(ctx, db, "fanout", map[string]int{"post": 2}); err != nil {
		t.Fatal(err)
	}
	ok, err = relay.RelayOne(ctx)
	if err != nil || !ok {
		t.Fatalf("RelayOne(fallback) = (%v, %v)", ok, err)
	}
	if relay.Fallbacks() != 1 || localRuns.Load() != 1 {
		t.Fatalf("expected fallback=1 localRuns=1, got fb=%d local=%d", relay.Fallbacks(), localRuns.Load())
	}

	// 3) 非 MQ 路由任务（如 media.remove）直接走本地执行
	if err := jobs.Enqueue(ctx, db, "media.remove", map[string]any{"keys": []string{"k1"}}); err != nil {
		t.Fatal(err)
	}
	ok, err = relay.RelayOne(ctx)
	if err != nil || !ok || localRuns.Load() != 11 {
		t.Fatalf("local-only job failed: ok=%v err=%v local=%d", ok, err, localRuns.Load())
	}

	// 所有任务均已从 jobs 表清空
	var remaining int64
	if err := db.Table("jobs").Count(&remaining).Error; err != nil || remaining != 0 {
		t.Fatalf("expected 0 remaining outbox jobs, got %d (%v)", remaining, err)
	}
}

func TestIdempotentConsumerDeduplicationAndRetryRecovery(t *testing.T) {
	db := testdb.New(t)
	ctx := t.Context()

	var runs atomic.Int64
	failNext := true
	handler := jobs.IdempotentConsumer(db, "notify.like.q", func(_ context.Context, _ []byte) error {
		runs.Add(1)
		if failNext {
			failNext = false
			return errors.New("transient error")
		}
		return nil
	})

	// 1) 首次处理失败：必须释放去重占位，使后续重试能够执行
	if err := handler(ctx, "evt-100", []byte(`{}`)); err == nil {
		t.Fatal("expected first attempt to fail")
	}
	if runs.Load() != 1 {
		t.Fatalf("expected 1 run, got %d", runs.Load())
	}

	// 2) 重试成功
	if err := handler(ctx, "evt-100", []byte(`{}`)); err != nil {
		t.Fatalf("expected retry to succeed: %v", err)
	}
	if runs.Load() != 2 {
		t.Fatalf("expected 2 runs after retry, got %d", runs.Load())
	}

	// 3) 重复投递同一 eventID：幂等吞掉，不再执行业务逻辑
	if err := handler(ctx, "evt-100", []byte(`{}`)); err != nil {
		t.Fatalf("duplicate delivery should return nil: %v", err)
	}
	if runs.Load() != 2 {
		t.Fatalf("duplicate event executed handler again: runs=%d", runs.Load())
	}
}

func TestInFlightEventIsNotRecordedAsComplete(t *testing.T) {
	db := testdb.New(t)
	ctx := t.Context()
	var rows int64
	handler := jobs.IdempotentConsumer(db, "test.q", func(ctx context.Context, _ []byte) error {
		if err := db.WithContext(ctx).Table("mq_processed_events").Count(&rows).Error; err != nil {
			return err
		}
		if rows != 0 {
			t.Errorf("event visible to other workers before handler succeeded")
		}
		return nil
	})
	if err := handler(ctx, "e1", nil); err != nil {
		t.Fatal(err)
	}
	if err := db.Table("mq_processed_events").Count(&rows).Error; err != nil || rows != 1 {
		t.Fatalf("after success: rows=%d err=%v", rows, err)
	}
}
