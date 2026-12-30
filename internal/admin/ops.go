package admin

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/fwy-dev/WispFeed/internal/auth"
	"github.com/fwy-dev/WispFeed/internal/platform/httpx"
	"github.com/fwy-dev/WispFeed/internal/users"
	"github.com/gin-gonic/gin"
)

const defaultGrafanaPath = "/grafana/d/feed/feed?orgId=1&kiosk=tv&refresh=5s"

// OpsConfig 描述管理后台运维与监控集成地址。
type OpsConfig struct {
	Tokens        *auth.Tokens
	PrometheusURL string
	OpsURL        string
	OpsToken      string
	GrafanaPath   string
}

func safeInternalPath(raw, fallback string) string {
	p := strings.TrimSpace(raw)
	u, err := url.ParseRequestURI(p)
	if err != nil || !strings.HasPrefix(p, "/grafana/") ||
		strings.Contains(u.Path, "\\") || strings.Contains(u.Path+"/", "/../") {
		return fallback
	}
	return p
}

func (h *Handler) WithOps(cfg OpsConfig) *Handler {
	h.tokens = cfg.Tokens
	h.promURL = strings.TrimRight(strings.TrimSpace(cfg.PrometheusURL), "/")
	h.opsURL = strings.TrimRight(strings.TrimSpace(cfg.OpsURL), "/")
	h.opsToken = strings.TrimSpace(cfg.OpsToken)
	h.grafanaPath = safeInternalPath(cfg.GrafanaPath, defaultGrafanaPath)
	h.promClient = &http.Client{Timeout: 4 * time.Second}
	h.opsClient = newOpsClient()
	return h
}

func (h *Handler) prometheusClient() *http.Client {
	if h.promClient != nil {
		return h.promClient
	}
	return &http.Client{Timeout: 4 * time.Second}
}

func (h *Handler) opsRunnerClient() *http.Client {
	if h.opsClient != nil {
		return h.opsClient
	}
	return newOpsClient()
}

func newOpsClient() *http.Client {
	// 执行器不使用重定向，禁止把内部鉴权头转交给其他服务。
	return &http.Client{Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
}

// SetSessionCookie 为已通过主库校验的管理员签发仅限 /grafana 路径的 HttpOnly Cookie。
func (h *Handler) SetSessionCookie(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	if h.tokens == nil {
		httpx.Error(c, http.StatusServiceUnavailable, "token verifier unavailable")
		return
	}
	token, ok := strings.CutPrefix(c.GetHeader("Authorization"), "Bearer ")
	if !ok || token == "" {
		httpx.Error(c, http.StatusUnauthorized, "missing bearer token")
		return
	}
	_, expires, err := h.tokens.Verify(token)
	if err != nil {
		httpx.Error(c, http.StatusUnauthorized, "invalid token")
		return
	}
	auth.SetAdminCookie(c.Writer, c.Request, token, int(time.Until(expires).Seconds()))
	c.Status(http.StatusNoContent)
}

// ClearSessionCookie 清除 Grafana 管理鉴权 Cookie。
func (h *Handler) ClearSessionCookie(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	auth.ClearAdminCookie(c.Writer, c.Request)
	c.Status(http.StatusNoContent)
}

// AuthCheck 供 Nginx auth_request 内部调用，核验 Bearer 令牌或管理 Cookie 对应的活跃管理员身份。
func (h *Handler) AuthCheck(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	if h.tokens == nil {
		httpx.Error(c, http.StatusServiceUnavailable, "token verifier unavailable")
		return
	}
	token, bearer := strings.CutPrefix(c.GetHeader("Authorization"), "Bearer ")
	if !bearer || token == "" {
		token = ""
		if cookie, err := c.Request.Cookie(auth.AdminCookieName); err == nil {
			token = strings.TrimSpace(cookie.Value)
		}
	}
	if token == "" {
		httpx.Error(c, http.StatusUnauthorized, "missing admin credentials")
		return
	}
	uid, _, err := h.tokens.Verify(token)
	if err != nil {
		httpx.Error(c, http.StatusUnauthorized, "invalid admin token")
		return
	}
	var isAdmin bool
	err = h.db.WithContext(c.Request.Context()).
		Raw("select is_admin from users where id = ? and status = 'active'", uid).
		Row().Scan(&isAdmin)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		httpx.Error(c, http.StatusUnauthorized, "inactive account")
	case err != nil:
		httpx.ServerError(c, err)
	case !isAdmin:
		httpx.Error(c, http.StatusForbidden, "admin required")
	default:
		c.Status(http.StatusNoContent)
	}
}

