// media 包处理单文件上传，允许先上传再发帖
package media

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"path"
	"time"

	"github.com/fwy-dev/WispFeed/internal/posts"
)

const (
	ImageLimit = 10 << 20
	VideoLimit = 100 << 20
)

var (
	ErrTooLarge    = errors.New("maximum size is 10 MiB for images and 100 MiB for videos")
	ErrInvalid     = errors.New("expected a JPEG, PNG, GIF or MP4 video")
	ErrNotFound    = errors.New("no such media")
	ErrUnavailable = errors.New("media storage unavailable")
)

type Variant int

const (
	Original Variant = iota
	Cover
	Playback
)

type Repository interface {
	Discard(ctx context.Context, user, id int64) error
	PublishedKey(ctx context.Context, id int64, variant Variant) (string, error)
	Reserve(context.Context, *posts.PostMedia) error
	Finish(context.Context, int64, posts.MediaStatus) error
}

type Storage interface {
	Open(ctx context.Context, key string) (io.ReadSeekCloser, error)
	Put(ctx context.Context, key string, src io.Reader, size int64, contentType string) error
	Remove(ctx context.Context, key string) error
}

type Service struct {
	repo         Repository
	store        Storage
	minChunkSize int
}

func NewService(repo Repository, store Storage) *Service {
	return &Service{repo: repo, store: store, minChunkSize: MinChunkSize}
}

// WithMinChunkSize 仅供测试配置较小分片阈值，生产默认严格遵循 S3/MinIO 的 5 MiB 要求。
func (s *Service) WithMinChunkSize(bytes int) *Service {
	if bytes > 0 {
		s.minChunkSize = bytes
	}
	return s
}

type Upload struct {
	MediaID   int64             `json:"media_id"`
	MediaType posts.MediaType   `json:"media_type"`
	SizeBytes int64             `json:"size_bytes"`
	Status    posts.MediaStatus `json:"status"`
}

func (s *Service) Upload(ctx context.Context, user int64, src io.ReaderAt, size int64) (Upload, error) {
	if s.store == nil {
		return Upload{}, ErrUnavailable
	}
	format, err := inspect(src, size)
	if err != nil {
		return Upload{}, err
	}
	m := posts.PostMedia{
		UserID: user, MediaType: format.kind, SizeBytes: size, Status: posts.MediaPending,
		ObjectKey: fmt.Sprintf("%ss/%d/%s%s", format.kind, user, rand.Text(), format.ext),
	}
	if err := s.repo.Reserve(ctx, &m); err != nil {
		return Upload{}, err
	}
	// 网络传输期间不持有数据库事务
	if err := s.store.Put(ctx, m.ObjectKey, io.NewSectionReader(src, 0, size), size, format.mime); err != nil {
		s.fail(ctx, m)
		return Upload{}, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	if err := s.repo.Finish(ctx, m.ID, posts.MediaReady); err != nil {
		s.fail(ctx, m)
		return Upload{}, err
	}
	return Upload{MediaID: m.ID, MediaType: m.MediaType, SizeBytes: size, Status: posts.MediaReady}, nil
}

func (s *Service) fail(parent context.Context, m posts.PostMedia) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), 5*time.Second)
	defer cancel()
	if err := s.repo.Finish(ctx, m.ID, posts.MediaFailed); err != nil {
		slog.Warn("could not confirm failed upload", "media_id", m.ID, "error", err)
		return
	}
	if err := s.store.Remove(ctx, m.ObjectKey); err != nil {
		slog.Warn("failed upload needs cleanup", "media_id", m.ID, "error", err)
	}
}

// 只提供已发布附件，猜到草稿 ID 时同样返回未找到
func (s *Service) Open(ctx context.Context, id int64, variant Variant) (io.ReadSeekCloser, string, error) {
	key, err := s.repo.PublishedKey(ctx, id, variant)
	if err != nil {
		return nil, "", err
	}
	if s.store == nil {
		return nil, "", ErrUnavailable
	}
	file, err := s.store.Open(ctx, key)
	if err != nil {
		return nil, "", fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	return file, path.Ext(key), nil
}

func (s *Service) Discard(ctx context.Context, user, id int64) error {
	return s.repo.Discard(ctx, user, id)
}
