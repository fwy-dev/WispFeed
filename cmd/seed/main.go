// 按固定参数在隔离压测主库生成可复现的中文社区数据，写入前核验压测主库身份。
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"runtime"
	"time"

	"github.com/fwy-dev/WispFeed/internal/auth"
	"github.com/fwy-dev/WispFeed/internal/platform/benchdb"
	"github.com/fwy-dev/WispFeed/internal/platform/postgres"
	"github.com/fwy-dev/WispFeed/internal/platform/redisx"
	"gorm.io/gorm"
)

func main() {
	scale := flag.String("scale", "", "预设规模：small (1000)、medium (10000)、large (100000)")
	users := flag.Int("users", 1000, "压测账号数，范围 1000 到 100000（显式指定时覆盖 --scale）")
	seed := flag.Uint64("seed", 1, "生成可复现中文数据集的随机种子")
	reset := flag.String("reset", "", "明确指定 feed_bench 才允许重置")
	check := flag.Bool("check", false, "只读检查压测主库身份")
	bigThreshold := flag.Int("big-threshold", 0, "大 V 粉丝数阈值（默认按规模自动适配：80/200/1000）")
	mediaImages := flag.Int("media-images", 6, "配置 MINIO_ENDPOINT 时通过真实上传流程生成的图片贴数")
	mediaVideos := flag.Int("media-videos", 2, "配置 MINIO_ENDPOINT 且存在 ffmpeg 时通过真实上传流程生成的视频贴数")
	skipRedis := flag.Bool("skip-redis", false, "跳过向 Redis 写入已读帖子记录与近期热榜")
	dryRun := flag.Bool("dry-run", false, "仅估算行数、磁盘、内存与耗时，不连接数据库")
	dryRunJSON := flag.Bool("dry-run-json", false, "输出 JSON 预估，不连接数据库")
	summaryOut := flag.String("summary-out", "", "可选：导出 JSON 摘要报告的路径")
	flag.Parse()

	usersFlagSet := 0
	flag.Visit(func(f *flag.Flag) {
		if f.Name == "users" {
			usersFlagSet = 1
		}
	})

	opts, err := resolveOptions(*scale, *users, usersFlagSet, *seed, *reset, *check, *bigThreshold, *mediaImages, *mediaVideos, *skipRedis, *dryRun, *summaryOut)
	if err != nil {
		fmt.Fprintln(os.Stderr, "seed:", err)
		os.Exit(1)
	}
	if *dryRunJSON {
		if err := json.NewEncoder(os.Stdout).Encode(estimateResources(opts)); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if opts.DryRun {
		printEstimate(os.Stdout, estimateResources(opts))
		return
	}
	summary, err := runWithOptions(context.Background(), opts)
	if err != nil {
		fmt.Fprintln(os.Stderr, "seed:", err)
		os.Exit(1)
	}
	if opts.Check || summary == nil {
		return
	}
	printSummary(os.Stdout, summary)
	if opts.SummaryOut != "" {
		if err := writeSummaryJSON(opts.SummaryOut, summary); err != nil {
			fmt.Fprintln(os.Stderr, "seed summary:", err)
			os.Exit(1)
		}
		fmt.Printf("摘要已写入 %s\n", opts.SummaryOut)
	}
}

// run 保留简洁签名，供安全护栏单元测试直接调用。
func run(ctx context.Context, users int, seed uint64, reset string, check bool) error {
	opts, err := resolveOptions("", users, 1, seed, reset, check, 0, 6, 2, false, false, "")
	if err != nil {
		return err
	}
	_, err = runWithOptions(ctx, opts)
	return err
}

func runWithOptions(ctx context.Context, opts Options) (*Summary, error) {
	if !opts.Check && opts.Reset != "feed_bench" {
		return nil, errors.New("未明确确认重置 feed_bench，拒绝造数")
	}
	if opts.Users < 1000 || opts.Users > 100_000 {
		return nil, errors.New("压测账号数必须在 1000 到 100000 之间")
	}
	url, marker := os.Getenv("DATABASE_URL"), os.Getenv("BENCH_MARKER")
	if err := benchdb.Validate(url, marker); err != nil {
		return nil, err
	}
	if !opts.Check {
		if !opts.SkipRedis {
			if err := benchdb.ValidateRedis(os.Getenv("REDIS_URL")); err != nil {
				return nil, err
			}
		}
		if opts.MediaImages > 0 || opts.MediaVideos > 0 {
			if err := benchdb.ValidateMinIO(os.Getenv("MINIO_ENDPOINT"), os.Getenv("MINIO_BUCKET")); err != nil {
				return nil, err
			}
		}
	}
	// 只有 API 负责迁移，造数工具不会创建、迁移或认领目标库。
	db, pool, err := postgres.Connect(ctx, url, 0)
	if err != nil {
		return nil, fmt.Errorf("connect to postgres: %w", err)
	}
	defer pool.Close()
	db = db.WithContext(ctx)
	if opts.Check {
		return nil, benchdb.Verify(db, marker)
	}

	totalStart := time.Now()
	printEstimate(os.Stdout, estimateResources(opts))

	hash, err := auth.HashPassword(os.Getenv("SEED_PASSWORD"))
	if err != nil {
		return nil, fmt.Errorf("SEED_PASSWORD: %w", err)
	}

	var res *seedResult
	// 固定同一条连接，保证事务、真实媒体落库与 VACUUM 也只在已核验的主库执行。
	err = db.Connection(func(conn *gorm.DB) error {
		if err := conn.Transaction(func(tx *gorm.DB) error {
			if err := benchdb.Verify(tx, marker); err != nil {
				return err
			}
			var txErr error
			res, txErr = seedDatabase(tx, opts, hash)
			return txErr
		}); err != nil {
			return err
		}

		// 可选：在同一条已核验连接上，通过真实上传流程补充少量图片和视频贴。
		mediaCorpus := newCorpus(opts.Seed + 99)
		mediaSummary, err := seedRealMedia(ctx, conn, opts, mediaCorpus)
		if err != nil {
			return err
		}
		res.summary.Media = mediaSummary
		res.summary.TotalPosts = res.summary.BasePosts + int64(mediaSummary.ImagePosts+mediaSummary.VideoPosts)

		// 可选：向隔离 Redis 写入已读帖子记录与近期热榜桶。
		redisURL := os.Getenv("REDIS_URL")
		if !opts.SkipRedis && redisURL != "" {
			rdb, err := redisx.Connect(ctx, redisURL)
			if err != nil {
				return fmt.Errorf("connect to redis: %w", err)
			}
			defer rdb.Close()
			redisSummary, err := seedRedis(ctx, rdb, opts, res, time.Now())
			if err != nil {
				return err
			}
			res.summary.Redis = redisSummary
		} else {
			reason := "REDIS_URL 未配置"
			if opts.SkipRedis {
				reason = "已指定 --skip-redis"
			}
			res.summary.Redis = RedisSummary{Enabled: false, SkippedReason: reason}
		}

		// VACUUM 必须在事务外执行，确保统计信息最新且查询计划准确。
		vacStart := time.Now()
		if err := conn.Exec("vacuum analyze").Error; err != nil {
			return err
		}
		fmt.Printf("%-14s %9s       %5.1fs\n", "vacuum", "analyze", time.Since(vacStart).Seconds())

		storage, err := queryStorageStats(conn)
		if err != nil {
			return fmt.Errorf("query storage stats: %w", err)
		}
		var ms runtime.MemStats
		runtime.ReadMemStats(&ms)
		storage.GoAllocPeakMB = float64(ms.HeapSys) / (1024 * 1024)
		res.summary.Storage = storage
		res.summary.ElapsedSeconds = time.Since(totalStart).Seconds()
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &res.summary, nil
}
