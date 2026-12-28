package metrics

import (
	"cmp"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/prometheus/client_golang/prometheus"
)

// 统计接口请求量和耗时
type HTTP struct {
	requests *prometheus.CounterVec
	duration *prometheus.HistogramVec
}

func NewHTTP(reg prometheus.Registerer) *HTTP {
	m := &HTTP{
		requests: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "http_requests_total",
			Help: "Requests answered, by route and status.",
		}, []string{"route", "status"}),
		duration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "http_request_duration_seconds",
			Help:    "How long a request took, by route and status class.",
			Buckets: []float64{.005, .01, .015, .02, .03, .04, .06, .08, .1, .15, .25, .5, 1, 2.5, 10},
		}, []string{"route", "status_class"}),
	}
	reg.MustRegister(m.requests, m.duration)
	return m
}

func statusClass(code int) string {
	switch {
	case code >= 200 && code < 300:
		return "2xx"
	case code >= 300 && code < 400:
		return "3xx"
	case code >= 400 && code < 500:
		return "4xx"
	case code >= 500 && code < 600:
		return "5xx"
	default:
		return "other"
	}
}

// 在下游处理结束后采集请求指标
func (m *HTTP) Measure(c *gin.Context) {
	start := time.Now()
	c.Next()
	route := cmp.Or(c.Request.Pattern, "other")
	status := c.Writer.Status()
	m.requests.WithLabelValues(route, strconv.Itoa(status)).Inc()
	if c.Writer.Header().Get("Content-Type") == "text/event-stream" {
		return // 长连接只记录次数，不计入请求延迟
	}
	m.duration.WithLabelValues(route, statusClass(status)).Observe(time.Since(start).Seconds())
}

// 保留路由模板作为标签，避免动态 ID 增加指标数量
func Route(c *gin.Context) {
	method, path := c.Request.Method, c.FullPath()
	if path == "" {
		c.Next()
		return
	}
	if method == http.MethodHead {
		method = http.MethodGet
	}
	for _, p := range c.Params {
		path = strings.Replace(path, ":"+p.Key, "{"+p.Key+"}", 1)
	}
	c.Request.Pattern = method + " " + path
	c.Next()
}
