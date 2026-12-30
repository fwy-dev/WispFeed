// Package ops 提供受管理员鉴权保护的 Seed 造数与 k6 压测执行器。
// 该服务仅在内部网络运行，通过共享密钥与 API 通信，不挂载 docker.sock。
package ops

import (
	"bufio"
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/fwy-dev/WispFeed/internal/platform/benchdb"
	"github.com/fwy-dev/WispFeed/internal/platform/httpx"
	"github.com/fwy-dev/WispFeed/internal/platform/postgres"
	"github.com/fwy-dev/WispFeed/internal/platform/redisx"
	"github.com/gin-gonic/gin"
)

const (
	maxLogLines    = 400
	maxLineBytes   = 4096
	maxHistorySize = 10
)

var validReportID = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,119}$`)

// Config 配置运维执行器依赖与目标环境。仅允许连接隔离压测环境。
type Config struct {
	Enabled       bool
	Marker        string
	DatabaseURL   string
	RedisURL      string
	TargetBaseURL string
	Token         string
	SeedBin       string
	LoadTokensBin string
	K6Bin         string
	ScriptsDir    string
	LoadDir       string
	SeedOutDir    string
	ResultsDir    string
	LimitMode     string
	BigAccount    int
}

func (c *Config) defaults() {
	if c.SeedBin == "" {
		c.SeedBin = "/seed"
	}
	if c.LoadTokensBin == "" {
		c.LoadTokensBin = "/loadtokens"
	}
	if c.K6Bin == "" {
		c.K6Bin = "/usr/bin/k6"
	}
	if c.ScriptsDir == "" {
		c.ScriptsDir = "/scripts"
	}
	if c.LoadDir == "" {
		c.LoadDir = "/load"
	}
	if c.SeedOutDir == "" {
		c.SeedOutDir = "/seed-out"
	}
	if c.ResultsDir == "" {
		c.ResultsDir = "/results"
	}
	if c.TargetBaseURL == "" {
		c.TargetBaseURL = "http://nginx:8080"
	}
	if c.LimitMode == "" {
		c.LimitMode = "protected"
	}
	if c.BigAccount <= 0 {
		c.BigAccount = 1000
	}
}

// Scenario 描述一个白名单内的 k6 中文压测场景。
type Scenario struct {
	ID                string `json:"id"`
	Name              string `json:"name"`
	Script            string `json:"script"`
	Description       string `json:"description"`
	SupportsCacheMode bool   `json:"supports_cache_mode"`
	DefaultRate       int    `json:"default_rate"`
	DefaultDuration   int    `json:"default_duration_sec"`
}

var Scenarios = []Scenario{
	{ID: "S01", Name: "普通用户浏览关注流", Script: "scenarios/s01_feed_browse.js", Description: "基础读取性能，校验关注流排序去重与 20% 游标翻页", DefaultRate: 15, DefaultDuration: 15},
	{ID: "S02", Name: "Feed 冷缓存访问", Script: "scenarios/s02_feed_cold.js", Description: "启动前清理时间线与作者缓存，测冷启动重建与回源", DefaultRate: 10, DefaultDuration: 15},
	{ID: "S03", Name: "Feed 热缓存访问", Script: "scenarios/s03_feed_hot.js", Description: "预热热点读者池，稳态仅测多级缓存命中性能", DefaultRate: 25, DefaultDuration: 15},
	{ID: "S04", Name: "不同大 V 关注数量", Script: "scenarios/s04_celebrity_fanout.js", Description: "对比 0/1/4/16/64/65 位大 V 探针账号的推拉融合延迟", SupportsCacheMode: true, DefaultRate: 10, DefaultDuration: 20},
	{ID: "S05", Name: "大 V 发帖后粉丝集中访问", Script: "scenarios/s05_celebrity_burst.js", Description: "热点读取、发帖幂等重试与新帖可见延迟实测", DefaultRate: 15, DefaultDuration: 20},
	{ID: "S06", Name: "普通用户连续发帖", Script: "scenarios/s06_normal_posting.js", Description: "中文动态写入吞吐、10% 幂等重放校验与 fanout 消化", DefaultRate: 10, DefaultDuration: 15},
	{ID: "S07", Name: "热门帖子集中点赞", Script: "scenarios/s07_hot_post_likes.js", Description: "单帖高并发点赞竞争与 like_deltas 合并一致性", DefaultRate: 20, DefaultDuration: 15},
	{ID: "S08", Name: "全业务中文混合读写", Script: "scenarios/s08_mixed_workload.js", Description: "85% 读 + 15% 写综合压测（关注流/热榜/私信/评论/点赞/发帖）", DefaultRate: 25, DefaultDuration: 20},
	{ID: "S09", Name: "推荐首页及已读上报", Script: "scenarios/s09_recommend_seen.js", Description: "抽样读取最新广场与近期热榜，验证 /me/seen 批量上报", DefaultRate: 15, DefaultDuration: 15},
	{ID: "S10", Name: "私信发送与未读查询", Script: "scenarios/s10_direct_messages.js", Description: "互关并发私信、幂等重放、非互关 403 限发与未读计数", DefaultRate: 15, DefaultDuration: 15},
}

func findScenario(id string) (Scenario, bool) {
	upper := strings.ToUpper(strings.TrimSpace(id))
	for _, s := range Scenarios {
		if s.ID == upper {
			return s, true
		}
	}
	return Scenario{}, false
}

// Task 记录一次 Seed 或 k6 后台执行任务的状态与日志。
type Task struct {
	ID         string     `json:"id"`
	Kind       string     `json:"kind"` // seed | bench
	Title      string     `json:"title"`
	Status     string     `json:"status"` // running | succeeded | failed | cancelled
	Actor      string     `json:"actor,omitempty"`
	StartedAt  time.Time  `json:"started_at"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
	ExitCode   int        `json:"exit_code"`
	Error      string     `json:"error,omitempty"`
	ReportID   string     `json:"report_id,omitempty"`

	Logs []string `json:"logs"`
}

