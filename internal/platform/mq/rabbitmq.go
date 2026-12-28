// mq 包封装 RabbitMQ Topic 事件总线、Publisher Confirm、重试与 DLX 死信队列。
package mq

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	amqp "github.com/rabbitmq/amqp091-go"
)

const (
	EventsExchange = "feed.events"
	DeadExchange   = "feed.dlx"
	DeadQueue      = "feed.dlq"
	DeadRoutingKey = "dead"
	RetryHeader    = "x-retry-count"
	DefaultRetries = 3
	PublishTimeout = 250 * time.Millisecond
)

// Publisher 抽象事件发布接口，便于 Outbox Relay 在测试和故障降级时注入。
type Publisher interface {
	Publish(ctx context.Context, routingKey, eventID string, payload []byte) error
}

// ConsumerHandler 处理单条 MQ 消息；返回 error 将触发有限次重试，耗尽后路由进死信队列。
type ConsumerHandler func(ctx context.Context, eventID string, payload []byte) error

type ConsumerConfig struct {
	Queue      string
	RoutingKey string
	Prefetch   int
	MaxRetries int
	RetryDelay time.Duration
}

type Broker struct {
	url     string
	mu      sync.Mutex
	conn    *amqp.Connection
	pubCh   *amqp.Channel
	returns chan amqp.Return

	published atomic.Int64
	pubErrors atomic.Int64
	acked     atomic.Int64
	retried   atomic.Int64
	dead      atomic.Int64
	consumed  *prometheus.CounterVec
}

func Connect(url string) (*Broker, error) {
	b := &Broker{
		url: url,
		consumed: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "feed_mq_consumed_total",
			Help: "MQ deliveries processed by queue and outcome.",
		}, []string{"queue", "result"}),
	}
	if err := b.dial(); err != nil {
		return nil, err
	}
	return b, nil
}

func (b *Broker) dial() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.conn != nil && !b.conn.IsClosed() && b.pubCh != nil && !b.pubCh.IsClosed() {
		return nil
	}
	conn := b.conn
	if conn == nil || conn.IsClosed() {
		var err error
		conn, err = amqp.DialConfig(b.url, amqp.Config{
			Heartbeat: 10 * time.Second,
			Dial:      amqp.DefaultDial(2 * time.Second),
		})
		if err != nil {
			return err
		}
	}
	ch, err := conn.Channel()
	if err != nil {
		_ = conn.Close()
		return err
	}
	if err := declareTopology(ch); err != nil {
		_ = ch.Close()
		_ = conn.Close()
		return err
	}
	if err := ch.Confirm(false); err != nil {
		_ = ch.Close()
		_ = conn.Close()
		return err
	}
	b.conn = conn
	b.pubCh = ch
	b.returns = ch.NotifyReturn(make(chan amqp.Return, 1))
	return nil
}

func declareTopology(ch *amqp.Channel) error {
	if err := ch.ExchangeDeclare(EventsExchange, "topic", true, false, false, false, nil); err != nil {
		return fmt.Errorf("declare events exchange: %w", err)
	}
	if err := ch.ExchangeDeclare(DeadExchange, "topic", true, false, false, false, nil); err != nil {
		return fmt.Errorf("declare dlx exchange: %w", err)
	}
	if _, err := ch.QueueDeclare(DeadQueue, true, false, false, false, nil); err != nil {
		return fmt.Errorf("declare dlq: %w", err)
	}
	if err := ch.QueueBind(DeadQueue, "#", DeadExchange, false, nil); err != nil {
		return fmt.Errorf("bind dlq: %w", err)
	}
	return nil
}

func declareWorkQueue(ch *amqp.Channel, queue, routingKey string) error {
	args := amqp.Table{
		"x-dead-letter-exchange":    DeadExchange,
		"x-dead-letter-routing-key": DeadRoutingKey,
	}
	if _, err := ch.QueueDeclare(queue, true, false, false, false, args); err != nil {
		return fmt.Errorf("declare queue %s: %w", queue, err)
	}
	if err := ch.QueueBind(queue, routingKey, EventsExchange, false, nil); err != nil {
		return fmt.Errorf("bind queue %s (%s): %w", queue, routingKey, err)
	}
	return nil
}

// Publish 要求消息确实路由到队列。仅收到交换机 ACK 仍可能没有匹配的绑定。
func (b *Broker) Publish(ctx context.Context, routingKey, eventID string, payload []byte) error {
	return b.publish(ctx, EventsExchange, routingKey, amqp.Publishing{
		ContentType: "application/json", MessageId: eventID, Body: payload,
	})
}

