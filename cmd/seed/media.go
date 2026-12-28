package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/fwy-dev/WispFeed/internal/media"
	"github.com/fwy-dev/WispFeed/internal/platform/objectstore"
	"github.com/fwy-dev/WispFeed/internal/platform/replica"
	"github.com/fwy-dev/WispFeed/internal/posts"
	"gorm.io/gorm"
)

// seedRealMedia 通过项目真实的 media.Service.Upload、posts.Service.Create 和 media.VideoHandler
// 流程生成少量真实图片与视频动态，同时保证在无 MinIO 环境下安全跳过。
func seedRealMedia(ctx context.Context, db *gorm.DB, opts Options, corpus *Corpus) (MediaSummary, error) {
	if opts.MediaImages == 0 && opts.MediaVideos == 0 {
		return MediaSummary{Enabled: false, SkippedReason: "媒体数量配置为 0"}, nil
	}
	if os.Getenv("MINIO_ENDPOINT") == "" {
		return MediaSummary{Enabled: false, SkippedReason: "MINIO_ENDPOINT 未配置"}, nil
	}
	store, err := objectstore.FromEnv()
	if err != nil {
		return MediaSummary{}, fmt.Errorf("configure seed MinIO: %w", err)
	}

	mediaRepo := media.NewRepository(db)
	mediaSvc := media.NewService(mediaRepo, store)
	postSvc := posts.NewService(posts.NewRepository(db, replica.New(db, nil, nil)))
	videoHandler := media.VideoHandler(mediaRepo, store, time.Minute)

	start := time.Now()
	summary := MediaSummary{Enabled: true}

	// 1) 通过真实上传接口创建图片动态（交替使用 JPEG / PNG，前 2 条带双图附件，其余单图）。
	for i := 0; i < opts.MediaImages; i++ {
		authorID := int64(1 + (i % 10))
		attachmentsPerPost := 1
		if i < 2 {
			attachmentsPerPost = 2
		}
		mediaIDs := make([]int64, 0, attachmentsPerPost)
		for j := 0; j < attachmentsPerPost; j++ {
			usePNG := (i+j)%2 == 1
			data, err := renderCampusImage(i*10+j, usePNG)
			if err != nil {
				return MediaSummary{}, fmt.Errorf("render image %d-%d: %w", i, j, err)
			}
			up, err := mediaSvc.Upload(ctx, authorID, bytes.NewReader(data), int64(len(data)))
			if err != nil {
				return MediaSummary{}, fmt.Errorf("upload seed image %d-%d: %w", i, j, err)
			}
			mediaIDs = append(mediaIDs, up.MediaID)
			summary.TotalMediaRows++
		}
		caption := corpus.MediaCaption(false, i)
		if _, err := postSvc.Create(ctx, authorID, caption, mediaIDs...); err != nil {
			return MediaSummary{}, fmt.Errorf("create seed image post %d: %w", i, err)
		}
		summary.ImagePosts++
	}

	// 2) 通过真实上传与转封装流程创建短视频动态（需本机存在 ffmpeg）。
	if opts.MediaVideos > 0 {
		if _, err := exec.LookPath("ffmpeg"); err != nil {
			summary.SkippedReason = "未检测到 ffmpeg，已跳过视频上传"
		} else {
			for i := 0; i < opts.MediaVideos; i++ {
				authorID := int64(1 + (i % 5))
				mp4Bytes, err := generateShortVideo(ctx, i)
				if err != nil {
					return MediaSummary{}, fmt.Errorf("generate seed video %d: %w", i, err)
				}
				up, err := mediaSvc.Upload(ctx, authorID, bytes.NewReader(mp4Bytes), int64(len(mp4Bytes)))
				if err != nil {
					return MediaSummary{}, fmt.Errorf("upload seed video %d: %w", i, err)
				}
				summary.TotalMediaRows++
				caption := corpus.MediaCaption(true, i)
				if _, err := postSvc.Create(ctx, authorID, caption, up.MediaID); err != nil {
					return MediaSummary{}, fmt.Errorf("create seed video post %d: %w", i, err)
				}
				summary.VideoPosts++

				// 同步执行真实的视频封面抽帧与 faststart 处理，使 /explore/videos 立即可播。
				payload, _ := json.Marshal(map[string]int64{"media_id": up.MediaID})
				if err := videoHandler(ctx, payload); err != nil {
					return MediaSummary{}, fmt.Errorf("process seed video %d: %w", up.MediaID, err)
				}
				summary.ProcessedVideo++
			}
		}
	}

	fmt.Printf("%-14s %9d posts %5.1fs (images=%d, videos=%d, media=%d)\n",
		"post_media", summary.ImagePosts+summary.VideoPosts, time.Since(start).Seconds(),
		summary.ImagePosts, summary.VideoPosts, summary.TotalMediaRows)
	return summary, nil
}