func (t *Task) clone() *Task {
	if t == nil {
		return nil
	}
	cp := *t
	if t.FinishedAt != nil {
		fin := *t.FinishedAt
		cp.FinishedAt = &fin
	}
	cp.Logs = append([]string(nil), t.Logs...)
	return &cp
}

type Runner struct {
	cfg      Config
	targetDB string

	mu      sync.Mutex
	current *Task
	cancel  context.CancelFunc
	history []*Task
}

func NewRunner(cfg Config) *Runner {
	cfg.defaults()
	// 缺少独立凭据或出现非压测目标时，不允许启动任务。
	if benchdb.Validate(cfg.DatabaseURL, cfg.Marker) != nil || cfg.TargetBaseURL != "http://nginx:8080" || cfg.RedisURL != "redis://redis:6379/0" {
		cfg.Enabled = false
	}
	return &Runner{cfg: cfg, targetDB: "feed_bench"}
}

func (r *Runner) Router() http.Handler {
	g := gin.New()
	g.Use(gin.Recovery())
	g.GET("/healthz", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"ok": true})
	})

	authed := g.Group("", r.requireToken)
	authed.GET("/status", r.handleStatus)
	authed.POST("/seed/estimate", r.handleSeedEstimate)
	authed.POST("/seed/run", r.handleSeedRun)
	authed.GET("/bench/scenarios", r.handleScenarios)
	authed.POST("/bench/run", r.handleBenchRun)
	authed.POST("/tasks/cancel", r.handleCancel)
	authed.GET("/bench/reports", r.handleListReports)
	authed.GET("/bench/reports/:id", r.handleGetReport)
	return g
}

func (r *Runner) requireToken(c *gin.Context) {
	if r.cfg.Token == "" {
		httpx.Error(c, http.StatusServiceUnavailable, "ops runner token not configured")
		return
	}
	got := c.GetHeader("X-Ops-Token")
	if len(got) != len(r.cfg.Token) || subtle.ConstantTimeCompare([]byte(got), []byte(r.cfg.Token)) != 1 {
		httpx.Error(c, http.StatusUnauthorized, "unauthorized ops request")
		return
	}
	c.Next()
}

