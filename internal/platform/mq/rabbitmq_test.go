package mq_test

import (
	"context"
	"crypto/rand"
	"errors"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fwy-dev/WispFeed/internal/platform/mq"
	amqp "github.com/rabbitmq/amqp091-go"
)

func TestRabbitMQPublishConsumeRetryAndDLQ(t *testing.T) {
	url := os.Getenv("TEST_RABBITMQ_URL")
	if url == "" {
		t.Skip("set TEST_RABBITMQ_URL to an isolated test broker")
	}
	broker, err := mq.Connect(url)
	if err != nil {
		t.Fatal(err)
	}
	defer broker.Close()

	// 只确认本次测试的死信，其他消息随测试通道关闭退回原队列。
	rawConn, err := amqp.Dial(url)
	if err != nil {
		t.Fatal(err)
	}
	defer rawConn.Close()
	rawCh, err := rawConn.Channel()
	if err != nil {
		t.Fatal(err)
	}
	defer rawCh.Close()
	poisonID := "evt-poison-" + rand.Text()

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	// 1) 验证正常发布与消费确认
	okQueue := "test.mq.ok.q"
	okDone := make(chan string, 1)
	go broker.Consume(ctx, mq.ConsumerConfig{
		Queue:      okQueue,
		RoutingKey: "test.ok",
		Prefetch:   4,
		MaxRetries: 2,
		RetryDelay: 20 * time.Millisecond,
	}, func(_ context.Context, eventID string, body []byte) error {
		okDone <- eventID + ":" + string(body)
		return nil
	})

	// 2) 验证持续失败消息重试 2 次后进入 DLX -> feed.dlq 死信队列
	dlqQueue := "test.mq.poison.q"
	var poisonAttempts atomic.Int32
	go broker.Consume(ctx, mq.ConsumerConfig{
		Queue:      dlqQueue,
		RoutingKey: "test.poison",
		Prefetch:   4,
		MaxRetries: 2,
		RetryDelay: 20 * time.Millisecond,
	}, func(_ context.Context, _ string, _ []byte) error {
		poisonAttempts.Add(1)
		return errors.New("poison payload")
	})

	// 等待消费者队列绑定完成
	for _, q := range []string{okQueue, dlqQueue} {
		end := time.Now().Add(5 * time.Second)
		for {
			check, err := rawConn.Channel()
			if err != nil {
				t.Fatal(err)
			}
			state, err := check.QueueInspect(q)
			_ = check.Close()
			if err == nil && state.Consumers > 0 {
				break
			}
			if time.Now().After(end) {
				t.Fatalf("queue %s not ready", q)
			}
			time.Sleep(30 * time.Millisecond)
		}
	}

	if err := broker.Publish(ctx, "test.ok", "evt-ok-1", []byte(`{"v":1}`)); err != nil {
		t.Fatalf("publish ok failed: %v", err)
	}
	select {
	case got := <-okDone:
		if got != `evt-ok-1:{"v":1}` {
			t.Fatalf("unexpected consumed payload: %q", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for ok event")
	}

	if err := broker.Publish(ctx, "test.poison", poisonID, []byte(`{"bad":true}`)); err != nil {
		t.Fatalf("publish poison failed: %v", err)
	}

	// 轮询死信队列 feed.dlq，确认毒丸消息经重试 2 次（共执行 3 次）后进入 DLQ
	deadline := time.Now().Add(5 * time.Second)
	for {
		msg, ok, err := rawCh.Get(mq.DeadQueue, false)
		if err != nil {
			t.Fatal(err)
		}
		if ok && msg.MessageId == poisonID {
			if err := msg.Ack(false); err != nil {
				t.Fatal(err)
			}
			if poisonAttempts.Load() != 3 {
				t.Fatalf("expected 3 total attempts (1 initial + 2 retries), got %d", poisonAttempts.Load())
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("poison message did not reach %s in time (attempts=%d)", mq.DeadQueue, poisonAttempts.Load())
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestPublishRejectsUnroutableMessage(t *testing.T) {
	url := os.Getenv("TEST_RABBITMQ_URL")
	if url == "" {
		t.Skip("set TEST_RABBITMQ_URL to an isolated test broker")
	}
	broker, err := mq.Connect(url)
	if err != nil {
		t.Fatal(err)
	}
	defer broker.Close()
	if err := broker.Publish(t.Context(), "test.unbound", "missing-route", []byte("{}")); err == nil {
		t.Fatal("exchange ACK without a queue was treated as success")
	}
}
