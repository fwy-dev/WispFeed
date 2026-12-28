// live 包向在线客户端推送实时事件
package live

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/fwy-dev/WispFeed/internal/platform/httpx"
	"github.com/gin-gonic/gin"
)

// 空闲连接的心跳间隔
const beat = 15 * time.Second

// 向客户端单次写入的最长时间
const wait = 10 * time.Second

// 处理当前用户的实时事件流
type Handler struct {
	Done   <-chan struct{}             // 实例关闭时发出信号
	Hub    *Hub                        // 本实例的活动连接
	User   func(context.Context) int64 // 获取请求用户
	Missed Missed                      // 补发断线期间的事件
}

// 按从旧到新的顺序读取指定 ID 之后的事件
type Missed func(ctx context.Context, user, after int64) ([]Event, error)

// 保持事件流响应，直到连接断开或服务关闭
func (h *Handler) Stream(c *gin.Context) {
	ctx := c.Request.Context()
	user := h.User(ctx)
	events := h.Hub.Register(user)
	defer h.Hub.Unregister(user, events)
	after, err := strconv.ParseInt(c.GetHeader("Last-Event-ID"), 10, 64)
	var old []Event
	if err == nil {
		if old, err = h.Missed(ctx, user, after); err != nil {
			httpx.ServerError(c, err)
			return
		}
	}
	c.Header("Content-Type", "text/event-stream")
	c.Header("Cache-Control", "no-cache")
	c.Header("X-Accel-Buffering", "no")
	rc := http.NewResponseController(c.Writer)
	send := func(text string) error {
		rc.SetWriteDeadline(time.Now().Add(wait))
		if _, err := fmt.Fprint(c.Writer, text); err != nil {
			return err
		}
		return rc.Flush()
	}
	if send(": connected\n\n") != nil {
		return
	}
	var seen int64
	for _, e := range old {
		if send(e.text()) != nil {
			return
		}
		seen = e.ID
	}
	tick := time.NewTicker(beat)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-h.Done:
			return
		case <-tick.C:
			if send(": still here\n\n") != nil {
				return
			}
		case e, open := <-events:
			if !open {
				return
			}
			if e.ID != 0 && e.ID <= seen {
				continue
			}
			if send(e.text()) != nil {
				return
			}
		}
	}
}

func (e Event) text() string {
	text := fmt.Sprintf("event: %s\ndata: %s\n\n", e.Kind, e.Data)
	if e.ID != 0 {
		text = fmt.Sprintf("id: %d\n", e.ID) + text
	}
	return text
}