func (r *Runner) handleStatus(c *gin.Context) {
	r.mu.Lock()
	cur := r.current.clone()
	hist := make([]*Task, 0, len(r.history))
	for _, h := range r.history {
		cp := h.clone()
		cp.Logs = nil // 历史列表不重复传全量日志
		hist = append(hist, cp)
	}
	r.mu.Unlock()

	var latestSeed json.RawMessage
	if data, err := os.ReadFile(filepath.Join(r.cfg.SeedOutDir, "latest.json")); err == nil && json.Valid(data) {
		latestSeed = data
	}

	c.Header("Cache-Control", "private, no-store")
	httpx.JSON(c, http.StatusOK, gin.H{
		"enabled":         r.cfg.Enabled,
		"target_db":       r.targetDB,
		"target_label":    "隔离压测库 (feed_bench)",
		"target_base_url": r.cfg.TargetBaseURL,
		"limit_mode":      r.cfg.LimitMode,
		"big_threshold":   r.cfg.BigAccount,
		"current_task":    cur,
		"recent_tasks":    hist,
		"latest_seed":     latestSeed,
	})
}

type seedRequest struct {
	Scale        string `json:"scale"`
	Users        int    `json:"users"`
	Seed         uint64 `json:"seed"`
	BigThreshold int    `json:"big_threshold"`
	MediaImages  *int   `json:"media_images"`
	MediaVideos  *int   `json:"media_videos"`
	SkipRedis    bool   `json:"skip_redis"`
	Confirm      string `json:"confirm"`
}

func validateSeedRequest(in *seedRequest) ([]string, error) {
	scale := strings.ToLower(strings.TrimSpace(in.Scale))
	if scale != "" && scale != "small" && scale != "medium" && scale != "large" {
		return nil, errors.New("规模仅支持 small、medium、large 或留空自定义")
	}
	if in.Users != 0 && (in.Users < 1000 || in.Users > 100_000) {
		return nil, errors.New("用户数必须在 1000 到 100000 之间")
	}
	if scale == "" && in.Users == 0 {
		scale = "small"
	}
	if in.BigThreshold < 0 || in.BigThreshold > 50_000 {
		return nil, errors.New("大 V 阈值超出合理范围")
	}
	images := 6
	if in.MediaImages != nil {
		if *in.MediaImages < 0 || *in.MediaImages > 20 {
			return nil, errors.New("图片媒体贴数必须在 0 到 20 之间")
		}
		images = *in.MediaImages
	}
	videos := 0
	if in.MediaVideos != nil {
		if *in.MediaVideos < 0 || *in.MediaVideos > 10 {
			return nil, errors.New("视频媒体贴数必须在 0 到 10 之间")
		}
		videos = *in.MediaVideos
	}
	seedVal := in.Seed
	if seedVal == 0 {
		seedVal = 1
	}

	var args []string
	if scale != "" {
		args = append(args, "--scale="+scale)
	}
	if in.Users > 0 {
		args = append(args, fmt.Sprintf("--users=%d", in.Users))
	}
	args = append(args,
		fmt.Sprintf("--seed=%d", seedVal),
		fmt.Sprintf("--media-images=%d", images),
		fmt.Sprintf("--media-videos=%d", videos),
	)
	if in.BigThreshold > 0 {
		args = append(args, fmt.Sprintf("--big-threshold=%d", in.BigThreshold))
	}
	if in.SkipRedis {
		args = append(args, "--skip-redis")
	}
	return args, nil
}

func (r *Runner) handleSeedEstimate(c *gin.Context) {
	if !r.cfg.Enabled {
		httpx.Error(c, http.StatusForbidden, "ops tools disabled")
		return
	}
	var in seedRequest
	if err := httpx.Decode(c, &in); err != nil {
		httpx.Error(c, http.StatusBadRequest, "invalid seed parameters")
		return
	}
	// 网页执行器不能重启 API 和 Worker，造数与读写必须使用相同的大 V 阈值。
	in.BigThreshold = r.cfg.BigAccount
	args, err := validateSeedRequest(&in)
	if err != nil {
		httpx.Error(c, http.StatusBadRequest, err.Error())
		return
	}
	args = append(args, "--dry-run-json")
	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, r.cfg.SeedBin, args...)
	var out, errBuf bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errBuf
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(errBuf.String())
		if msg == "" {
			msg = err.Error()
		}
		httpx.Error(c, http.StatusBadRequest, msg)
		return
	}
	c.Data(http.StatusOK, "application/json; charset=utf-8", out.Bytes())
}

