package media

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/fwy-dev/WispFeed/internal/jobs"
	"github.com/fwy-dev/WispFeed/internal/posts"
)

const ProcessVideo = "video.process"

type videoArgs struct {
	MediaID int64 `json:"media_id"`
}

type VideoRepository interface {
	Stage(context.Context, string) error
	Video(context.Context, int64) (*posts.PostMedia, error)
	SaveVariant(context.Context, *posts.PostMedia, Variant, string, int64) (bool, error)
}

// 在上传请求外处理视频，为下载、上传和超时回收留出余量
func VideoHandler(repo VideoRepository, store Storage, lease time.Duration) jobs.Handler {
	return func(parent context.Context, payload []byte) error {
		var args videoArgs
		if err := json.Unmarshal(payload, &args); err != nil {
			return err
		}
		if args.MediaID <= 0 {
			return errors.New("missing video id")
		}
		ctx, cancel := context.WithTimeout(parent, lease-lease/5)
		defer cancel()
		m, err := repo.Video(ctx, args.MediaID)
		if err != nil || m == nil || (m.CoverKey != nil && m.PlaybackKey != nil) {
			return err
		}
		if store == nil {
			return ErrUnavailable
		}
		dir, err := os.MkdirTemp("", "feed-video-*")
		if err != nil {
			return err
		}
		defer os.RemoveAll(dir)
		fast, err := downloadVideo(ctx, store, m, filepath.Join(dir, "source.mp4"))
		if err != nil {
			return fmt.Errorf("download video: %w", err)
		}

		// 封面单独提交，重新封装失败后重试可跳过已完成步骤
		if m.CoverKey == nil {
			if err := ffmpeg(ctx, dir, "-map", "0:V:0", "-frames:v", "1", "-vf",
				"scale='min(640,iw)':'min(640,ih)':force_original_aspect_ratio=decrease,thumbnail=12",
				"-threads", "1", "-q:v", "3", "-update", "1", "cover.jpg"); err != nil {
				return fmt.Errorf("extract cover: %w", err)
			}
			if err := saveFile(ctx, repo, store, m, Cover, filepath.Join(dir, "cover.jpg")); err != nil {
				return err
			}
		}
		if fast || m.PlaybackKey != nil {
			return nil
		}
		if err := ffmpeg(ctx, dir, "-map", "0", "-c", "copy", "-movflags", "+faststart",
			"-fs", strconv.Itoa(VideoLimit+1), "playback.mp4"); err != nil {
			return fmt.Errorf("fast start: %w", err)
		}
		return saveFile(ctx, repo, store, m, Playback, filepath.Join(dir, "playback.mp4"))
	}
}

func downloadVideo(ctx context.Context, store Storage, m *posts.PostMedia, name string) (bool, error) {
	if m.SizeBytes <= 0 || m.SizeBytes > VideoLimit {
		return false, ErrInvalid
	}
	src, err := store.Open(ctx, m.ObjectKey)
	if err != nil {
		return false, err
	}
	defer src.Close()
	f, err := os.Create(name)
	if err != nil {
		return false, err
	}
	defer f.Close()
	n, err := io.Copy(f, io.LimitReader(src, m.SizeBytes+1))
	if err != nil {
		return false, err
	}
	valid, fast := videoLayout(f, n)
	if n != m.SizeBytes || !valid {
		return false, ErrInvalid
	}
	return fast, nil
}

// 固定本地文件名和解复用器，禁用外部轨道、网络协议和凭据继承
func ffmpeg(ctx context.Context, dir string, output ...string) error {
	args := []string{"-nostdin", "-v", "error", "-xerror", "-filter_threads", "1",
		"-protocol_whitelist", "file", "-f", "mov", "-enable_drefs", "0", "-max_pixels", "16777216",
		"-threads", "1", "-i", "source.mp4"}
	cmd := exec.CommandContext(ctx, "ffmpeg", append(args, output...)...)
	cmd.Dir = dir
	cmd.Env = []string{"LANG=C"}
	_, err := cmd.Output()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) && len(exit.Stderr) > 0 {
		return fmt.Errorf("%w: %.300q", err, strings.ToValidUTF8(string(exit.Stderr), "?"))
	}
	return err
}

func saveFile(ctx context.Context, repo VideoRepository, store Storage, m *posts.PostMedia, variant Variant, name string) error {
	f, err := os.Open(name)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	size := info.Size()
	mime, ext := "video/mp4", ".mp4"
	if variant == Playback {
		// 输出达到上限时 FFmpeg 仍可能正常退出
		if size > VideoLimit {
			return ErrTooLarge
		}
		if valid, fast := videoLayout(f, size); !valid || !fast {
			return errors.New("missing front-loaded video index")
		}
	} else {
		cover, err := inspect(f, size)
		if err != nil || cover.mime != "image/jpeg" {
			return errors.New("invalid JPEG cover")
		}
		mime, ext = cover.mime, cover.ext
	}

	// 每次尝试使用独立对象键，竞争失败只清理自己的文件
	key := fmt.Sprintf("derived/%d/%s%s", m.ID, rand.Text(), ext)
	if err := repo.Stage(ctx, key); err != nil {
		return err
	}
	if err := store.Put(ctx, key, f, size, mime); err != nil {
		return err
	}
	saved, err := repo.SaveVariant(ctx, m, variant, key, size)
	if err != nil {
		// 提交结果不确定时保留可能已被引用的文件
		return err
	}
	if !saved {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		if err := store.Remove(cleanup, key); err != nil {
			slog.Warn("unused video file needs cleanup", "media_id", m.ID, "error", err)
		}
	}
	return nil
}
