package ratelimit

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

// 请求通过中间件后核对限流响应头
func TestLimit(t *testing.T) {
	l, clock := limiter(2, 30) // 初始允许两次突发，此后每两秒补一个
	key := func(*http.Request) string { return "ann" }
	h := gin.New()
	h.GET("/feed", Limit(l, key), func(c *gin.Context) {
		c.Status(http.StatusNoContent)
	})
	steps := []struct {
		wait   time.Duration
		status int
		left   string // 限流响应头
		retry  string // 重试等待时间响应头
	}{
		{0, 204, `"test";a=1`, ""},
		{0, 204, `"test";a=0`, ""},
		{0, 429, `"test";a=0`, "2"},
		{500 * time.Millisecond, 429, `"test";a=0`, "2"}, // 一秒半向上取整
		{time.Second, 429, `"test";a=0`, "1"},
		{500 * time.Millisecond, 204, `"test";a=0`, ""},
	}
	for i, s := range steps {
		*clock = clock.Add(s.wait)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", "/feed", nil))
		head := rec.Header()
		if rec.Code != s.status || head.Get("RateLimit") != s.left || head.Get("Retry-After") != s.retry {
			t.Fatalf("step %d: status %d, RateLimit %q, Retry-After %q", i+1,
				rec.Code, head.Get("RateLimit"), head.Get("Retry-After"))
		}
		if got := head.Get("RateLimit-Policy"); got != `"test";q=30;w=60` {
			t.Fatalf("step %d: RateLimit-Policy %q", i+1, got)
		}
	}
}

func TestByIP(t *testing.T) {
	for addr, want := range map[string]string{
		"203.0.113.7:51234":   "203.0.113.7",
		"[2001:db8::7]:51234": "2001:db8::7",
	} {
		r := httptest.NewRequest("GET", "/feed", nil)
		r.RemoteAddr = addr
		if got := ByIP(r); got != want {
			t.Errorf("ByIP(%q) = %q, want %q", addr, got, want)
		}
	}
}

// 根据直接连接来源判断真实客户端
func TestProxiesByIP(t *testing.T) {
	ours := Proxies{netip.MustParsePrefix("127.0.0.1/32"), netip.MustParsePrefix("10.0.0.0/8")}
	tests := []struct {
		name      string
		peer      string // 连接来源
		forwarded string // 转发地址请求头
		want      string
	}{
		{"a stranger is never believed", "198.51.100.9:4000", "203.0.113.7", "198.51.100.9"},
		{"our proxy is", "127.0.0.1:4000", "203.0.113.7", "203.0.113.7"},
		{"what the client wrote is ignored", "127.0.0.1:4000", "1.2.3.4, 203.0.113.7", "203.0.113.7"},
		{"two proxies of ours in a row", "127.0.0.1:4000", "1.2.3.4, 203.0.113.7, 10.1.2.3", "203.0.113.7"},
		{"an IPv6 client", "127.0.0.1:4000", "2001:db8::7", "2001:db8::7"},
		{"our proxy without the header", "127.0.0.1:4000", "", "127.0.0.1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest("GET", "/feed", nil)
			r.RemoteAddr = tt.peer
			if tt.forwarded != "" {
				r.Header.Set("X-Forwarded-For", tt.forwarded)
			}
			if got := ours.ByIP(r); got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

// 模拟限流器不可用
type away struct{ Allower }

func (away) Allow(context.Context, string) (Result, error) {
	return Result{}, errors.New("redis is away")
}

// 主限流器没有备用且不可用时的响应
func TestLimitFailsClosed(t *testing.T) {
	l, _ := limiter(2, 30)
	h := gin.New()
	h.GET("/feed", Limit(away{l}, ByIP), func(c *gin.Context) {
		t.Fatal("the request got through")
	})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/feed", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status %d, want 503", rec.Code)
	}
}
