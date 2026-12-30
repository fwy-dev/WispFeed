package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// ScalePreset 定义小/中/大三级数据规模预设。
type ScalePreset struct {
	Name         string
	Users        int
	BigThreshold int
	Purpose      string
}

var scalePresets = map[string]ScalePreset{
	"small": {
		Name:         "small",
		Users:        1_000,
		BigThreshold: 80,
		Purpose:      "验证环境和业务正确性",
	},
	"medium": {
		Name:         "medium",
		Users:        10_000,
		BigThreshold: 200,
		Purpose:      "日常基准和优化对比",
	},
	"large": {
		Name:         "large",
		Users:        100_000,
		BigThreshold: 1_000,
		Purpose:      "最终规模验证",
	},
}

// probeCelebrityCounts 是专门构造的 6 个大 V 查询路径测试用户关注的大 V 数量。
var probeCelebrityCounts = []int{0, 1, 4, 16, 64, 65}

// Options 描述一次造数任务的全部可复现参数。
type Options struct {
	Scale        string
	Users        int
	Seed         uint64
	Reset        string
	Check        bool
	BigThreshold int
	MediaImages  int
	MediaVideos  int
	SkipRedis    bool
	DryRun       bool
	SummaryOut   string
	AnchorTime   time.Time
}

// DefaultAnchorTime 固定业务时间戳基准，确保同一随机种子产出完全一致的时间分布。
var DefaultAnchorTime = time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

func defaultBigThreshold(users int) int {
	switch {
	case users >= 100_000:
		return 1_000
	case users >= 10_000:
		return 200
	default:
		return 80
	}
}

func resolveOptions(scale string, users, usersFlagSet int, seed uint64, reset string, check bool, bigThreshold int, mediaImages, mediaVideos int, skipRedis, dryRun bool, summaryOut string) (Options, error) {
	scale = strings.ToLower(strings.TrimSpace(scale))
	opts := Options{
		Scale:       scale,
		Users:       users,
		Seed:        seed,
		Reset:       reset,
		Check:       check,
		MediaImages: mediaImages,
		MediaVideos: mediaVideos,
		SkipRedis:   skipRedis,
		DryRun:      dryRun,
		SummaryOut:  strings.TrimSpace(summaryOut),
		AnchorTime:  DefaultAnchorTime,
	}
	if scale != "" {
		preset, ok := scalePresets[scale]
		if !ok {
			return Options{}, fmt.Errorf("invalid --scale %q: want small, medium, or large", scale)
		}
		if usersFlagSet == 0 {
			opts.Users = preset.Users
		}
		if bigThreshold <= 0 {
			opts.BigThreshold = preset.BigThreshold
		} else {
			opts.BigThreshold = bigThreshold
		}
	} else {
		if opts.Users <= 0 {
			opts.Users = 1000
		}
		if bigThreshold <= 0 {
			opts.BigThreshold = defaultBigThreshold(opts.Users)
		} else {
			opts.BigThreshold = bigThreshold
		}
		switch opts.Users {
		case 1_000:
			opts.Scale = "small"
		case 10_000:
			opts.Scale = "medium"
		case 100_000:
			opts.Scale = "large"
		default:
			opts.Scale = "custom"
		}
	}
	if opts.Users < 1000 || opts.Users > 100_000 {
		return Options{}, errors.New("压测账号数必须在 1000 到 100000 之间")
	}
	if opts.BigThreshold < 2 {
		return Options{}, errors.New("--big-threshold must be at least 2")
	}
	maxPossibleFollowers := opts.Users - len(probeCelebrityCounts) - 10
	if opts.BigThreshold > maxPossibleFollowers {
		return Options{}, fmt.Errorf("--big-threshold %d exceeds max feasible followers %d for %d users",
			opts.BigThreshold, maxPossibleFollowers, opts.Users)
	}
	if opts.MediaImages < 0 || opts.MediaVideos < 0 {
		return Options{}, errors.New("--media-images and --media-videos must be non-negative")
	}
	return opts, nil
}

