// objectstore 包管理访问私有媒体桶的 S3 客户端
package objectstore

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"sync/atomic"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
)

type Store struct {
	client *minio.Client
	bucket string
	ready  atomic.Bool
}

func FromEnv() (*Store, error) {
	return New(os.Getenv("MINIO_ENDPOINT"), cmp.Or(os.Getenv("MINIO_BUCKET"), "feed-media"),
		os.Getenv("MINIO_ROOT_USER"), os.Getenv("MINIO_ROOT_PASSWORD"))
}

func New(endpoint, bucket, access, secret string) (*Store, error) {
	u, err := url.Parse(endpoint)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("MINIO_ENDPOINT must be an HTTP(S) origin")
	}
	if access == "" || secret == "" || bucket == "" {
		return nil, errors.New("missing MinIO credentials or bucket")
	}
	client, err := minio.New(u.Host, &minio.Options{
		Creds:        credentials.NewStaticV4(access, secret, ""),
		Secure:       u.Scheme == "https",
		BucketLookup: minio.BucketLookupPath,
	})
	if err != nil {
		return nil, err
	}
	return &Store{client: client, bucket: bucket}, nil
}

// 首次使用时初始化，存储故障不影响纯文字功能
func (s *Store) ensureBucket(ctx context.Context) error {
	if s.ready.Load() {
		return nil
	}
	exists, err := s.client.BucketExists(ctx, s.bucket)
	if err != nil {
		return err
	}
	if !exists {
		err = s.client.MakeBucket(ctx, s.bucket, minio.MakeBucketOptions{})
		// 多个实例可能同时发现桶尚未创建
		if err != nil && minio.ToErrorResponse(err).Code != "BucketAlreadyOwnedByYou" {
			return err
		}
	}
	s.ready.Store(true)
	return nil
}

func (s *Store) Put(ctx context.Context, key string, src io.Reader, size int64, contentType string) error {
	if err := s.ensureBucket(ctx); err != nil {
		return fmt.Errorf("open media bucket: %w", err)
	}
	info, err := s.client.PutObject(ctx, s.bucket, key, src, size, minio.PutObjectOptions{ContentType: contentType})
	if err != nil {
		if minio.ToErrorResponse(err).Code == "NoSuchBucket" {
			s.ready.Store(false)
		}
		return err
	}
	if info.Size != size {
		return io.ErrShortWrite
	}
	return nil
}

func (s *Store) Remove(ctx context.Context, key string) error {
	return s.client.RemoveObject(ctx, s.bucket, key, minio.RemoveObjectOptions{})
}

// 返回可定位的文件，先检查延迟加载的对象再写响应头
func (s *Store) Open(ctx context.Context, key string) (io.ReadSeekCloser, error) {
	obj, err := s.client.GetObject(ctx, s.bucket, key, minio.GetObjectOptions{})
	if err != nil {
		return nil, err
	}
	if _, err := obj.Stat(); err != nil {
		obj.Close()
		return nil, err
	}
	return obj, nil
}

// CompletedPart 描述合并分片所需的 S3 分片编号与 ETag。
type CompletedPart struct {
	PartNumber int
	ETag       string
}

func (s *Store) NewMultipart(ctx context.Context, key, contentType string) (string, error) {
	if err := s.ensureBucket(ctx); err != nil {
		return "", fmt.Errorf("open media bucket: %w", err)
	}
	core := minio.Core{Client: s.client}
	return core.NewMultipartUpload(ctx, s.bucket, key, minio.PutObjectOptions{ContentType: contentType})
}

func (s *Store) PutPart(ctx context.Context, key, uploadID string, partNumber int, src io.Reader, size int64) (string, error) {
	core := minio.Core{Client: s.client}
	part, err := core.PutObjectPart(ctx, s.bucket, key, uploadID, partNumber, src, size, minio.PutObjectPartOptions{})
	if err != nil {
		return "", err
	}
	return part.ETag, nil
}

func (s *Store) CompleteMultipart(ctx context.Context, key, uploadID string, parts []CompletedPart) error {
	core := minio.Core{Client: s.client}
	minioParts := make([]minio.CompletePart, len(parts))
	for i, p := range parts {
		minioParts[i] = minio.CompletePart{PartNumber: p.PartNumber, ETag: p.ETag}
	}
	_, err := core.CompleteMultipartUpload(ctx, s.bucket, key, uploadID, minioParts, minio.PutObjectOptions{})
	return err
}

func (s *Store) AbortMultipart(ctx context.Context, key, uploadID string) error {
	core := minio.Core{Client: s.client}
	return core.AbortMultipartUpload(ctx, s.bucket, key, uploadID)
}