// 首次投递与重试共用串行发布通道，每次只等待本条消息的确认。
func (b *Broker) publish(ctx context.Context, exchange, key string, msg amqp.Publishing) (err error) {
	defer func() {
		if err != nil {
			b.pubErrors.Add(1)
		} else {
			b.published.Add(1)
		}
	}()
	if err = b.dial(); err != nil {
		return err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.pubCh == nil || b.pubCh.IsClosed() {
		return errors.New("mq publish channel closed")
	}
	pubCtx, cancel := context.WithTimeout(ctx, PublishTimeout)
	defer cancel()
	msg.Timestamp = time.Now().UTC()
	msg.DeliveryMode = amqp.Persistent
	conf, err := b.pubCh.PublishWithDeferredConfirmWithContext(pubCtx, exchange, key, true, false, msg)
	if err != nil {
		return err
	}
	if conf == nil {
		return errors.New("mq confirm mode disabled")
	}
	ack, err := conf.WaitContext(pubCtx)
	if err != nil {
		// 超时后的迟到 Return 不能污染下一条消息，重建发布通道，保留消费连接。
		ch := b.pubCh
		b.pubCh = nil
		go ch.Close()
		return err
	}
	if !ack {
		return errors.New("mq broker nacked publish")
	}
	// mandatory 消息不可路由时，RabbitMQ 会先发 basic.return，再发 basic.ack。
	select {
	case ret, ok := <-b.returns:
		if !ok {
			return errors.New("mq return channel closed")
		}
		return fmt.Errorf("mq unroutable %q: %s", key, ret.ReplyText)
	default:
		return nil
	}
}

// Consume 启动带自动重连、手动确认、有限次重试与 DLX 死信路由的消费者循环。
func (b *Broker) Consume(ctx context.Context, cfg ConsumerConfig, handler ConsumerHandler) {
	if cfg.Prefetch <= 0 {
		cfg.Prefetch = 10
	}
	if cfg.MaxRetries <= 0 {
		cfg.MaxRetries = DefaultRetries
	}
	if cfg.RetryDelay <= 0 {
		cfg.RetryDelay = 100 * time.Millisecond
	}
	for ctx.Err() == nil {
		if err := b.consumeOnce(ctx, cfg, handler); err != nil && ctx.Err() == nil {
			slog.Warn("mq consumer disconnected, reconnecting", "queue", cfg.Queue, "error", err)
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Second):
			}
		}
	}
}

func (b *Broker) consumeOnce(ctx context.Context, cfg ConsumerConfig, handler ConsumerHandler) error {
	if err := b.dial(); err != nil {
		return err
	}
	b.mu.Lock()
	conn := b.conn
	b.mu.Unlock()
	if conn == nil || conn.IsClosed() {
		return errors.New("mq connection closed")
	}
	ch, err := conn.Channel()
	if err != nil {
		return err
	}
	defer ch.Close()

	if err := declareTopology(ch); err != nil {
		return err
	}
	if err := declareWorkQueue(ch, cfg.Queue, cfg.RoutingKey); err != nil {
		return err
	}
	if err := ch.Qos(cfg.Prefetch, 0, false); err != nil {
		return err
	}
	deliveries, err := ch.Consume(cfg.Queue, "", false, false, false, false, nil)
	if err != nil {
		return err
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case msg, ok := <-deliveries:
			if !ok {
				return errors.New("delivery channel closed")
			}
			b.handleDelivery(ctx, cfg, msg, handler)
		}
	}
}

func (b *Broker) handleDelivery(ctx context.Context, cfg ConsumerConfig, msg amqp.Delivery, handler ConsumerHandler) {
	eventID := msg.MessageId
	// DeliveryTag 仅在当前通道内唯一，缺少 MessageId 时交给业务约束去重。
	err := handler(ctx, eventID, msg.Body)
	if err == nil {
		b.acked.Add(1)
		if b.consumed != nil {
			b.consumed.WithLabelValues(cfg.Queue, "acked").Inc()
		}
		_ = msg.Ack(false)
		return
	}

	retry := retryCount(msg.Headers)
	if retry < cfg.MaxRetries {
		b.retried.Add(1)
		if b.consumed != nil {
			b.consumed.WithLabelValues(cfg.Queue, "retried").Inc()
		}
		select {
		case <-ctx.Done():
			_ = msg.Nack(false, true)
			return
		case <-time.After(cfg.RetryDelay * time.Duration(retry+1)):
		}
		headers := amqp.Table{}
		for k, v := range msg.Headers {
			headers[k] = v
		}
		headers[RetryHeader] = int32(retry + 1)
		headers["x-last-error"] = err.Error()
		pubErr := b.publish(ctx, "", cfg.Queue, amqp.Publishing{
			ContentType: msg.ContentType,
			MessageId:   msg.MessageId,
			Headers:     headers,
			Body:        msg.Body,
		})
		if pubErr == nil {
			_ = msg.Ack(false)
			return
		}
		_ = msg.Nack(false, true)
		return
	}

	// 重试次数耗尽：requeue=false 触发 RabbitMQ 将消息自动投递到 feed.dlx -> feed.dlq
	b.dead.Add(1)
	if b.consumed != nil {
		b.consumed.WithLabelValues(cfg.Queue, "dlq").Inc()
	}
	slog.Error("mq message exhausted retries, routing to dlq",
		"queue", cfg.Queue, "event_id", eventID, "retries", retry, "error", err)
	_ = msg.Nack(false, false)
}

