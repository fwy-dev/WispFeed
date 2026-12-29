// cmd/ops 运行仅内部网络可达的受控运维执行器，为管理后台提供 Seed 造数与 k6 压测执行能力。
package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"github.com/fwy-dev/WispFeed/internal/ops"
	"github.com/fwy-dev/WispFeed/internal/platform/benchdb"
	"github.com/gin-gonic/gin"
)

func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, nil)))
	addr := cmp.Or(os.Getenv("OPS_ADDR"), ":9095")
	if len(os.Args) > 1 && os.Args[1] == "ready" {
		if err := probeHealth(addr); err != nil {
			fmt.Fprintln(os.Stderr, "ops not ready:", err)
			os.Exit(1)
		}
		return
	}
	if err := run(addr); err != nil {
		slog.Error("ops stopped", "error", err)
		os.Exit(1)
	}
}

func probeHealth(addr string) error {
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		return err
	}
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get("http://127.0.0.1:" + port + "/healthz")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("status %d", resp.StatusCode)
	}
	return nil
}

func ensureDir(path string) error {
	if target, err := os.Readlink(path); err == nil {
		if !filepath.IsAbs(target) {
			target = filepath.Join(filepath.Dir(path), target)
		}
		return os.MkdirAll(target, 0o755)
	}
	return os.MkdirAll(path, 0o755)
}

func run(addr string) error {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if os.Getenv(gin.EnvGinMode) == "" {
		gin.SetMode(gin.ReleaseMode)
	}
	big, _ := strconv.Atoi(cmp.Or(os.Getenv("BIG_ACCOUNT"), "1000"))
	cfg := ops.Config{
		Enabled:       os.Getenv("OPS_TOOLS_ENABLED") == "true",
		Marker:        os.Getenv("BENCH_MARKER"),
		DatabaseURL:   os.Getenv("DATABASE_URL"),
		RedisURL:      os.Getenv("REDIS_URL"),
		TargetBaseURL: cmp.Or(os.Getenv("OPS_TARGET_BASE_URL"), "http://nginx:8080"),
		Token:         os.Getenv("OPS_RUNNER_TOKEN"),
		SeedBin:       cmp.Or(os.Getenv("OPS_SEED_BIN"), "/seed"),
		LoadTokensBin: cmp.Or(os.Getenv("OPS_LOADTOKENS_BIN"), "/loadtokens"),
		K6Bin:         cmp.Or(os.Getenv("OPS_K6_BIN"), "/usr/bin/k6"),
		ScriptsDir:    cmp.Or(os.Getenv("OPS_SCRIPTS_DIR"), "/scripts"),
		LoadDir:       cmp.Or(os.Getenv("OPS_LOAD_DIR"), "/load"),
		SeedOutDir:    cmp.Or(os.Getenv("OPS_SEED_OUT_DIR"), "/seed-out"),
		ResultsDir:    cmp.Or(os.Getenv("OPS_RESULTS_DIR"), "/results"),
		LimitMode:     cmp.Or(os.Getenv("OPS_LIMIT_MODE"), "protected"),
		BigAccount:    big,
	}
	if cfg.Token == "" {
		return errors.New("OPS_RUNNER_TOKEN is required")
	}
	for _, dir := range []string{cfg.LoadDir, cfg.SeedOutDir, cfg.ResultsDir, filepath.Join(cfg.ResultsDir, "ops")} {
		if err := ensureDir(dir); err != nil {
			return fmt.Errorf("prepare %s: %w", dir, err)
		}
	}

	if cfg.Enabled {
		// 先用原有的只读校验确认连接命中隔离主库，再对管理 API 宣告就绪。
		probeCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		if err := exec.CommandContext(probeCtx, cfg.SeedBin, "--check").Run(); err != nil {
			return errors.New("无法确认 feed_bench 主库身份或环境标记，拒绝启动执行器")
		}
		if err := benchdb.ValidateMinIO(os.Getenv("MINIO_ENDPOINT"), os.Getenv("MINIO_BUCKET")); err != nil {
			return err
		}
		if os.Getenv("JWT_SECRET") == "" || os.Getenv("SEED_PASSWORD") == "" {
			return errors.New("缺少压测凭据")
		}
	}
	runner := ops.NewRunner(cfg)
	srv := &http.Server{
		Addr:              addr,
		Handler:           runner.Router(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       time.Minute,
	}
	errc := make(chan error, 1)
	go func() { errc <- srv.ListenAndServe() }()
	slog.Info("ops listening", "addr", addr, "enabled", cfg.Enabled, "target", cfg.TargetBaseURL)

	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
		stop()
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return srv.Shutdown(shutdownCtx)
}
