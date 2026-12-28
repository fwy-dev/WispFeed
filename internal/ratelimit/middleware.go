package ratelimit

import (
	"context"
	"fmt"
	"math"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"

	"github.com/fwy-dev/WispFeed/internal/platform/httpx"
	"github.com/gin-gonic/gin"
)

// 确定每次请求使用的令牌桶键
type Key func(r *http.Request) string

// 取连接来源 IP，去掉端口
func ByIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// 配置受信任的负载均衡器地址段
type Proxies []netip.Prefix

// 检查地址是否属于可信代理
func (ps Proxies) has(addr string) bool {
	ip, err := netip.ParseAddr(addr)
	inside := func(p netip.Prefix) bool { return p.Contains(ip.Unmap()) }
	return err == nil && slices.ContainsFunc(ps, inside)
}

// 只解析可信代理转发的客户端地址
func (ps Proxies) ByIP(r *http.Request) string {
	peer := ByIP(r)
	if !ps.has(peer) {
		return peer
	}
	hops := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
	for _, hop := range slices.Backward(hops) {
		if hop = strings.TrimSpace(hop); hop != "" && !ps.has(hop) {
			return hop
		}
	}
	return peer
}

// 按键尝试消费一个令牌
type Allower interface {
	Allow(ctx context.Context, key string) (Result, error)
	Policy() (name string, perMinute int)
}

// 令牌充足时放行，否则返回限流响应
func Limit(l Allower, key Key) gin.HandlerFunc {
	name, perMinute := l.Policy()
	policy := fmt.Sprintf("%q;q=%d;w=60", name, perMinute)
	return func(c *gin.Context) {
		w, r := c.Writer, c.Request
		res, err := l.Allow(r.Context(), key(r))
		if err != nil {
			httpx.Error(c, http.StatusServiceUnavailable, "the rate limiter is not answering")
			return
		}
		w.Header().Add("RateLimit-Policy", policy)
		w.Header().Add("RateLimit", fmt.Sprintf("%q;a=%d", name, res.Remaining))
		if !res.Allowed {
			wait := math.Ceil(res.RetryAfter.Seconds())
			w.Header().Set("Retry-After", strconv.Itoa(int(wait)))
			httpx.Error(c, http.StatusTooManyRequests, "too many requests")
			return
		}
		c.Next()
	}
}
