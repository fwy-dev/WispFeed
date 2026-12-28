package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/fwy-dev/WispFeed/internal/jobs"
	"github.com/fwy-dev/WispFeed/internal/likes"
	"github.com/fwy-dev/WispFeed/internal/live"
	"github.com/fwy-dev/WispFeed/internal/media"
	"github.com/fwy-dev/WispFeed/internal/notify"
	"github.com/fwy-dev/WispFeed/internal/platform/health"
	"github.com/fwy-dev/WispFeed/internal/platform/metrics"
	"github.com/fwy-dev/WispFeed/internal/platform/mq"
	"github.com/fwy-dev/WispFeed/internal/platform/objectstore"
	"github.com/fwy-dev/WispFeed/internal/platform/postgres"
	"github.com/fwy-dev/WispFeed/internal/platform/redisx"
	"github.com/fwy-dev/WispFeed/internal/posts"
	"github.com/fwy-dev/WispFeed/internal/timeline"
)

func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, nil)))
	private := cmp.Or(os.Getenv("PRIVATE_ADDR"), ":9101")
	if len(os.Args) > 1 && os.Args[1] == "ready" {
		if err := health.Probe(private); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if err := run(private); err != nil {
		slog.Error("worker stopped", "error", err)
		os.Exit(1)
	}
}

func run(private string) error {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	url := os.Getenv("DATABASE_URL")
	if url == "" {
		return errors.New("DATABASE_URL is not set")
	}
	workers, err := strconv.Atoi(cmp.Or(os.Getenv("WORKERS"), "4"))
	if err != nil || workers < 1 {
		return fmt.Errorf("WORKERS: %q is not a number of workers", os.Getenv("WORKERS"))
	}
	// 四个消费者各自会持有一条去重事务连接；另给处理器和维护任务留出连接。
	poolMin := workers + 2
	if os.Getenv("RABBITMQ_URL") != "" {
		poolMin += 4
	}
	db, pool, err := postgres.Connect(ctx, url, poolMin)
	if err != nil {
		return fmt.Errorf("connect to postgres: %w", err)
	}
	defer pool.Close()
	reg := metrics.New()
	metrics.Pool(reg, pool)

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
	timelines.RegisterMetrics(reg)
	metrics.Counter(reg, "feed_live_publish_errors_total", "Live Redis Pub/Sub publish failures.", live.PublishErrors)
	timeout, err := time.ParseDuration(cmp.Or(os.Getenv("JOB_TIMEOUT"), "1m"))
	if err != nil {
		return fmt.Errorf("JOB_TIMEOUT: %w", err)
	}
	grace, err := time.ParseDuration(cmp.Or(os.Getenv("JOB_GRACE"), "20s"))
	if err != nil {
		return fmt.Errorf("JOB_GRACE: %w", err)
	}

	var storage media.Storage
	if os.Getenv("MINIO_ENDPOINT") != "" {
		storage, err = objectstore.FromEnv()
		if err != nil {
			return fmt.Errorf("configure storage: %w", err)
		}
	}
	w := jobs.NewWorker(db)
	entityCache := posts.NewEntityCache(rdb)
	uploads := media.NewRepository(db).WithInvalidator(entityCache.InvalidatePost)
	w.Handle(media.ProcessVideo, media.VideoHandler(uploads, storage, timeout))
	w.Handle(media.RemoveObjects, media.RemovalHandler(storage, timeout))
	if storage != nil {
		ttl, err := time.ParseDuration(cmp.Or(os.Getenv("MEDIA_DRAFT_TTL"), "24h"))
		if err != nil || ttl < 10*time.Minute {
			return errors.New("MEDIA_DRAFT_TTL must be at least 10m")
		}
		go uploads.Sweep(ctx, ttl, storage)
	}
	w.Ended = metrics.Jobs(reg)
	w.Handle(timeline.FanOut, timelines.RunFanOut)
	notifications := notify.NewService(notify.NewRepository(db, rdb))
	w.Handle(notify.Like, notifications.RunLike)
	w.Handle(notify.Comment, notifications.RunComment)
	w.Handle(notify.Follow, notifications.RunFollow)
	likeService := likes.NewService(likes.NewRepositoryWithInvalidator(db, entityCache.InvalidatePost))
	likeService.RegisterMetrics(reg)
	go likeService.FoldEvery(ctx, time.Second)
	hl := health.New(pool.PingContext)
	go func() {
		if err := metrics.Serve(ctx, private, reg, hl.Routes); err != nil {
			slog.Error("the private port is closed", "error", err)
			stop()
		}
	}()
	slog.Info("working", "workers", workers, "connections", pool.Stats().MaxOpenConnections, "private", private)
	if mqURL := os.Getenv("RABBITMQ_URL"); mqURL != "" {
		broker, err := mq.Connect(mqURL)
		if err != nil {
			slog.Warn("rabbitmq unavailable on startup, falling back to local jobs worker", "error", err)
			w.Run(ctx, workers, time.Second, timeout, grace)
		} else {
			defer broker.Close()
			broker.RegisterMetrics(reg)
			broker.RegisterQueueBacklog(reg,
				"feed.fanout.q", "notify.like.q", "notify.comment.q", "notify.follow.q", mq.DeadQueue)
			routed := map[string]string{
				timeline.FanOut: "feed.fanout",
				notify.Like:     "notify.like",
				notify.Comment:  "notify.comment",
				notify.Follow:   "notify.follow",
			}
			consumers := []struct {
				queue, routingKey string
				handler           jobs.Handler
			}{
				{"feed.fanout.q", "feed.fanout", timelines.RunFanOut},
				{"notify.like.q", "notify.like", notifications.RunLike},
				{"notify.comment.q", "notify.comment", notifications.RunComment},
				{"notify.follow.q", "notify.follow", notifications.RunFollow},
			}
			for _, c := range consumers {
				c := c
				go broker.Consume(ctx, mq.ConsumerConfig{
					Queue:      c.queue,
					RoutingKey: c.routingKey,
					Prefetch:   workers * 2,
				}, jobs.IdempotentConsumer(db, c.queue, c.handler))
			}
			relay := jobs.NewRelay(w, broker, routed)
			relay.RegisterMetrics(reg)
			slog.Info("outbox relay enabled with rabbitmq and dlx")
			relay.Run(ctx, workers, time.Second, timeout, grace)
		}
	} else {
		w.Run(ctx, workers, time.Second, timeout, grace)
	}
	slog.Info("shutting down")
	return nil
}