func (r *Runner) handleSeedRun(c *gin.Context) {
	if !r.cfg.Enabled {
		httpx.Error(c, http.StatusForbidden, "ops tools disabled")
		return
	}
	var in seedRequest
	if err := httpx.Decode(c, &in); err != nil {
		httpx.Error(c, http.StatusBadRequest, "invalid seed parameters")
		return
	}
	if strings.TrimSpace(in.Confirm) != r.targetDB {
		httpx.Error(c, http.StatusBadRequest, fmt.Sprintf("请输入目标数据库名 %s 以确认重置造数", r.targetDB))
		return
	}
	// 网页执行器不能重启 API 和 Worker，造数与读写必须使用相同的大 V 阈值。
	in.BigThreshold = r.cfg.BigAccount
	args, err := validateSeedRequest(&in)
	if err != nil {
		httpx.Error(c, http.StatusBadRequest, err.Error())
		return
	}
	actor := strings.TrimSpace(c.GetHeader("X-Admin-Handle"))
	title := fmt.Sprintf("Seed 造数（%s）", seedLabel(&in))
	task, taskCtx, err := r.startTask("seed", title, actor)
	if err != nil {
		httpx.Error(c, http.StatusConflict, err.Error())
		return
	}

	r.mu.Lock()
	snapshot := task.clone()
	r.mu.Unlock()
	go r.runSeedTask(taskCtx, task, args, actor)
	httpx.JSON(c, http.StatusAccepted, snapshot)
}

func seedLabel(in *seedRequest) string {
	if in.Users > 0 {
		return fmt.Sprintf("%d 用户", in.Users)
	}
	if s := strings.TrimSpace(in.Scale); s != "" {
		return s
	}
	return "small"
}

func (r *Runner) runSeedTask(ctx context.Context, task *Task, baseArgs []string, actor string) {
	if err := os.MkdirAll(r.cfg.SeedOutDir, 0o755); err != nil {
		r.finishTask(task, 1, fmt.Errorf("创建摘要目录失败: %w", err))
		return
	}
	if err := os.MkdirAll(r.cfg.LoadDir, 0o755); err != nil {
		r.finishTask(task, 1, fmt.Errorf("创建令牌目录失败: %w", err))
		return
	}

	summaryPath := filepath.Join(r.cfg.SeedOutDir, "latest.json")
	args := append([]string{
		"--reset=" + r.targetDB,
		"--summary-out=" + summaryPath,
	}, baseArgs...)

	r.appendLog(task, fmt.Sprintf(">>> 开始对目标库 [%s] 执行中文 Seed 造数（操作人 @%s）", r.targetDB, actor))
	env := os.Environ()
	code, err := r.execStream(ctx, task, r.cfg.SeedBin, args, env)
	if err != nil {
		r.finishTask(task, code, err)
		return
	}

	r.appendLog(task, ">>> 已清理旧数据集缓存")

	// 同步生成 k6 测试令牌
	r.appendLog(task, ">>> 正在签发 k6 压测短效令牌...")
	tokCode, tokErr := r.execStream(ctx, task, r.cfg.LoadTokensBin, nil, env)
	if tokErr != nil {
		r.finishTask(task, tokCode, fmt.Errorf("令牌签发失败: %w", tokErr))
		return
	} else {
		r.appendLog(task, ">>> 短效令牌已就绪，可直接前往 k6 压测页面运行场景")
	}
	r.finishTask(task, 0, nil)
}

func (r *Runner) handleScenarios(c *gin.Context) {
	httpx.JSON(c, http.StatusOK, gin.H{"scenarios": Scenarios})
}

type benchRequest struct {
	Scenario    string `json:"scenario"`
	Rate        int    `json:"rate"`
	WarmupSec   int    `json:"warmup_sec"`
	DurationSec int    `json:"duration_sec"`
	CacheMode   string `json:"cache_mode"`
}