// ProbeUserSummary 记录大 V 查询路径测试用户的精确关系配置。
type ProbeUserSummary struct {
	UserID            int64  `json:"user_id"`
	Handle            string `json:"handle"`
	TargetCelebrities int    `json:"target_celebrities"`
	ActualCelebrities int    `json:"actual_celebrities"`
	NormalFollowees   int    `json:"normal_followees"`
	TotalFollowees    int    `json:"total_followees"`
}

// NotificationSummary 统计各类及已读/未读通知数量。
type NotificationSummary struct {
	Total       int64            `json:"total"`
	Unread      int64            `json:"unread"`
	Read        int64            `json:"read"`
	LikeActors  int64            `json:"like_actors"`
	ByKind      map[string]int64 `json:"by_kind"`
	MaxUnread   int64            `json:"max_unread_single_user"`
	Over99Users int64            `json:"users_with_over_99_unread"`
}

// DirectMessageSummary 统计互关会话与陌生人消息。
type DirectMessageSummary struct {
	Total            int64 `json:"total"`
	MutualMessages   int64 `json:"mutual_messages"`
	MutualThreads    int64 `json:"mutual_threads"`
	StrangerMessages int64 `json:"stranger_messages"`
	StrangerThreads  int64 `json:"stranger_threads"`
	UnreadMessages   int64 `json:"unread_messages"`
	ReadMessages     int64 `json:"read_messages"`
}

// MediaSummary 记录通过真实上传流程创建的图片与视频贴。
type MediaSummary struct {
	Enabled        bool   `json:"enabled"`
	SkippedReason  string `json:"skipped_reason,omitempty"`
	ImagePosts     int    `json:"image_posts"`
	VideoPosts     int    `json:"video_posts"`
	ProcessedVideo int    `json:"processed_video"`
	TotalMediaRows int    `json:"total_media_rows"`
}

// RedisSummary 记录写入 Redis 的已读帖子与近期热榜数据。
type RedisSummary struct {
	Enabled       bool   `json:"enabled"`
	SkippedReason string `json:"skipped_reason,omitempty"`
	SeenUsers     int    `json:"seen_users"`
	SeenEntries   int64  `json:"seen_entries"`
	HotPosts      int    `json:"hot_posts"`
}

// StorageSummary 记录数据库表体积与进程内存峰值。
type StorageSummary struct {
	DatabaseBytes int64            `json:"database_bytes"`
	TableBytes    map[string]int64 `json:"table_bytes"`
	GoAllocPeakMB float64          `json:"go_alloc_peak_mb"`
}

// Summary 汇总单次造数的完整可复现指标。
type Summary struct {
	UsersFile        int64                `json:"users_filenode"`
	Scale            string               `json:"scale"`
	Seed             uint64               `json:"seed"`
	Users            int                  `json:"users"`
	BigThreshold     int                  `json:"big_threshold"`
	CelebritiesCount int                  `json:"celebrities_count"`
	ActiveUsersCount int                  `json:"active_users_count"`
	NormalUsersCount int                  `json:"normal_users_count"`
	Follows          int64                `json:"follows"`
	BasePosts        int64                `json:"base_posts"`
	TotalPosts       int64                `json:"total_posts"`
	Likes            int64                `json:"likes"`
	HotPostsCount    int                  `json:"hot_posts_count"`
	TopPostLikes     int                  `json:"top_post_likes"`
	Comments         int64                `json:"comments"`
	RootComments     int64                `json:"root_comments"`
	ReplyComments    int64                `json:"reply_comments"`
	MentionComments  int64                `json:"mention_comments"`
	Notifications    NotificationSummary  `json:"notifications"`
	DirectMessages   DirectMessageSummary `json:"direct_messages"`
	Media            MediaSummary         `json:"media"`
	Redis            RedisSummary         `json:"redis"`
	PostText         TextDistribution     `json:"post_text"`
	ProbeUsers       []ProbeUserSummary   `json:"probe_users"`
	Storage          StorageSummary       `json:"storage"`
	ElapsedSeconds   float64              `json:"elapsed_seconds"`
	AnchorTime       time.Time            `json:"anchor_time"`
}

