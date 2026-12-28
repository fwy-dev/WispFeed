package live

import (
	"encoding/json"
	"sync"
)

// 事件发给指定用户，带 ID 的事件可在重连后补发
type Event struct {
	ID   int64           `json:"id,omitempty"`
	Kind string          `json:"kind"`
	Data json.RawMessage `json:"data"`
}

// 每条连接能缓冲的事件数
const buffer = 64

// 按用户管理本机打开的事件流
type Hub struct {
	mu      sync.Mutex
	streams map[int64]map[chan Event]bool
	dropped int
}

func NewHub() *Hub {
	return &Hub{streams: map[int64]map[chan Event]bool{}}
}

func (h *Hub) Register(user int64) chan Event {
	c := make(chan Event, buffer)
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.streams[user] == nil {
		h.streams[user] = map[chan Event]bool{}
	}
	h.streams[user][c] = true
	return c
}

func (h *Hub) Unregister(user int64, c chan Event) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.streams[user], c)
	if len(h.streams[user]) == 0 {
		delete(h.streams, user)
	}
}

// 向该用户的全部连接投递，避免阻塞
func (h *Hub) Deliver(user int64, e Event) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for c := range h.streams[user] {
		select {
		case c <- e:
		default:
			close(c)
			delete(h.streams[user], c)
			h.dropped++
		}
	}
}

// 断开所有连接，由客户端重连并补齐
func (h *Hub) Reset() {
	h.mu.Lock()
	defer h.mu.Unlock()
	for user, open := range h.streams {
		for c := range open {
			close(c)
		}
		delete(h.streams, user)
	}
}

// 当前实例上的连接数
func (h *Hub) Open() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := 0
	for _, open := range h.streams {
		n += len(open)
	}
	return n
}

// 因客户端过慢而断开的连接数
func (h *Hub) Dropped() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.dropped
}
