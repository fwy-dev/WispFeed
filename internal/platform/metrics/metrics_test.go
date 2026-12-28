package metrics

import (
	"bufio"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/fwy-dev/WispFeed/internal/jobs"
	"github.com/fwy-dev/WispFeed/internal/platform/testdb"
	"github.com/gin-gonic/gin"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
)

// 按正式中间件顺序构建最小测试接口
func measured(t *testing.T) (*HTTP, *httptest.Server) {
	m := NewHTTP(prometheus.NewRegistry())
	mux := gin.New()
	mux.Use(m.Measure, Route)
	mux.POST("/posts/:id/like", func(c *gin.Context) {
		c.Status(http.StatusNoContent)
	})
	mux.GET("/feed", func(c *gin.Context) {
		fmt.Fprint(c.Writer, "[]") // 未显式写状态码时默认为 200
	})
	mux.GET("/live", func(c *gin.Context) {
		w, r := c.Writer, c.Request
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, ": connected\n\n")
		if err := http.NewResponseController(w).Flush(); err != nil {
			t.Errorf("the stream can't flush: %v", err)
			return
		}
		<-r.Context().Done()
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return m, srv
}

// 使用路由模板，避免为每个帖子单独生成标签
func TestRouteIsThePattern(t *testing.T) {
	m, srv := measured(t)
	for _, post := range []string{"7", "8", "2000001"} {
		res, err := http.Post(srv.URL+"/posts/"+post+"/like", "", nil)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
	}
	for _, path := range []string{"/feed", "/nothing/here"} {
		res, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
	}
	for _, want := range []struct {
		route, status string
		n             float64
	}{
		{"POST /posts/{id}/like", "204", 3},
		{"GET /feed", "200", 1},
		{"other", "404", 1},
	} {
		got := testutil.ToFloat64(m.requests.WithLabelValues(want.route, want.status))
		if got != want.n {
			t.Errorf("%s %s: counted %v requests, want %v", want.route, want.status, got, want.n)
		}
	}
	if n := testutil.CollectAndCount(m.requests); n != 3 {
		t.Errorf("the counter has %d series, want 3", n)
	}
	// 每个有响应的 (route, status_class) 对应一份直方图
	if n := testutil.CollectAndCount(m.duration); n != 3 {
		t.Errorf("%d (route, status_class) series were timed, want 3", n)
	}
	if _, err := m.duration.GetMetricWithLabelValues("GET /feed", "2xx"); err != nil {
		t.Errorf("missing 2xx duration series for GET /feed: %v", err)
	}
	if _, err := m.duration.GetMetricWithLabelValues("other", "4xx"); err != nil {
		t.Errorf("missing 4xx duration series for other: %v", err)
	}
}

// IP 限流在 Route 之后执行，429 请求应归属真实路由模板而非 other。
func TestRateLimitKeepsRouteLabel(t *testing.T) {
	reg := prometheus.NewRegistry()
	m := NewHTTP(reg)
	mux := gin.New()
	mux.Use(m.Measure, Route, func(c *gin.Context) {
		c.AbortWithStatus(http.StatusTooManyRequests)
	})
	mux.GET("/feed", func(c *gin.Context) {
		c.Status(http.StatusOK)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	res, err := http.Get(srv.URL + "/feed")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()

	if got := testutil.ToFloat64(m.requests.WithLabelValues("GET /feed", "429")); got != 1 {
		t.Fatalf("GET /feed 429 count = %v, want 1", got)
	}
	if got := testutil.ToFloat64(m.requests.WithLabelValues("other", "429")); got != 0 {
		t.Fatalf("other 429 count = %v, want 0", got)
	}
}

// 主从连接池按 role 标签独立导出，互不冲突。
func TestPoolWithRole(t *testing.T) {
	db := testdb.New(t)
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	reg := prometheus.NewRegistry()
	Pool(reg, sqlDB)
	PoolWithRole(reg, sqlDB, "replica")

	mfs, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	roles := map[string]bool{}
	for _, mf := range mfs {
		if mf.GetName() != "feed_db_pool_max_connections" {
			continue
		}
		for _, m := range mf.GetMetric() {
			for _, lp := range m.GetLabel() {
				if lp.GetName() == "role" {
					roles[lp.GetValue()] = true
				}
			}
		}
	}
	if !roles["primary"] || !roles["replica"] {
		t.Fatalf("expected both primary and replica pool metrics, got %v", roles)
	}
}

// 流式响应必须及时刷新首行
func TestStreamStillFlushes(t *testing.T) {
	m, srv := measured(t)
	ctx, hangUp := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, "GET", srv.URL+"/live", nil)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	line, _ := bufio.NewReader(res.Body).ReadString('\n')
	if strings.TrimSpace(line) != ": connected" {
		t.Fatalf("the stream said %q, want the connected comment", line)
	}
	hangUp()
	srv.Close() // 等待处理函数返回
	if got := testutil.ToFloat64(m.requests.WithLabelValues("GET /live", "200")); got != 1 {
		t.Errorf("counted %v streams, want 1", got)
	}
	if n := testutil.CollectAndCount(m.duration); n != 0 {
		t.Errorf("%d routes were timed, want none: a stream is not a slow request", n)
	}
}

// 采集时直接从数据库读取队列状态
func TestQueueIsReadWhenAsked(t *testing.T) {
	db := testdb.New(t)
	ctx := context.Background()
	q := NewQueue(db)
	const waiting = `
		# HELP feed_queue_jobs Jobs in the queue.
		# TYPE feed_queue_jobs gauge
		feed_queue_jobs{status="dead"} 0
		feed_queue_jobs{status="running"} 0
		feed_queue_jobs{status="waiting"} %d
		# HELP feed_like_deltas Likes not yet in a post's count.
		# TYPE feed_like_deltas gauge
		feed_like_deltas %d
	`
	check := func(jobs, deltas int) {
		t.Helper()
		want := strings.NewReader(fmt.Sprintf(waiting, jobs, deltas))
		err := testutil.CollectAndCompare(q, want, "feed_queue_jobs", "feed_like_deltas")
		if err != nil {
			t.Fatal(err)
		}
	}
	check(0, 0)
	for range 3 {
		if err := jobs.Enqueue(ctx, db, "like", map[string]int{"post": 1}); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.WithContext(ctx).Exec(`insert into like_deltas (post_id, delta) values (1, 1), (1, 1)`).Error; err != nil {
		t.Fatal(err)
	}
	check(3, 2)
}