// Estimate 在实际写入前估算指定规模的行数、磁盘空间、内存需求与耗时。
type Estimate struct {
	Scale          string  `json:"scale"`
	Users          int     `json:"users"`
	BigThreshold   int     `json:"big_threshold"`
	Follows        int64   `json:"follows"`
	Posts          int64   `json:"posts"`
	Likes          int64   `json:"likes"`
	Comments       int64   `json:"comments"`
	Notifications  int64   `json:"notifications"`
	DirectMessages int64   `json:"direct_messages"`
	EstDiskMB      float64 `json:"est_disk_mb"`
	EstRAMMB       float64 `json:"est_ram_mb"`
	EstDurationSec float64 `json:"est_duration_sec"`
}

func estimateResources(opts Options) Estimate {
	u := int64(opts.Users)
	follows := u * 47 // 均值 10 + 190/5 = 48，加少量大 V/互关/探针边
	posts := u * 20
	likes := u * 3
	comments := u
	notifs := (u * 82) / 100
	dms := u / 4

	// 按 PostgreSQL 17 实测单行开销（含表、B-Tree 索引与中文 UTF-8 正文）校准估算。
	bytes := int64(8*1024*1024) + // 系统目录基础开销
		u*600 + follows*131 + posts*432 + likes*102 + comments*294 + notifs*380 + dms*420
	diskMB := float64(bytes) / (1024 * 1024)
	// Go 进程采用流式分批写入，内存仅随少量元数据线性增长。
	ramMB := 18.0 + float64(u)*0.0014
	// 按 WSL Docker PostgreSQL 实测综合吞吐（含 unnest 写入、计数回填与 VACUUM ANALYZE）估算。
	totalRows := u + follows + posts + likes + comments + notifs + dms
	estSec := float64(totalRows)/82_000.0 + 1.5
	return Estimate{
		Scale:          opts.Scale,
		Users:          opts.Users,
		BigThreshold:   opts.BigThreshold,
		Follows:        follows,
		Posts:          posts,
		Likes:          likes,
		Comments:       comments,
		Notifications:  notifs,
		DirectMessages: dms,
		EstDiskMB:      diskMB,
		EstRAMMB:       ramMB,
		EstDurationSec: estSec,
	}
}

func printEstimate(w io.Writer, est Estimate) {
	fmt.Fprintf(w, "=== 造数规模预估 (%s) ===\n", est.Scale)
	fmt.Fprintf(w, "用户数: %d | 帖子数: %d | 大 V 阈值 (BIG_ACCOUNT): %d\n", est.Users, est.Posts, est.BigThreshold)
	fmt.Fprintf(w, "预计行数: follows≈%d, likes≈%d, comments≈%d, notifications≈%d, direct_messages≈%d\n",
		est.Follows, est.Likes, est.Comments, est.Notifications, est.DirectMessages)
	fmt.Fprintf(w, "预计占用: PostgreSQL 磁盘≈%.1f MiB (含索引) | Go 进程峰值内存≈%.1f MiB | 预计耗时≈%.1fs\n",
		est.EstDiskMB, est.EstRAMMB, est.EstDurationSec)
}