type monitoringTarget struct {
	Job        string `json:"job"`
	Instance   string `json:"instance"`
	Health     string `json:"health"`
	LastScrape string `json:"last_scrape"`
	LastError  string `json:"last_error,omitempty"`
}

type monitoringAlert struct {
	Name        string `json:"name"`
	State       string `json:"state"`
	Severity    string `json:"severity"`
	Summary     string `json:"summary"`
	Description string `json:"description,omitempty"`
	ActiveCount int    `json:"active_count"`
}

type monitoringMetrics struct {
	QPS            *float64 `json:"qps"`
	SuccessRatePct *float64 `json:"success_rate_pct"`
	P95Ms          *float64 `json:"p95_ms"`
	P99Ms          *float64 `json:"p99_ms"`
	RateLimitedRPS *float64 `json:"rate_limited_rps"`
	ServerErrorRPS *float64 `json:"server_error_rps"`
	DBPrimaryInUse *float64 `json:"db_primary_in_use"`
	DBPrimaryMax   *float64 `json:"db_primary_max"`
	DBReplicaInUse *float64 `json:"db_replica_in_use"`
	DBReplicaMax   *float64 `json:"db_replica_max"`
	TimelineHitPct *float64 `json:"timeline_hit_pct"`
	JobsWaiting    *float64 `json:"jobs_waiting"`
	JobsDead       *float64 `json:"jobs_dead"`
	LiveStreams    *float64 `json:"live_streams"`
}

// Monitoring 聚合 Prometheus 实时采集目标、告警状态与核心运行时指标。
func (h *Handler) Monitoring(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	embedURL := safeInternalPath(h.grafanaPath, defaultGrafanaPath)
	fullURL, _, _ := strings.Cut(embedURL, "?")
	resp := gin.H{
		"available":             false,
		"prometheus_configured": h.promURL != "",
		"grafana_embed_url":     embedURL,
		"grafana_full_url":      fullURL,
		"scraped_at":            time.Now().UTC().Format(time.RFC3339),
		"targets":               []monitoringTarget{},
		"alerts":                []monitoringAlert{},
		"metrics":               monitoringMetrics{},
	}
	if h.promURL == "" {
		resp["reason"] = "未配置 PROMETHEUS_URL，当前环境未连接 Prometheus"
		httpx.JSON(c, http.StatusOK, resp)
		return
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), 4*time.Second)
	defer cancel()
	client := h.prometheusClient()

	targets, err := fetchPromTargets(ctx, client, h.promURL)
	if err != nil {
		resp["reason"] = "无法连接 Prometheus：" + err.Error()
		httpx.JSON(c, http.StatusOK, resp)
		return
	}
	alerts, alertErr := fetchPromAlerts(ctx, client, h.promURL)
	if alertErr != nil {
		resp["alerts_error"] = "无法读取告警规则，请检查 Prometheus 规则接口。"
	}
	metrics := fetchPromMetrics(ctx, client, h.promURL)

	resp["available"] = true
	resp["targets"] = targets
	resp["alerts"] = alerts
	resp["metrics"] = metrics
	httpx.JSON(c, http.StatusOK, resp)
}

func fetchPromTargets(ctx context.Context, client *http.Client, base string) ([]monitoringTarget, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/api/v1/targets?state=active", nil)
	if err != nil {
		return nil, err
	}
	res, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, errors.New(res.Status)
	}
	var payload struct {
		Status string `json:"status"`
		Data   struct {
			ActiveTargets []struct {
				Labels     map[string]string `json:"labels"`
				Health     string            `json:"health"`
				LastScrape string            `json:"lastScrape"`
				LastError  string            `json:"lastError"`
			} `json:"activeTargets"`
		} `json:"data"`
	}
	if err := json.NewDecoder(res.Body).Decode(&payload); err != nil {
		return nil, err
	}
	if payload.Status != "success" || payload.Data.ActiveTargets == nil {
		return nil, errors.New("invalid Prometheus targets response")
	}
	out := make([]monitoringTarget, 0, len(payload.Data.ActiveTargets))
	for _, t := range payload.Data.ActiveTargets {
		out = append(out, monitoringTarget{
			Job:        t.Labels["job"],
			Instance:   t.Labels["instance"],
			Health:     t.Health,
			LastScrape: t.LastScrape,
			LastError:  t.LastError,
		})
	}
	return out, nil
}