func retryCount(headers amqp.Table) int {
	if headers == nil {
		return 0
	}
	switch v := headers[RetryHeader].(type) {
	case int:
		return v
	case int32:
		return int(v)
	case int64:
		return int(v)
	default:
		return 0
	}
}

func (b *Broker) Close() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	var err error
	if b.pubCh != nil {
		err = b.pubCh.Close()
		b.pubCh = nil
	}
	if b.conn != nil {
		err = errors.Join(err, b.conn.Close())
		b.conn = nil
	}
	return err
}

func (b *Broker) RegisterMetrics(reg prometheus.Registerer) {
	if reg == nil {
		return
	}
	counters := []struct {
		name, help string
		fn         func() int64
	}{
		{"feed_mq_published_total", "Confirmed RabbitMQ publishes, including retries.", b.published.Load},
		{"feed_mq_publish_errors_total", "RabbitMQ publish errors triggering fallback.", b.pubErrors.Load},
		{"feed_mq_acked_total", "MQ deliveries processed and acknowledged.", b.acked.Load},
		{"feed_mq_retried_total", "MQ deliveries scheduled for retry.", b.retried.Load},
		{"feed_mq_dlq_total", "MQ deliveries routed to dead-letter queue.", b.dead.Load},
	}
	for _, c := range counters {
		fn := c.fn
		_ = reg.Register(prometheus.NewCounterFunc(prometheus.CounterOpts{
			Name: c.name,
			Help: c.help,
		}, func() float64 { return float64(fn()) }))
	}
	if b.consumed != nil {
		_ = reg.Register(b.consumed)
	}
}

// RegisterQueueBacklog 在抓取时被动查询指定 RabbitMQ 队列的当前消息积压与在线消费者数。
func (b *Broker) RegisterQueueBacklog(reg prometheus.Registerer, queues ...string) {
	if reg == nil || len(queues) == 0 {
		return
	}
	cp := append([]string(nil), queues...)
	_ = reg.Register(&queueBacklogCollector{
		broker:    b,
		queues:    cp,
		messages:  prometheus.NewDesc("feed_mq_queue_messages", "Current ready messages waiting in a RabbitMQ queue.", []string{"queue"}, nil),
		consumers: prometheus.NewDesc("feed_mq_queue_consumers", "Current active consumers attached to a RabbitMQ queue.", []string{"queue"}, nil),
	})
}

type queueBacklogCollector struct {
	broker    *Broker
	queues    []string
	messages  *prometheus.Desc
	consumers *prometheus.Desc
}

func (c *queueBacklogCollector) Describe(ch chan<- *prometheus.Desc) {
	ch <- c.messages
	ch <- c.consumers
}

func (c *queueBacklogCollector) Collect(ch chan<- prometheus.Metric) {
	c.broker.mu.Lock()
	conn := c.broker.conn
	c.broker.mu.Unlock()
	if conn == nil || conn.IsClosed() {
		return
	}
	var chAMQP *amqp.Channel
	openChannel := func() (*amqp.Channel, error) {
		if chAMQP != nil && !chAMQP.IsClosed() {
			return chAMQP, nil
		}
		var err error
		chAMQP, err = conn.Channel()
		return chAMQP, err
	}
	defer func() {
		if chAMQP != nil && !chAMQP.IsClosed() {
			_ = chAMQP.Close()
		}
	}()
	for _, name := range c.queues {
		channel, err := openChannel()
		if err != nil {
			return
		}
		q, err := channel.QueueDeclarePassive(name, true, false, false, false, nil)
		if err != nil {
			// AMQP QueueDeclarePassive 遇 404 会关闭当前通道，置空以便下一个队列重新打开。
			if !channel.IsClosed() {
				_ = channel.Close()
			}
			chAMQP = nil
			continue
		}
		ch <- prometheus.MustNewConstMetric(c.messages, prometheus.GaugeValue, float64(q.Messages), name)
		ch <- prometheus.MustNewConstMetric(c.consumers, prometheus.GaugeValue, float64(q.Consumers), name)
	}
}
