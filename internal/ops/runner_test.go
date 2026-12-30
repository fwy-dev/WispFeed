package ops

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

func init() {
	gin.SetMode(gin.TestMode)
}

func newTestRunner(t *testing.T, enabled bool) (*Runner, string) {
	t.Helper()
	dir := t.TempDir()
	r := NewRunner(Config{
		Enabled:       enabled,
		DatabaseURL:   "postgres://bench_owner:" + strings.Repeat("a", 64) + "@bench-postgres:5432/feed_bench?sslmode=disable&connect_timeout=5",
		Marker:        strings.Repeat("b", 64),
		RedisURL:      "redis://redis:6379/0",
		TargetBaseURL: "http://nginx:8080",
		Token:         "secret-ops-token",
		LoadDir:       filepath.Join(dir, "load"),
		SeedOutDir:    filepath.Join(dir, "seed-out"),
		ResultsDir:    filepath.Join(dir, "results"),
		ScriptsDir:    filepath.Join(dir, "scripts"),
	})
	return r, dir
}

func doReq(h http.Handler, method, path, token, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if token != "" {
		req.Header.Set("X-Ops-Token", token)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestOpsAuthStatusAndValidation(t *testing.T) {
	r, dir := newTestRunner(t, true)
	h := r.Router()

	if rec := doReq(h, http.MethodGet, "/healthz", "", ""); rec.Code != http.StatusOK {
		t.Fatalf("healthz got %d", rec.Code)
	}
	if rec := doReq(h, http.MethodGet, "/status", "", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("missing token got %d", rec.Code)
	}
	if rec := doReq(h, http.MethodGet, "/status", "wrong", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong token got %d", rec.Code)
	}

	// 写入最新造数摘要，验证 status 可读取。
	if err := os.MkdirAll(filepath.Join(dir, "seed-out"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "seed-out", "latest.json"), []byte(`{"scale":"small","users":1000}`), 0o644); err != nil {
		t.Fatal(err)
	}

	rec := doReq(h, http.MethodGet, "/status", "secret-ops-token", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status got %d: %s", rec.Code, rec.Body.String())
	}
	var st struct {
		Enabled    bool            `json:"enabled"`
		TargetDB   string          `json:"target_db"`
		LatestSeed json.RawMessage `json:"latest_seed"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	if !st.Enabled || st.TargetDB != "feed_bench" || !strings.Contains(string(st.LatestSeed), `"small"`) {
		t.Fatalf("unexpected status: %+v", st)
	}

	// Seed 确认词不匹配或参数越界应拒绝。
	if rec := doReq(h, http.MethodPost, "/seed/run", "secret-ops-token", `{"scale":"small","confirm":"wrong"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("wrong confirm got %d", rec.Code)
	}
	if rec := doReq(h, http.MethodPost, "/seed/run", "secret-ops-token", `{"users":10,"confirm":"feed_bench"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("users out of range got %d", rec.Code)
	}

	// Bench 场景白名单和参数范围校验。
	if rec := doReq(h, http.MethodPost, "/bench/run", "secret-ops-token", `{"scenario":"S99","rate":10,"duration_sec":10}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid scenario got %d", rec.Code)
	}
	if rec := doReq(h, http.MethodPost, "/bench/run", "secret-ops-token", `{"scenario":"S08","rate":9999,"duration_sec":10}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("rate out of range got %d", rec.Code)
	}
	if rec := doReq(h, http.MethodGet, "/bench/scenarios", "secret-ops-token", ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"S08"`) {
		t.Fatalf("scenarios got %d: %s", rec.Code, rec.Body.String())
	}

	// 关闭开关时拒绝执行 Seed 与 Bench。
	disabled, _ := newTestRunner(t, false)
	dh := disabled.Router()
	if rec := doReq(dh, http.MethodPost, "/seed/run", "secret-ops-token", `{"scale":"small","confirm":"feed_bench"}`); rec.Code != http.StatusForbidden {
		t.Fatalf("disabled seed got %d", rec.Code)
	}
	if rec := doReq(dh, http.MethodPost, "/bench/run", "secret-ops-token", `{"scenario":"S01","rate":10,"duration_sec":10}`); rec.Code != http.StatusForbidden {
		t.Fatalf("disabled bench got %d", rec.Code)
	}
}

func TestReportsListingAndPathSafety(t *testing.T) {
	r, dir := newTestRunner(t, true)
	h := r.Router()

	opsDir := filepath.Join(dir, "results", "ops")
	if err := os.MkdirAll(opsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	sampleJSON := `{
        "scenario_id":"S08","scenario_name":"全业务中文混合读写",
        "time":"2026-12-29T10:00:00Z","dataset":{"scale":"small"},"config":{"rate":30},
        "limit_mode":"protected","requests":900,"success_rps":30.0,"business_success_rate":100,
        "errors":{"rate_limited":0,"server_errors":0},"ms":{"med":2.5,"p(95)":6.1,"p(99)":9.8}
    }`
	if err := os.WriteFile(filepath.Join(opsDir, "s08-demo.json"), []byte(sampleJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(opsDir, "s08-demo.md"), []byte("# 压测报告"), 0o644); err != nil {
		t.Fatal(err)
	}

	list := doReq(h, http.MethodGet, "/bench/reports", "secret-ops-token", "")
	if list.Code != http.StatusOK || !strings.Contains(list.Body.String(), `"s08-demo"`) || !strings.Contains(list.Body.String(), `"p95_ms":6.1`) || !strings.Contains(list.Body.String(), `"requests":900`) {
		t.Fatalf("list reports got %d: %s", list.Code, list.Body.String())
	}

	detail := doReq(h, http.MethodGet, "/bench/reports/s08-demo", "secret-ops-token", "")
	if detail.Code != http.StatusOK || !strings.Contains(detail.Body.String(), `"mode":"protected"`) || !strings.Contains(detail.Body.String(), "# 压测报告") {
		t.Fatalf("get report got %d: %s", detail.Code, detail.Body.String())
	}

	// 非法 ID（含点号/空格）和不存在报告校验。
	if rec := doReq(h, http.MethodGet, "/bench/reports/bad.id", "secret-ops-token", ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid id got %d", rec.Code)
	}
	if rec := doReq(h, http.MethodGet, "/bench/reports/missing-id", "secret-ops-token", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("missing got %d", rec.Code)
	}
}

func TestTaskMutexAndCancel(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix sleep test runs in linux/WSL")
	}
	r, _ := newTestRunner(t, true)
	task, ctx, err := r.startTask("bench", "测试任务", "boss")
	if err != nil {
		t.Fatal(err)
	}
	// 运行期间不可启动第二个任务。
	if _, _, err := r.startTask("seed", "并发任务", "boss"); err == nil {
		t.Fatal("expected mutex conflict for concurrent task")
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		code, runErr := r.execStream(ctx, task, "sh", []string{"-c", "echo started; sleep 10"}, os.Environ())
		r.finishTask(task, code, runErr)
	}()

	time.Sleep(100 * time.Millisecond)
	rec := doReq(r.Router(), http.MethodPost, "/tasks/cancel", "secret-ops-token", `{"task_id":"`+task.ID+`"}`)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("cancel got %d: %s", rec.Code, rec.Body.String())
	}
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("task did not cancel in time")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.current.Status != "cancelled" {
		t.Fatalf("expected cancelled status, got %s", r.current.Status)
	}
}

func TestUnsafeTargetsDisabled(t *testing.T) {
	base, _ := newTestRunner(t, true)
	for _, change := range []func(*Config){
		func(c *Config) { c.DatabaseURL = "postgres://feed@postgres:5432/feed" },
		func(c *Config) { c.Marker = "" },
		func(c *Config) { c.TargetBaseURL = "http://example.invalid" },
		func(c *Config) { c.RedisURL = "redis://localhost:6379/0" },
	} {
		cfg := base.cfg
		change(&cfg)
		r := NewRunner(cfg)
		if r.cfg.Enabled {
			t.Fatal("非隔离目标不得启用")
		}
		for _, path := range []string{"/seed/run", "/bench/run"} {
			if rec := doReq(r.Router(), "POST", path, cfg.Token, "{}"); rec.Code != 403 {
				t.Errorf("%s: %d", path, rec.Code)
			}
		}
	}
}

// 用立即退出的进程覆盖任务异步写入与首次响应并发的路径，无需外部数据库。
func TestSeedTaskSnapshot(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("需要 Unix 命令")
	}
	r, _ := newTestRunner(t, true)
	r.cfg.SeedBin = "/bin/false"
	rec := doReq(r.Router(), "POST", "/seed/run", r.cfg.Token, `{"scale":"small","confirm":"feed_bench"}`)
	if rec.Code != 202 {
		t.Fatalf("%d", rec.Code)
	}
	var initial Task
	if err := json.Unmarshal(rec.Body.Bytes(), &initial); err != nil || initial.Status != "running" {
		t.Fatalf("首次响应异常: %s", rec.Body.String())
	}
	for i := 0; i < 100; i++ {
		time.Sleep(10 * time.Millisecond)
		r.mu.Lock()
		done := r.current.Status == "failed"
		r.mu.Unlock()
		if done {
			return
		}
	}
	t.Fatal("任务未结束")
}

func TestLongLogDoesNotBlockTask(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("需要 Unix 命令")
	}
	r, _ := newTestRunner(t, true)
	task, ctx, err := r.startTask("bench", "长日志", "boss")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := r.execStream(ctx, task, "sh", []string{"-c", "printf '%0200000d\\n完成\\n' 1"}, os.Environ())
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		r.cancel()
		t.Fatal("长日志导致进程无法退出")
	}
	if len(task.Logs) != 2 || !strings.HasSuffix(task.Logs[0], "…") || task.Logs[1] != "完成" {
		t.Fatal("超长行应截断并继续读取下一行")
	}
}