func (r *Runner) handleBenchRun(c *gin.Context) {
	if !r.cfg.Enabled {
		httpx.Error(c, http.StatusForbidden, "ops tools disabled")
		return
	}
	var in benchRequest
	if err := httpx.Decode(c, &in); err != nil {
		httpx.Error(c, http.StatusBadRequest, "invalid bench parameters")
		return
	}
	sc, ok := findScenario(in.Scenario)
	if !ok {
		httpx.Error(c, http.StatusBadRequest, "未知压测场景，仅支持 S01 至 S10")
		return
	}
	if in.Rate == 0 {
		in.Rate = sc.DefaultRate
	}
	if in.Rate < 1 || in.Rate > 500 {
		httpx.Error(c, http.StatusBadRequest, "目标速率必须在 1 到 500 次迭代/秒之间")
		return
	}
	if in.WarmupSec < 0 || in.WarmupSec > 30 {
		httpx.Error(c, http.StatusBadRequest, "预热时长必须在 0 到 30 秒之间")
		return
	}
	if in.DurationSec == 0 {
		in.DurationSec = sc.DefaultDuration
	}
	if in.DurationSec < 5 || in.DurationSec > 120 {
		httpx.Error(c, http.StatusBadRequest, "稳态时长必须在 5 到 120 秒之间")
		return
	}
	cacheMode := strings.ToLower(strings.TrimSpace(in.CacheMode))
	if cacheMode == "" {
		cacheMode = "hot"
	}
	if cacheMode != "hot" && cacheMode != "cold" {
		httpx.Error(c, http.StatusBadRequest, "缓存模式仅支持 hot 或 cold")
		return
	}

	if sc.ID == "S04" && cacheMode == "cold" && in.WarmupSec != 0 {
		httpx.Error(c, http.StatusBadRequest, "S04 冷启动不能预热同一批探针账号")
		return
	}

	actor := strings.TrimSpace(c.GetHeader("X-Admin-Handle"))
	title := fmt.Sprintf("%s %s（%d iter/s · %ds）", sc.ID, sc.Name, in.Rate, in.DurationSec)
	task, taskCtx, err := r.startTask("bench", title, actor)
	if err != nil {
		httpx.Error(c, http.StatusConflict, err.Error())
		return
	}

	r.mu.Lock()
	snapshot := task.clone()
	r.mu.Unlock()
	go r.runBenchTask(taskCtx, task, sc, in, cacheMode)
	httpx.JSON(c, http.StatusAccepted, snapshot)
}

func (r *Runner) runBenchTask(ctx context.Context, task *Task, sc Scenario, in benchRequest, cacheMode string) {
	if err := os.MkdirAll(r.cfg.LoadDir, 0o755); err != nil {
		r.finishTask(task, 1, err)
		return
	}
	resultsSubdir := "ops"
	outDir := filepath.Join(r.cfg.ResultsDir, resultsSubdir)
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		r.finishTask(task, 1, err)
		return
	}

	raw, err := os.ReadFile(filepath.Join(r.cfg.SeedOutDir, "latest.json"))
	var meta struct {
		BigThreshold int `json:"big_threshold"`
	}
	if err != nil || json.Unmarshal(raw, &meta) != nil || meta.BigThreshold != r.cfg.BigAccount {
		r.finishTask(task, 1, errors.New("尚未造数或大 V 阈值已变化，请先在 Seed 页面生成匹配的数据"))
		return
	}
	env := os.Environ()
	r.appendLog(task, ">>> 正在为目标库签发压测短效令牌...")
	if code, err := r.execStream(ctx, task, r.cfg.LoadTokensBin, nil, env); err != nil {
		r.finishTask(task, code, fmt.Errorf("令牌签发失败（请确认已先执行 Seed 造数）: %w", err))
		return
	}

	if sc.ID == "S05" || sc.ID == "S06" {
		r.appendLog(task, ">>> 正在从目标库查询大 V 粉丝与普通作者分组...")
		if err := r.writeRolesJSON(ctx); err != nil {
			r.finishTask(task, 1, fmt.Errorf("准备角色分组失败: %w", err))
			return
		}
	}

	if (sc.ID == "S02" || (sc.ID == "S04" && cacheMode == "cold")) && r.cfg.RedisURL != "" {
		r.appendLog(task, ">>> 正在清理时间线与作者缓存以执行冷启动压测...")
		if err := flushTimelineCache(ctx, r.cfg.RedisURL); err != nil {
			r.finishTask(task, 1, fmt.Errorf("清理冷缓存失败: %w", err))
			return
		}
	}

	runID := fmt.Sprintf("%s-r%d-%d", strings.ToLower(sc.ID), in.Rate, task.StartedAt.UnixNano())
	scriptPath := filepath.Join(r.cfg.ScriptsDir, sc.Script)
	k6Env := []string{
		"BASE_URL=" + r.cfg.TargetBaseURL,
		"RUN_ID=" + runID,
		"BENCH_LIMIT_MODE=" + r.cfg.LimitMode,
		"BENCH_RESULTS_SUBDIR=" + resultsSubdir,
		"BENCH_RATE=" + strconv.Itoa(in.Rate),
		fmt.Sprintf("BENCH_WARMUP=%ds", in.WarmupSec),
		fmt.Sprintf("BENCH_DURATION=%ds", in.DurationSec),
		"BENCH_CACHE_MODE=" + cacheMode,
		"K6_NO_USAGE_REPORT=true",
	}

	r.appendLog(task, fmt.Sprintf(">>> 启动 k6 压测：%s %s（目标 %s，速率 %d iter/s，预热 %ds，稳态 %ds）",
		sc.ID, sc.Name, r.cfg.TargetBaseURL, in.Rate, in.WarmupSec, in.DurationSec))
	code, err := r.execStream(ctx, task, r.cfg.K6Bin, []string{"run", "-q", scriptPath}, k6Env)

	reportJSON := filepath.Join(outDir, runID+".json")
	rawReport, readErr := os.ReadFile(reportJSON)
	if summary, ok := parseReportSummary(runID, resultsSubdir, rawReport); readErr == nil && ok {
		r.mu.Lock()
		task.ReportID = runID
		r.mu.Unlock()
		if err == nil && !summary.passed() {
			r.finishTask(task, 1, errors.New("稳态没有成功请求，或存在超时、服务端错误或业务校验失败，请查看报告"))
			return
		}
	} else if err == nil {
		r.finishTask(task, 1, errors.New("k6 未生成可读取的报告"))
		return
	}
	r.finishTask(task, code, err)
}

