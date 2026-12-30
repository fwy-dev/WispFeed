package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/fwy-dev/WispFeed/internal/api"
	"github.com/fwy-dev/WispFeed/internal/auth"
	"github.com/fwy-dev/WispFeed/internal/live"
	"github.com/fwy-dev/WispFeed/internal/platform/health"
	"github.com/fwy-dev/WispFeed/internal/platform/metrics"
	"github.com/fwy-dev/WispFeed/internal/platform/objectstore"
	"github.com/fwy-dev/WispFeed/internal/platform/postgres"
	"github.com/fwy-dev/WispFeed/internal/platform/redisx"
	"github.com/fwy-dev/WispFeed/internal/platform/replica"
	"github.com/fwy-dev/WispFeed/internal/ratelimit"
	"github.com/fwy-dev/WispFeed/internal/timeline"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
)

func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, nil)))
	private := cmp.Or(os.Getenv("PRIVATE_ADDR"), ":9081")
	if len(os.Args) > 1 && os.Args[1] == "ready" {
		if err := health.Probe(private); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if err := run(private); err != nil {
		slog.Error("feed stopped", "error", err)
		os.Exit(1)
	}
}

func run(private string) error {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	tokens, err := auth.NewTokens(os.Getenv("JWT_SECRET"))
	if err != nil {
		return err
	}
	url := os.Getenv("DATABASE_URL")
	if url == "" {
		return errors.New("DATABASE_URL is not set")
	}
	addr := cmp.Or(os.Getenv("ADDR"), ":8081")

	db, pool, err := postgres.Connect(ctx, url, 0)
	if err != nil {
		return fmt.Errorf("connect to postgres: %w", err)
	}
	defer pool.Close()
	if err := postgres.Migrate(url); err != nil {
		return fmt.Errorf("migrate: %w", err)
	}
	hl := health.New(pool.PingContext)
	reg := metrics.New()
	metrics.Pool(reg, pool)
	reg.MustRegister(metrics.NewQueue(db))

	rdb, err := redisx.Connect(ctx, os.Getenv("REDIS_URL"))
	if err != nil {
		return fmt.Errorf("connect to redis: %w", err)
	}
	defer rdb.Close()
	metrics.Redis(reg, rdb)
	big, err := strconv.Atoi(cmp.Or(os.Getenv("BIG_ACCOUNT"), "1000"))
	if err != nil {
		return fmt.Errorf("BIG_ACCOUNT: %w", err)
	}
	timelines := timeline.New(db, rdb, big)

	// 允许短暂延迟的查询优先发给副本，并同步导出副本连接池指标
	var spare *gorm.DB
	if url := os.Getenv("REPLICA_URL"); url != "" {
		readDB, readPool, err := postgres.Connect(ctx, url, 0)
		if err != nil {
			return fmt.Errorf("connect to the replica: %w", err)
		}
		defer readPool.Close()
		metrics.PoolWithRole(reg, readPool, "replica")
		spare = readDB
	}
	reads := replica.New(db, spare, rdb)
	go reads.Watch(ctx)

	trusted, err := proxies()
	if err != nil {
		return err
	}

	perIP, err := limiter(rdb, "ip", 100, 3000)
	if err != nil {
		return err
	}
	perGrafana, err := limiter(rdb, "grafana", 250, 3000)
	if err != nil {
		return err
	}
	perAuth, err := limiter(rdb, "auth", 10, 30)
	if err != nil {
		return err
	}
	perUser, err := limiter(rdb, "user", 20, 60)
	if err != nil {
		return err
	}
	const away = "1 while this limit is counted in this server's memory, because Redis is away."
	metrics.Gauge(reg, "feed_ratelimit_fallback", away, perIP.Away, "limit", "ip")
	metrics.Gauge(reg, "feed_ratelimit_fallback", away, perGrafana.Away, "limit", "grafana")
	metrics.Gauge(reg, "feed_ratelimit_fallback", away, perUser.Away, "limit", "user")

	hub := live.NewHub()
	go hub.Subscribe(ctx, rdb)
	metrics.Gauge(reg, "feed_live_streams", "Streams that are open on this server.", hub.Open)
	metrics.Counter(reg, "feed_live_dropped_total", "Streams we let go of.", hub.Dropped)
	metrics.Counter(reg, "feed_live_publish_errors_total", "Live Redis Pub/Sub publish failures.", live.PublishErrors)

	if os.Getenv(gin.EnvGinMode) == "" {
		gin.SetMode(gin.ReleaseMode) // 调试模式以外使用 JSON 日志
	}
	public := api.Config{
		Tokens: tokens,
		DB:     db, Redis: rdb, Timelines: timelines, Reads: reads, Hub: hub,
		PerGrafana: perGrafana, PerAuth: perAuth, PerIP: perIP, PerUser: perUser, Trusted: trusted, Registry: reg,
		PrometheusURL: os.Getenv("PROMETHEUS_URL"),
		OpsURL:        os.Getenv("OPS_RUNNER_URL"),
		OpsToken:      os.Getenv("OPS_RUNNER_TOKEN"),
		GrafanaPath:   os.Getenv("GRAFANA_EMBED_PATH"),
	}
	if os.Getenv("MINIO_ENDPOINT") != "" {
		storage, err := objectstore.FromEnv()
		if err != nil {
			return fmt.Errorf("configure storage: %w", err)
		}
		public.Storage = storage
	}
	srv := &http.Server{
		Addr:              addr,
		Handler:           public.Router(ctx),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       time.Minute,
	}
	errc := make(chan error, 2)
	go func() { errc <- srv.ListenAndServe() }()
	// 关闭期间保留管理端口，让就绪检查返回失败
	life, end := context.WithCancel(context.Background())
	defer end()
	go func() {
		if err := metrics.Serve(life, private, reg, hl.Routes); err != nil {
			errc <- err
		}
	}()
	slog.Info("listening", "addr", addr, "private", private)

	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
		stop()
	}
	slog.Info("shutting down")
	hl.Leave()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return srv.Shutdown(shutdownCtx)
}

// 从环境变量读取突发容量和每分钟配额，缺省时使用默认值
func limiter(rdb *redis.Client, name string, burst, perMinute int) (*ratelimit.Fallback, error) {
	var err error
	if burst, err = setting(strings.ToUpper(name)+"_BURST", burst); err != nil {
		return nil, err
	}
	if perMinute, err = setting(strings.ToUpper(name)+"_PER_MINUTE", perMinute); err != nil {
		return nil, err
	}
	shared := ratelimit.NewShared(rdb, name, burst, perMinute)
	return ratelimit.NewFallback(shared, ratelimit.New(name, burst, perMinute)), nil
}

// 读取正整数配置，未设置时采用默认值
func setting(env string, def int) (int, error) {
	n, err := strconv.Atoi(cmp.Or(os.Getenv(env), strconv.Itoa(def)))
	if err != nil || n < 1 {
		return 0, fmt.Errorf("%s: %q is not a positive number", env, os.Getenv(env))
	}
	return n, nil
}

// 按网段解析 TRUSTED_PROXIES 中的可信代理
func proxies() (ratelimit.Proxies, error) {
	var ps ratelimit.Proxies
	for s := range strings.SplitSeq(os.Getenv("TRUSTED_PROXIES"), ",") {
		if s = strings.TrimSpace(s); s == "" {
			continue
		}
		p, err := netip.ParsePrefix(s)
		if err != nil {
			return nil, fmt.Errorf("TRUSTED_PROXIES: %w", err)
		}
		ps = append(ps, p)
	}
	return ps, nil
}