func TestCancelRequiresCurrentTaskID(t *testing.T) {
	r, _ := newTestRunner(t, true)
	task, ctx, err := r.startTask("seed", "新任务", "boss")
	if err != nil {
		t.Fatal(err)
	}
	defer r.cancel()
	h := r.Router()
	for body, want := range map[string]int{"": 400, "{}": 400, `{"task_id":"old"}`: 409} {
		rec := doReq(h, "POST", "/tasks/cancel", r.cfg.Token, body)
		if rec.Code != want || ctx.Err() != nil {
			t.Fatalf("无效中止请求 %q 影响了新任务，状态 %d", body, rec.Code)
		}
	}
	rec := doReq(h, "POST", "/tasks/cancel", r.cfg.Token, `{"task_id":"`+task.ID+`"}`)
	if rec.Code != 204 || ctx.Err() == nil {
		t.Fatal("未能中止指定任务")
	}
}

func TestReportRequiresSteadySuccess(t *testing.T) {
	for _, tc := range []struct {
		payload string
		passed  bool
	}{
		{`"success_requests":0,"errors":{"rate_limited":10}`, false},
		{`"success_requests":8,"errors":{"rate_limited":2}`, true},
		{`"success_requests":9,"errors":{"validation_failed":1}`, false},
		{`"success_requests":9,"errors":{"server_errors":1}`, false},
		{`"success_requests":9,"errors":{"timeouts":1}`, false},
	} {
		s, ok := parseReportSummary("demo", "ops", []byte(`{"scenario_id":"S01","requests":10,`+tc.payload+`}`))
		if !ok || s.passed() != tc.passed {
			t.Fatalf("报告结果异常 %+v", s)
		}
	}
}

func TestColdProbeRejectsWarmup(t *testing.T) {
	r, _ := newTestRunner(t, true)
	rec := doReq(r.Router(), "POST", "/bench/run", r.cfg.Token, `{"scenario":"S04","cache_mode":"cold","warmup_sec":5}`)
	if rec.Code != 400 {
		t.Fatalf("同一批探针不应先预热: %d", rec.Code)
	}
}