// renderCampusImage 确定性绘制晚霞/光影风格测试图片，完全满足 JPEG/PNG 魔数与尺寸解码校验。
func renderCampusImage(variant int, asPNG bool) ([]byte, error) {
	const w, h = 640, 420
	img := image.NewRGBA(image.Rect(0, 0, w, h))

	palettes := [][2][3]float64{
		{{36, 48, 94}, {244, 134, 88}},   // 操场晚霞
		{{22, 74, 118}, {148, 212, 228}}, // 海边晴空
		{{44, 82, 62}, {198, 224, 152}},  // 初夏林荫
		{{26, 30, 56}, {108, 126, 188}},  // 蓝调时刻
		{{82, 48, 72}, {238, 174, 120}},  // 走廊光影
		{{30, 52, 74}, {214, 166, 98}},   // 雨后路灯
	}
	pal := palettes[variant%len(palettes)]
	sunX := float64(w) * (0.28 + 0.12*float64(variant%4))
	sunY := float64(h) * (0.42 + 0.08*float64(variant%3))

	for y := 0; y < h; y++ {
		t := float64(y) / float64(h-1)
		baseR := pal[0][0]*(1-t) + pal[1][0]*t
		baseG := pal[0][1]*(1-t) + pal[1][1]*t
		baseB := pal[0][2]*(1-t) + pal[1][2]*t
		for x := 0; x < w; x++ {
			dx := float64(x) - sunX
			dy := float64(y) - sunY
			dist := math.Hypot(dx, dy)
			glow := math.Exp(-dist / 120.0)
			r := clampByte(baseR + 75*glow)
			g := clampByte(baseG + 58*glow)
			b := clampByte(baseB + 32*glow)
			// 底部剪影地平线
			horizon := int(float64(h)*0.78 + 14*math.Sin(float64(x)/55.0+float64(variant)))
			if y > horizon {
				r, g, b = r/4, g/4, b/3
			}
			img.SetRGBA(x, y, color.RGBA{R: r, G: g, B: b, A: 255})
		}
	}

	var buf bytes.Buffer
	if asPNG {
		if err := png.Encode(&buf, img); err != nil {
			return nil, err
		}
	} else {
		if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 82}); err != nil {
			return nil, err
		}
	}
	return buf.Bytes(), nil
}

func clampByte(v float64) uint8 {
	if v < 0 {
		return 0
	}
	if v > 255 {
		return 255
	}
	return uint8(v)
}

// generateShortVideo 调用本机 ffmpeg 生成一段 2 秒竖屏 H.264 MP4 短视频（不带 faststart，便于验证 VideoHandler 封装）。
func generateShortVideo(ctx context.Context, variant int) ([]byte, error) {
	dir, err := os.MkdirTemp("", "seed-video-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)

	outPath := filepath.Join(dir, "clip.mp4")
	colors := []string{"0x2a4d69", "0x8b4513", "0x2e5e4e", "0x4b3f72"}
	bg := colors[variant%len(colors)]
	// 使用 testsrc2 / color 混合生成带时间变化的 360x640 竖屏短视频（2 秒 15fps）。
	srcFilter := fmt.Sprintf("testsrc2=size=360x640:rate=15:duration=2,hue=h=%d:s=1.1", (variant*65)%360)
	cmd := exec.CommandContext(ctx, "ffmpeg",
		"-nostdin", "-y", "-v", "error",
		"-f", "lavfi", "-i", srcFilter,
		"-f", "lavfi", "-i", fmt.Sprintf("color=c=%s:s=360x640:r=15:d=2", bg),
		"-filter_complex", "[0:v][1:v]blend=all_expr='A*0.65+B*0.35'",
		"-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p",
		outPath,
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		return nil, fmt.Errorf("ffmpeg generate mp4: %w (%s)", err, string(out))
	}
	return os.ReadFile(outPath)
}