func (r *Runner) writeRolesJSON(ctx context.Context) error {
	db, pool, err := postgres.Connect(ctx, r.cfg.DatabaseURL, 0)
	if err != nil {
		return err
	}
	defer pool.Close()
	if err := benchdb.Verify(db.WithContext(ctx), r.cfg.Marker); err != nil {
		return err
	}

	var payload []byte
	err = db.WithContext(ctx).Raw(`
		select json_build_object(
			'fans', coalesce((select json_agg(follower_id order by follower_id) from follows where followee_id=1), '[]'::json),
			'authors', coalesce((select json_agg(id order by id) from users where followers_count < ? and handle ~ '^user[0-9]+$'
				and id <= coalesce((select max(id)-6 from users where handle ~ '^user[0-9]+$'), 0)), '[]'::json)
		)::text`, r.cfg.BigAccount).Row().Scan(&payload)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(r.cfg.LoadDir, "roles.json"), payload, 0o600)
}

func flushTimelineCache(ctx context.Context, redisURL string) error {
	rdb, err := redisx.Connect(ctx, redisURL)
	if err != nil {
		return err
	}
	defer rdb.Close()
	for _, pattern := range []string{"timeline:*", "author:posts:*"} {
		iter := rdb.Scan(ctx, 0, pattern, 200).Iterator()
		var batch []string
		for iter.Next(ctx) {
			batch = append(batch, iter.Val())
			if len(batch) >= 100 {
				if err := rdb.Unlink(ctx, batch...).Err(); err != nil {
					return err
				}
				batch = batch[:0]
			}
		}
		if err := iter.Err(); err != nil {
			return err
		}
		if len(batch) > 0 {
			if err := rdb.Unlink(ctx, batch...).Err(); err != nil {
				return err
			}
		}
	}
	return nil
}

func (r *Runner) handleCancel(c *gin.Context) {
	var in struct {
		TaskID string `json:"task_id"`
	}
	if err := httpx.Decode(c, &in); err != nil || in.TaskID == "" {
		httpx.Error(c, http.StatusBadRequest, "请指定要中止的任务")
		return
	}
	// 列表轮询与点击之间可能已经换了一轮任务，只中止管理员看到的那一轮。
	r.mu.Lock()
	cur := r.current
	if cur == nil || cur.ID != in.TaskID || cur.Status != "running" || r.cancel == nil {
		r.mu.Unlock()
		httpx.Error(c, http.StatusConflict, "任务已结束或已切换，请刷新状态")
		return
	}
	r.cancel()
	r.mu.Unlock()
	c.Status(http.StatusNoContent)
}

