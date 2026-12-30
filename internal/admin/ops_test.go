package admin

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/fwy-dev/WispFeed/internal/auth"
	"github.com/gin-gonic/gin"
)

func init() {
	gin.SetMode(gin.TestMode)
}

func TestMonitoringAggregation(t *testing.T) {
	var mu sync.Mutex
	var seenQueries []string
	prom := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/targets":
			_, _ = w.Write([]byte(`{"status":"success","data":{"activeTargets":[{"labels":{"job":"api","instance":"api:9081"},"health":"up","lastScrape":"2026-12-29T10:00:00Z"}]}}`))
		case "/api/v1/rules":
			_, _ = w.Write([]byte(`{"status":"success","data":{"groups":[{"rules":[{"name":"FeedHighP99Latency","state":"inactive","labels":{"severity":"warning"},"annotations":{"summary":"成功请求 P99 延迟过高"},"alerts":[]}]}]}}`))
		case "/api/v1/query":
			q := r.URL.Query().Get("query")
			mu.Lock()
			seenQueries = append(seenQueries, q)
			mu.Unlock()
			val := "12.5"
			if strings.Contains(q, `status=~"2.."`) {
				val = "99.8"
			}
			_, _ = w.Write([]byte(`{"status":"success","data":{"result":[{"value":[1700000000,"` + val + `"]}]}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer prom.Close()

	h := New(nil, nil, nil, nil).WithOps(OpsConfig{
		PrometheusURL: prom.URL,
		GrafanaPath:   "/grafana/d/feed/feed?orgId=1",
	})
	r := gin.New()
	r.GET("/monitoring", h.Monitoring)

	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/monitoring", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("got %d: %s", rec.Code, rec.Body.String())
	}
	var out struct {
		Available      bool               `json:"available"`
		GrafanaFullURL string             `json:"grafana_full_url"`
		Targets        []monitoringTarget `json:"targets"`
		Alerts         []monitoringAlert  `json:"alerts"`
		Metrics        monitoringMetrics  `json:"metrics"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if !out.Available || out.GrafanaFullURL != "/grafana/d/feed/feed" || len(out.Targets) != 1 || len(out.Alerts) != 1 {
		t.Fatalf("unexpected monitoring response: %+v", out)
	}
	if out.Metrics.QPS == nil || *out.Metrics.QPS != 12.5 || out.Metrics.SuccessRatePct == nil || *out.Metrics.SuccessRatePct != 99.8 {
		t.Fatalf("unexpected metrics: %+v", out.Metrics)
	}

	// 确保 PromQL 指标名与真实导出指标严格对齐。
	joined := strings.Join(seenQueries, "\n")
	for _, want := range []string{
		`http_requests_total{status=~"2.."}`,
		`http_requests_total{status=~"5.."}`,
		`feed_db_pool_in_use_connections{role="primary"}`,
		`feed_db_pool_max_connections{role="replica"}`,
		`feed_queue_jobs{status="waiting"}`,
		`feed_queue_jobs{status="dead"}`,
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing expected PromQL fragment %q in:\n%s", want, joined)
		}
	}

	// 非站内 GrafanaPath 自动回退默认安全路径，未配置 Prometheus 时返回 available=false。
	unconfigured := New(nil, nil, nil, nil).WithOps(OpsConfig{GrafanaPath: "https://evil.example/x"})
	r2 := gin.New()
	r2.GET("/monitoring", unconfigured.Monitoring)
	rec2 := httptest.NewRecorder()
	r2.ServeHTTP(rec2, httptest.NewRequest(http.MethodGet, "/monitoring", nil))
	if rec2.Code != http.StatusOK || !strings.Contains(rec2.Body.String(), `"available":false`) || strings.Contains(rec2.Body.String(), "evil.example") {
		t.Fatalf("expected safe fallback, got %d: %s", rec2.Code, rec2.Body.String())
	}
}

func TestSessionCookieSetAndClear(t *testing.T) {
	tokens, err := auth.NewTokens("only-for-testing-admin-session-cookie-secret")
	if err != nil {
		t.Fatal(err)
	}
	signed, err := tokens.Issue(9)
	if err != nil {
		t.Fatal(err)
	}

	h := New(nil, nil, nil, nil).WithOps(OpsConfig{Tokens: tokens})
	r := gin.New()
	r.POST("/cookie", h.SetSessionCookie)
	r.DELETE("/cookie", h.ClearSessionCookie)

	req := httptest.NewRequest(http.MethodPost, "/cookie", nil)
	req.Header.Set("Authorization", "Bearer "+signed.Token)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("set cookie got %d", rec.Code)
	}
	cookies := rec.Result().Cookies()
	if len(cookies) != 1 || cookies[0].Name != auth.AdminCookieName || cookies[0].Path != auth.AdminCookiePath || !cookies[0].HttpOnly {
		t.Fatalf("unexpected cookies: %+v", cookies)
	}

	clearRec := httptest.NewRecorder()
	r.ServeHTTP(clearRec, httptest.NewRequest(http.MethodDelete, "/cookie", nil))
	if clearRec.Code != http.StatusNoContent {
		t.Fatalf("clear cookie got %d", clearRec.Code)
	}
	cleared := clearRec.Result().Cookies()
	if len(cleared) != 1 || cleared[0].MaxAge != -1 {
		t.Fatalf("expected cleared cookie, got %+v", cleared)
	}
}

func TestGrafanaPathRestrictedToProxy(t *testing.T) {
	for _, path := range []string{"https://other.invalid/grafana/", "/\\other.invalid", "//other.invalid", "/grafana/%2e%2e/admin", "/api/users"} {
		if safeInternalPath(path, "fallback") != "fallback" {
			t.Errorf("接受了非大屏路径 %s", path)
		}
	}
}

func TestMonitoringRuleFailureIsNotHealthy(t *testing.T) {
	prom := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/targets" {
			_, _ = w.Write([]byte(`{"status":"success","data":{"activeTargets":[]}}`))
			return
		}
		http.Error(w, "unavailable", 503)
	}))
	defer prom.Close()
	h := New(nil, nil, nil, nil).WithOps(OpsConfig{PrometheusURL: prom.URL})
	router := gin.New()
	router.GET("/", h.Monitoring)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	var result struct {
		Available   bool              `json:"available"`
		AlertsError string            `json:"alerts_error"`
		Alerts      []monitoringAlert `json:"alerts"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil || !result.Available || result.AlertsError == "" || result.Alerts == nil {
		t.Fatalf("告警故障应单独标记并保留目标信息: %s", rec.Body)
	}
}