func fetchPromAlerts(ctx context.Context, client *http.Client, base string) ([]monitoringAlert, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/api/v1/rules?type=alert", nil)
	if err != nil {
		return []monitoringAlert{}, err
	}
	res, err := client.Do(req)
	if err != nil {
		return []monitoringAlert{}, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return []monitoringAlert{}, errors.New(res.Status)
	}
	var payload struct {
		Status string `json:"status"`
		Data   struct {
			Groups []struct {
				Rules []struct {
					Name        string            `json:"name"`
					State       string            `json:"state"`
					Health      string            `json:"health"`
					Labels      map[string]string `json:"labels"`
					Annotations map[string]string `json:"annotations"`
					Alerts      []json.RawMessage `json:"alerts"`
				} `json:"rules"`
			} `json:"groups"`
		} `json:"data"`
	}
	if err := json.NewDecoder(res.Body).Decode(&payload); err != nil {
		return []monitoringAlert{}, err
	}
	if payload.Status != "success" || payload.Data.Groups == nil {
		return []monitoringAlert{}, errors.New("invalid Prometheus rules response")
	}
	out := make([]monitoringAlert, 0)
	for _, g := range payload.Data.Groups {
		for _, r := range g.Rules {
			if r.Health != "" && r.Health != "ok" {
				r.State = "unknown"
			}
			out = append(out, monitoringAlert{
				Name:        r.Name,
				State:       r.State,
				Severity:    r.Labels["severity"],
				Summary:     r.Annotations["summary"],
				Description: r.Annotations["description"],
				ActiveCount: len(r.Alerts),
			})
		}
	}
	return out, nil
}

// 指标名与标签严格对齐 internal/platform/metrics 与 deploy/prometheus-rules.yml。
func fetchPromMetrics(ctx context.Context, client *http.Client, base string) monitoringMetrics {
	queries := map[string]string{
		"qps":          `sum(rate(http_requests_total[1m]))`,
		"success_rate": `100 * sum(rate(http_requests_total{status=~"2.."}[5m])) / sum(rate(http_requests_total[5m]))`,
		"p95_ms":       `1000 * histogram_quantile(0.95, sum by (le) (rate(http_request_duration_seconds_bucket{status_class="2xx"}[5m])))`,
		"p99_ms":       `1000 * histogram_quantile(0.99, sum by (le) (rate(http_request_duration_seconds_bucket{status_class="2xx"}[5m])))`,
		"rate_limited": `sum(rate(http_requests_total{status="429"}[1m]))`,
		"server_error": `sum(rate(http_requests_total{status=~"5.."}[1m]))`,
		"db_pri_use":   `sum(feed_db_pool_in_use_connections{role="primary"})`,
		"db_pri_max":   `sum(feed_db_pool_max_connections{role="primary"})`,
		"db_rep_use":   `sum(feed_db_pool_in_use_connections{role="replica"})`,
		"db_rep_max":   `sum(feed_db_pool_max_connections{role="replica"})`,
		"timeline_hit": `100 * sum(rate(feed_timeline_hits_total[5m])) / (sum(rate(feed_timeline_hits_total[5m])) + sum(rate(feed_timeline_misses_total[5m])))`,
		"jobs_waiting": `max(feed_queue_jobs{status="waiting"})`,
		"jobs_dead":    `max(feed_queue_jobs{status="dead"})`,
		"live_streams": `sum(feed_live_streams)`,
	}
	results := make(map[string]*float64, len(queries))
	var mu sync.Mutex
	var wg sync.WaitGroup
	for key, expr := range queries {
		wg.Add(1)
		go func(k, q string) {
			defer wg.Done()
			val := queryPromScalar(ctx, client, base, q)
			mu.Lock()
			results[k] = val
			mu.Unlock()
		}(key, expr)
	}
	wg.Wait()
	return monitoringMetrics{
		QPS:            results["qps"],
		SuccessRatePct: results["success_rate"],
		P95Ms:          results["p95_ms"],
		P99Ms:          results["p99_ms"],
		RateLimitedRPS: results["rate_limited"],
		ServerErrorRPS: results["server_error"],
		DBPrimaryInUse: results["db_pri_use"],
		DBPrimaryMax:   results["db_pri_max"],
		DBReplicaInUse: results["db_rep_use"],
		DBReplicaMax:   results["db_rep_max"],
		TimelineHitPct: results["timeline_hit"],
		JobsWaiting:    results["jobs_waiting"],
		JobsDead:       results["jobs_dead"],
		LiveStreams:    results["live_streams"],
	}
}