type ReportSummary struct {
	ID               string   `json:"id"`
	Mode             string   `json:"mode"`
	Scenario         string   `json:"scenario"`
	Title            string   `json:"title"`
	Timestamp        string   `json:"timestamp"`
	Scale            string   `json:"scale"`
	TargetRate       float64  `json:"target_rate"`
	Requests         int64    `json:"requests"`
	SuccessRequests  int64    `json:"success_requests"`
	ValidationFailed int64    `json:"validation_failed"`
	Timeouts         int64    `json:"timeouts"`
	SuccessRPS       float64  `json:"success_rps"`
	SuccessRatePct   float64  `json:"success_rate_pct"`
	P50Ms            *float64 `json:"p50_ms"`
	P95Ms            *float64 `json:"p95_ms"`
	P99Ms            *float64 `json:"p99_ms"`
	RateLimited      int64    `json:"rate_limited"`
	ServerErrors     int64    `json:"server_errors"`
}

// 限流场景允许部分 429，但至少要有一次业务成功。进程正常退出不代表断言通过。
func (s ReportSummary) passed() bool {
	return s.SuccessRequests > 0 && s.ValidationFailed == 0 && s.ServerErrors == 0 && s.Timeouts == 0
}

func (r *Runner) handleListReports(c *gin.Context) {
	subdirs := []string{"ops", "protected", "capacity"}
	var reports []ReportSummary
	for _, sub := range subdirs {
		dir := filepath.Join(r.cfg.ResultsDir, sub)
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
				continue
			}
			id := strings.TrimSuffix(entry.Name(), ".json")
			if !validReportID.MatchString(id) {
				continue
			}
			raw, err := os.ReadFile(filepath.Join(dir, entry.Name()))
			if err != nil {
				continue
			}
			summary, ok := parseReportSummary(id, sub, raw)
			if ok {
				reports = append(reports, summary)
			}
		}
	}
	sort.Slice(reports, func(i, j int) bool {
		return reports[i].Timestamp > reports[j].Timestamp
	})
	if reports == nil {
		reports = []ReportSummary{}
	}
	c.Header("Cache-Control", "private, no-store")
	httpx.JSON(c, http.StatusOK, gin.H{"reports": reports})
}