func printSummary(w io.Writer, s *Summary) {
	fmt.Fprintln(w, "\n=== 中文 Seed 数据摘要 ===")
	fmt.Fprintf(w, "规模: %s | 种子: %d | 耗时: %.2fs | 基准时间: %s\n",
		s.Scale, s.Seed, s.ElapsedSeconds, s.AnchorTime.Format(time.RFC3339))
	fmt.Fprintf(w, "用户分布: 共 %d (大 V[>=%d粉]: %d, 活跃: %d, 普通: %d, 路径测试: %d)\n",
		s.Users, s.BigThreshold, s.CelebritiesCount, s.ActiveUsersCount, s.NormalUsersCount, len(s.ProbeUsers))
	fmt.Fprintf(w, "业务总量: follows=%d | posts=%d (基础 %d + 媒体 %d) | likes=%d (最高单帖 %d 赞) | comments=%d (根 %d / 回复 %d / 含@提及 %d)\n",
		s.Follows, s.TotalPosts, s.BasePosts, s.TotalPosts-s.BasePosts, s.Likes, s.TopPostLikes,
		s.Comments, s.RootComments, s.ReplyComments, s.MentionComments)
	fmt.Fprintf(w, "通知统计: 共 %d (已读 %d / 未读 %d, 点赞去重 %d, 单人最高未读 %d, 99+未读账号 %d) | 分类: like=%d comment=%d reply=%d mention=%d follow=%d\n",
		s.Notifications.Total, s.Notifications.Read, s.Notifications.Unread, s.Notifications.LikeActors,
		s.Notifications.MaxUnread, s.Notifications.Over99Users,
		s.Notifications.ByKind["like"], s.Notifications.ByKind["comment"],
		s.Notifications.ByKind["reply"], s.Notifications.ByKind["mention"], s.Notifications.ByKind["follow"])
	fmt.Fprintf(w, "私信统计: 共 %d (互关 %d 条/%d 会话, 陌生人 %d 条/%d 会话, 已读 %d / 未读 %d)\n",
		s.DirectMessages.Total, s.DirectMessages.MutualMessages, s.DirectMessages.MutualThreads,
		s.DirectMessages.StrangerMessages, s.DirectMessages.StrangerThreads,
		s.DirectMessages.ReadMessages, s.DirectMessages.UnreadMessages)

	pt := s.PostText
	fmt.Fprintf(w, "正文长度 (char_length): min=%d avg=%.1f p50=%d p90=%d p95=%d p99=%d max=%d\n",
		pt.RunesMin, pt.RunesAvg, pt.RunesP50, pt.RunesP90, pt.RunesP95, pt.RunesP99, pt.RunesMax)
	fmt.Fprintf(w, "UTF-8 字节 (octet_length): min=%d avg=%.1f p50=%d p90=%d p95=%d p99=%d max=%d | 平均 %.2f 字节/字 | 总正文 %.2f MiB\n",
		pt.BytesMin, pt.BytesAvg, pt.BytesP50, pt.BytesP90, pt.BytesP95, pt.BytesP99, pt.BytesMax,
		pt.BytesPerRuneAvg, float64(pt.TotalUTF8Bytes)/(1024*1024))
	fmt.Fprintf(w, "帖子主题: daily=%d tech=%d campus=%d photo=%d | 长度档位: short=%d medium=%d long=%d\n",
		pt.ByTopic[TopicDaily], pt.ByTopic[TopicTech], pt.ByTopic[TopicCampus], pt.ByTopic[TopicPhoto],
		pt.ByLength[LenShort], pt.ByLength[LenMedium], pt.ByLength[LenLong])

	if s.Redis.Enabled {
		fmt.Fprintf(w, "Redis 数据: 已读帖子账号=%d (共 %d 条记录) | 近期热榜帖子=%d\n",
			s.Redis.SeenUsers, s.Redis.SeenEntries, s.Redis.HotPosts)
	} else {
		fmt.Fprintf(w, "Redis 数据: 跳过 (%s)\n", s.Redis.SkippedReason)
	}
	if s.Media.Enabled {
		fmt.Fprintf(w, "真实媒体上传: 图片贴=%d 视频贴=%d (已完成封面/快启处理=%d) 附件记录=%d\n",
			s.Media.ImagePosts, s.Media.VideoPosts, s.Media.ProcessedVideo, s.Media.TotalMediaRows)
	} else {
		fmt.Fprintf(w, "真实媒体上传: 跳过 (%s)\n", s.Media.SkippedReason)
	}

	fmt.Fprintf(w, "大 V 路径测试账号 (BIG_ACCOUNT=%d):\n", s.BigThreshold)
	for _, p := range s.ProbeUsers {
		fmt.Fprintf(w, "  %-10s (id=%-7d): 关注大 V=%2d (目标 %2d) | 关注普通作者=%2d | 总关注=%2d\n",
			p.Handle, p.UserID, p.ActualCelebrities, p.TargetCelebrities, p.NormalFollowees, p.TotalFollowees)
	}
	if s.Storage.DatabaseBytes > 0 {
		fmt.Fprintf(w, "资源占用: 数据库总计 %.2f MiB | Go 进程峰值内存 %.1f MiB\n",
			float64(s.Storage.DatabaseBytes)/(1024*1024), s.Storage.GoAllocPeakMB)
	}
}

func writeSummaryJSON(path string, s *Summary) error {
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	// 同目录原子替换，状态轮询不会读到写了一半的 JSON。
	file, err := os.CreateTemp(filepath.Dir(path), ".seed-*.json")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if _, err := file.Write(append(data, '\n')); err != nil {
		file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}