func queryPromScalar(ctx context.Context, client *http.Client, base, expr string) *float64 {
	endpoint := base + "/api/v1/query?query=" + url.QueryEscape(expr)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil
	}
	res, err := client.Do(req)
	if err != nil {
		return nil
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil
	}
	var payload struct {
		Status string `json:"status"`
		Data   struct {
			Result []struct {
				Value []any `json:"value"`
			} `json:"result"`
		} `json:"data"`
	}
	if err := json.NewDecoder(res.Body).Decode(&payload); err != nil || payload.Status != "success" || len(payload.Data.Result) == 0 {
		return nil
	}
	vals := payload.Data.Result[0].Value
	if len(vals) < 2 {
		return nil
	}
	str, ok := vals[1].(string)
	if !ok {
		return nil
	}
	f, err := strconv.ParseFloat(str, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return nil
	}
	return &f
}

// ProxyOps 将已通过主库管理员鉴权的运维请求安全转发到内部 ops 执行器。
func (h *Handler) ProxyOps(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	if h.opsURL == "" || h.opsToken == "" {
		if c.Request.URL.Path == "/admin/ops/status" {
			httpx.JSON(c, http.StatusOK, gin.H{"enabled": false, "target_db": "", "target_label": "未连接隔离压测环境", "recent_tasks": []string{}})
			return
		}
		httpx.Error(c, http.StatusServiceUnavailable, "ops runner not configured")
		return
	}
	subPath := strings.TrimPrefix(c.Request.URL.Path, "/admin/ops")
	if !strings.HasPrefix(subPath, "/") || strings.Contains(subPath, "..") {
		httpx.Error(c, http.StatusBadRequest, "invalid ops path")
		return
	}
	targetURL := h.opsURL + subPath
	if raw := c.Request.URL.RawQuery; raw != "" {
		targetURL += "?" + raw
	}

	ctx := c.Request.Context()
	uid := users.ID(ctx)
	actorHandle := ""
	if acc, err := h.accounts.Me(ctx, uid); err == nil {
		actorHandle = acc.Handle
	}

	var body io.Reader
	if c.Request.Body != nil && c.Request.Method != http.MethodGet && c.Request.Method != http.MethodHead {
		body = io.LimitReader(c.Request.Body, 1<<20)
	}
	req, err := http.NewRequestWithContext(ctx, c.Request.Method, targetURL, body)
	if err != nil {
		httpx.ServerError(c, err)
		return
	}
	if ct := c.GetHeader("Content-Type"); ct != "" {
		req.Header.Set("Content-Type", ct)
	}
	req.Header.Set("X-Ops-Token", h.opsToken)
	req.Header.Set("X-Admin-ID", strconv.FormatInt(uid, 10))
	if actorHandle != "" {
		req.Header.Set("X-Admin-Handle", actorHandle)
	}

	res, err := h.opsRunnerClient().Do(req)
	if err != nil {
		httpx.Error(c, http.StatusServiceUnavailable, "ops runner unavailable")
		return
	}
	defer res.Body.Close()

	if c.Request.Method == http.MethodPost && (subPath == "/seed/run" || subPath == "/bench/run" || subPath == "/tasks/cancel") {
		slog.InfoContext(ctx, "ops_action", "actor_id", uid, "actor_handle", actorHandle, "path", subPath, "status", res.StatusCode)
	}

	if ct := res.Header.Get("Content-Type"); ct != "" {
		c.Header("Content-Type", ct)
	}
	c.Status(res.StatusCode)
	if c.Request.Method != http.MethodHead && res.StatusCode != http.StatusNoContent {
		_, _ = io.Copy(c.Writer, io.LimitReader(res.Body, 8<<20))
	}
}
