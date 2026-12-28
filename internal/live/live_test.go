package live

import (
	"bufio"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/fwy-dev/WispFeed/internal/platform/testdb"
	"github.com/gin-gonic/gin"
)

func like(id int64) Event {
	return Event{ID: id, Kind: "like", Data: []byte(`{"actor":"bob","post_id":7}`)}
}

// 指定用户的本地连接数
func (h *Hub) open(user int64) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.streams[user])
}

// 仅向目标用户的所有连接发送事件
func TestDeliver(t *testing.T) {
	h := NewHub()
	phone, laptop, other := h.Register(1), h.Register(1), h.Register(2)
	h.Deliver(1, like(5))
	for _, c := range []chan Event{phone, laptop} {
		if got := <-c; got.ID != 5 {
			t.Fatalf("got event %d, want 5", got.ID)
		}
	}
	if len(other) != 0 {
		t.Fatal("user 2 got an event that was for user 1")
	}
	h.Unregister(1, phone)
	h.Unregister(1, laptop)
	h.Deliver(1, like(6)) // 用户不在线时无需处理
	if h.open(1) != 0 || h.open(2) != 1 {
		t.Fatalf("streams left: %d for user 1, %d for user 2, want 0 and 1", h.open(1), h.open(2))
	}
}

// 缓冲区已满时关闭慢连接
func TestSlowStreamIsDropped(t *testing.T) {
	h := NewHub()
	slow, fast := h.Register(1), h.Register(1)
	for i := range int64(buffer + 1) {
		h.Deliver(1, like(i+1))
		if got := <-fast; got.ID != i+1 {
			t.Fatalf("the fast stream got event %d, want %d", got.ID, i+1)
		}
	}
	n := 0
	for range slow { // 通道关闭后循环结束
		n++
	}
	if n != buffer || h.open(1) != 1 || h.dropped != 1 {
		t.Fatalf("the slow stream held %d events, %d streams are left, %d dropped: want %d, 1 and 1",
			n, h.open(1), h.dropped, buffer)
	}
	h.Unregister(1, slow) // 关闭后再次注销也应安全
}

// 并发连接、断开和投递，配合竞态检测
func TestHubCrowd(t *testing.T) {
	h := NewHub()
	var crowd sync.WaitGroup
	for user := range int64(50) {
		crowd.Go(func() {
			for range 100 {
				c := h.Register(user)
				h.Deliver(user, like(1))
				h.Deliver((user+1)%50, like(2))
				h.Unregister(user, c)
			}
		})
	}
	crowd.Wait()
	if len(h.streams) != 0 {
		t.Fatalf("%d users still have streams, want none", len(h.streams))
	}
}

// 用真实 HTTP 服务测试事件流和退出信号
func server(t *testing.T, h *Handler) (url string, left chan struct{}) {
	left = make(chan struct{}, 8)
	router := gin.New()
	router.GET("/", func(c *gin.Context) {
		h.Stream(c)
		left <- struct{}{}
	})
	srv := httptest.NewServer(router)
	t.Cleanup(srv.Close)
	return srv.URL, left
}

// 连接并读到首条注释，确认流已建立
func connect(t *testing.T, ctx context.Context, url, lastID string) *bufio.Scanner {
	t.Helper()
	req, _ := http.NewRequestWithContext(ctx, "GET", url, nil)
	if lastID != "" {
		req.Header.Set("Last-Event-ID", lastID)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { res.Body.Close() })
	if got := res.Header.Get("Content-Type"); got != "text/event-stream" {
		t.Fatalf("Content-Type is %q", got)
	}
	lines := bufio.NewScanner(res.Body)
	next(t, lines, ": connected", "")
	return lines
}

// 按顺序核对收到的文本行
func next(t *testing.T, lines *bufio.Scanner, want ...string) {
	t.Helper()
	for _, w := range want {
		if !lines.Scan() || lines.Text() != w {
			t.Fatalf("the stream said %q, want %q", lines.Text(), w)
		}
	}
}

// 验证事件编码及客户端断开后的清理
func TestStream(t *testing.T) {
	hub := NewHub()
	h := &Handler{Hub: hub, User: func(context.Context) int64 { return 1 }}
	url, left := server(t, h)
	ctx, hangUp := context.WithCancel(context.Background())
	lines := connect(t, ctx, url, "")

	hub.Deliver(1, like(5))
	hub.Deliver(1, Event{Kind: "post", Data: []byte(`{"post_id":7}`)})
	next(t, lines, "id: 5", "event: like", `data: {"actor":"bob","post_id":7}`, "",
		"event: post", `data: {"post_id":7}`, "")

	hangUp()
	<-left
	if hub.open(1) != 0 {
		t.Fatal("the client left, and its stream is still in the hub")
	}
}

// 重连时先补发遗漏事件
func TestStreamCatchesUp(t *testing.T) {
	hub := NewHub()
	h := &Handler{Hub: hub, User: func(context.Context) int64 { return 1 }}
	h.Missed = func(_ context.Context, user, after int64) ([]Event, error) {
		if user != 1 || after != 5 {
			return nil, fmt.Errorf("asked for user %d after %d", user, after)
		}
		hub.Deliver(1, like(7)) // 事件 7 同时出现在补发结果和实时缓冲中，客户端只应收到一次
		return []Event{like(6), like(7)}, nil
	}
	url, _ := server(t, h)
	lines := connect(t, context.Background(), url, "5")

	hub.Deliver(1, like(8))
	var ids []string
	for len(ids) < 3 && lines.Scan() {
		if id, ok := strings.CutPrefix(lines.Text(), "id: "); ok {
			ids = append(ids, id)
		}
	}
	if got := strings.Join(ids, " "); got != "6 7 8" {
		t.Fatalf("the stream sent events %s, want 6 7 8", got)
	}
}

// 两个实例通过同一 Redis 分发事件
func TestSubscribe(t *testing.T) {
	rdb := testdb.Redis(t)
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	a, b := NewHub(), NewHub()
	early := []chan Event{a.Register(1), b.Register(1)}
	go a.Subscribe(ctx, rdb)
	go b.Subscribe(ctx, rdb)
	for _, c := range early {
		if _, open := <-c; open {
			t.Fatal("a stream from before the hub listened got an event")
		}
	}

	onA, onB := a.Register(1), b.Register(1)
	if err := Publish(ctx, rdb, 1, like(5)); err != nil {
		t.Fatal(err)
	}
	for _, c := range []chan Event{onA, onB} {
		got := <-c
		if got.ID != 5 || got.Kind != "like" || string(got.Data) != string(like(5).Data) {
			t.Fatalf("got %+v", got)
		}
	}
}
