package live

import (
	"context"
	"encoding/json"
	"log/slog"
	"sync/atomic"

	"github.com/redis/go-redis/v9"
)

var publishErrors atomic.Int64

// PublishErrors 返回实时事件发布到 Redis Pub/Sub 的累计失败次数。
func PublishErrors() int64 { return publishErrors.Load() }

// 所有 API 实例共同订阅的频道
const channel = "live"

// 跨实例传递用户 ID 和事件
type message struct {
	User int64 `json:"user"`
	Event
}

// 向用户所在的各个实例广播事件
func Publish(ctx context.Context, rdb redis.Cmdable, user int64, e Event) error {
	b, err := json.Marshal(message{User: user, Event: e})
	if err != nil {
		publishErrors.Add(1)
		return err
	}
	if err := rdb.Publish(ctx, channel, b).Err(); err != nil {
		publishErrors.Add(1)
		return err
	}
	return nil
}

// 把订阅消息转发到本机连接，直到取消
func (h *Hub) Subscribe(ctx context.Context, rdb *redis.Client) {
	sub := rdb.Subscribe(ctx, channel)
	defer sub.Close()
	in := sub.ChannelWithSubscriptions()
	for {
		select {
		case <-ctx.Done():
			return
		case got := <-in:
			switch got := got.(type) {
			case *redis.Subscription:
				slog.Info("listening for live updates")
				h.Reset()
			case *redis.Message:
				var m message
				if err := json.Unmarshal([]byte(got.Payload), &m); err != nil {
					slog.Error("a live update could not be read", "error", err)
					continue
				}
				h.Deliver(m.User, m.Event)
			}
		}
	}
}