func parseReportSummary(id, mode string, raw []byte) (ReportSummary, bool) {
	// 对应 deploy/bench/lib/summary.js 的 reportJSON，checks 是比例，逐项断言在 check_details。
	var doc struct {
		Scenario  string `json:"scenario_id"`
		Title     string `json:"scenario_name"`
		Timestamp string `json:"time"`
		LimitMode string `json:"limit_mode"`
		Dataset   struct {
			Scale string `json:"scale"`
		} `json:"dataset"`
		Config struct {
			Rate float64 `json:"rate"`
		} `json:"config"`
		Requests        int64   `json:"requests"`
		SuccessRequests int64   `json:"success_requests"`
		SuccessRPS      float64 `json:"success_rps"`
		SuccessRatePct  float64 `json:"business_success_rate"`
		Errors          struct {
			ValidationFailed int64 `json:"validation_failed"`
			Timeouts         int64 `json:"timeouts"`
			RateLimited      int64 `json:"rate_limited"`
			ServerErrors     int64 `json:"server_errors"`
		} `json:"errors"`
		MS struct {
			P50 *float64 `json:"med"`
			P95 *float64 `json:"p(95)"`
			P99 *float64 `json:"p(99)"`
		} `json:"ms"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil || doc.Scenario == "" {
		return ReportSummary{}, false
	}
	if doc.LimitMode != "" {
		mode = doc.LimitMode
	}
	return ReportSummary{
		ID:               id,
		Mode:             mode,
		Scenario:         doc.Scenario,
		Title:            doc.Title,
		Timestamp:        doc.Timestamp,
		Scale:            doc.Dataset.Scale,
		TargetRate:       doc.Config.Rate,
		Requests:         doc.Requests,
		SuccessRequests:  doc.SuccessRequests,
		ValidationFailed: doc.Errors.ValidationFailed,
		Timeouts:         doc.Errors.Timeouts,
		SuccessRPS:       doc.SuccessRPS,
		SuccessRatePct:   doc.SuccessRatePct,
		P50Ms:            doc.MS.P50,
		P95Ms:            doc.MS.P95,
		P99Ms:            doc.MS.P99,
		RateLimited:      doc.Errors.RateLimited,
		ServerErrors:     doc.Errors.ServerErrors,
	}, true
}

func (r *Runner) handleGetReport(c *gin.Context) {
	id := c.Param("id")
	if !validReportID.MatchString(id) {
		httpx.Error(c, http.StatusBadRequest, "invalid report id")
		return
	}
	for _, sub := range []string{"ops", "protected", "capacity"} {
		jsonPath := filepath.Join(r.cfg.ResultsDir, sub, id+".json")
		rawJSON, err := os.ReadFile(jsonPath)
		if err != nil {
			continue
		}
		summary, ok := parseReportSummary(id, sub, rawJSON)
		if !ok {
			continue
		}
		mdBytes, _ := os.ReadFile(filepath.Join(r.cfg.ResultsDir, sub, id+".md"))
		c.Header("Cache-Control", "private, no-store")
		httpx.JSON(c, http.StatusOK, gin.H{
			"id":       id,
			"mode":     summary.Mode,
			"data":     json.RawMessage(rawJSON),
			"markdown": string(mdBytes),
		})
		return
	}
	httpx.Error(c, http.StatusNotFound, "report not found")
}

func (r *Runner) startTask(kind, title, actor string) (*Task, context.Context, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.current != nil && r.current.Status == "running" {
		return nil, nil, fmt.Errorf("已有任务正在运行：%s，请等待完成或先中止", r.current.Title)
	}
	ctx, cancel := context.WithCancel(context.Background())
	task := &Task{
		ID:        fmt.Sprintf("%s-%d", kind, time.Now().UTC().UnixNano()),
		Kind:      kind,
		Title:     title,
		Status:    "running",
		Actor:     actor,
		StartedAt: time.Now().UTC(),
		Logs:      []string{},
	}
	r.current = task
	r.cancel = cancel
	return task, ctx, nil
}

func (r *Runner) appendLog(task *Task, line string) {
	if len(line) > maxLineBytes {
		end := maxLineBytes
		for end > 0 && !utf8.RuneStart(line[end]) {
			end--
		}
		line = line[:end] + "…"
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	task.Logs = append(task.Logs, line)
	if len(task.Logs) > maxLogLines {
		task.Logs = task.Logs[len(task.Logs)-maxLogLines:]
	}
}

func (r *Runner) finishTask(task *Task, code int, err error) {
	now := time.Now().UTC()
	r.mu.Lock()
	defer r.mu.Unlock()
	task.FinishedAt = &now
	task.ExitCode = code
	if err != nil {
		if errors.Is(err, context.Canceled) {
			task.Status = "cancelled"
			task.Error = "任务已中止"
		} else {
			task.Status = "failed"
			task.Error = err.Error()
		}
	} else {
		task.Status = "succeeded"
	}
	if r.cancel != nil {
		r.cancel()
	}
	r.cancel = nil
	r.history = append([]*Task{task.clone()}, r.history...)
	if len(r.history) > maxHistorySize {
		r.history = r.history[:maxHistorySize]
	}
	slog.Info("ops task finished", "task_id", task.ID, "kind", task.Kind, "status", task.Status, "actor", task.Actor, "exit_code", code)
}

func (r *Runner) execStream(ctx context.Context, task *Task, bin string, args, env []string) (int, error) {
	cmd := exec.CommandContext(ctx, bin, args...)
	configureCmd(cmd)
	cmd.Env = env
	out, err := cmd.StdoutPipe()
	if err != nil {
		return 1, err
	}
	cmd.Stderr = cmd.Stdout
	if err := cmd.Start(); err != nil {
		return 1, err
	}

	// 截断展示内容后仍须排空长行，否则子进程会阻塞在写管道，任务无法结束。
	reader := bufio.NewReaderSize(out, maxLineBytes+1)
	var continued bool
	for {
		part, more, readErr := reader.ReadLine()
		if readErr != nil {
			break
		}
		if !continued {
			r.appendLog(task, string(part))
		}
		continued = more
	}
	waitErr := cmd.Wait()
	if waitErr != nil {
		if ctx.Err() != nil {
			return -1, ctx.Err()
		}
		var exitErr *exec.ExitError
		if errors.As(waitErr, &exitErr) {
			return exitErr.ExitCode(), waitErr
		}
		return 1, waitErr
	}
	return 0, nil
}
