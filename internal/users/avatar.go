package users

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"log/slog"
	"net/http"
	"path"
	"regexp"
	"time"
)

const AvatarLimit = 5 << 20

var (
	ErrInvalidBio       = errors.New("bio must be at most 160 characters")
	ErrEmptyUpdate      = errors.New("provide handle or bio to update")
	ErrInvalidAvatar    = errors.New("avatar must be a JPEG, PNG or GIF image")
	ErrAvatarTooLarge   = errors.New("maximum avatar size is 5 MiB")
	ErrAvatarNotFound   = errors.New("no such avatar")
	ErrStorageDown      = errors.New("media storage unavailable")
	validAvatarFilename = regexp.MustCompile(`^[A-Za-z0-9_-]+\.(jpg|png|gif)$`)
)

// AvatarStorage 与 media.Storage 保持一致，由私有 MinIO 提供实现。
type AvatarStorage interface {
	Open(ctx context.Context, key string) (io.ReadSeekCloser, error)
	Put(ctx context.Context, key string, src io.Reader, size int64, contentType string) error
	Remove(ctx context.Context, key string) error
}

func inspectAvatar(src io.ReaderAt, size int64) (mime, ext string, err error) {
	if size <= 0 {
		return "", "", ErrInvalidAvatar
	}
	if size > AvatarLimit {
		return "", "", ErrAvatarTooLarge
	}
	var header [512]byte
	n, err := src.ReadAt(header[:min(size, 512)], 0)
	if err != nil {
		return "", "", ErrInvalidAvatar
	}
	mime = http.DetectContentType(header[:n])
	ext = map[string]string{"image/jpeg": ".jpg", "image/png": ".png", "image/gif": ".gif"}[mime]
	if ext == "" {
		return "", "", ErrInvalidAvatar
	}
	cfg, _, err := image.DecodeConfig(io.NewSectionReader(src, 0, size))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		return "", "", ErrInvalidAvatar
	}
	return mime, ext, nil
}

func newAvatarKey(userID int64, ext string) string {
	return fmt.Sprintf("avatars/%d/%s%s", userID, rand.Text(), ext)
}

func (s *Service) UploadAvatar(ctx context.Context, userID int64, src io.ReaderAt, size int64) (Account, error) {
	if s.storage == nil {
		return Account{}, ErrStorageDown
	}
	mime, ext, err := inspectAvatar(src, size)
	if err != nil {
		return Account{}, err
	}
	key := newAvatarKey(userID, ext)
	if err := s.storage.Put(ctx, key, io.NewSectionReader(src, 0, size), size, mime); err != nil {
		return Account{}, fmt.Errorf("%w: %w", ErrStorageDown, err)
	}
	account, err := s.repo.SetAvatar(ctx, userID, &key)
	if err != nil {
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if rmErr := s.storage.Remove(cleanupCtx, key); rmErr != nil {
			slog.Warn("failed avatar upload needs cleanup", "key", key, "error", rmErr)
		}
		return Account{}, err
	}
	if s.invalidate != nil {
		s.invalidate(ctx, userID)
	}
	s.profileCache.Invalidate(ctx, account.Handle)
	return account, nil
}

func (s *Service) RemoveAvatar(ctx context.Context, userID int64) (Account, error) {
	account, err := s.repo.SetAvatar(ctx, userID, nil)
	if err == nil {
		if s.invalidate != nil {
			s.invalidate(ctx, userID)
		}
		s.profileCache.Invalidate(ctx, account.Handle)
	}
	return account, err
}

// OpenAvatar 只开放当前绑定在账号上的头像对象，替换或移除后的旧键立即返回 404。
func (s *Service) OpenAvatar(ctx context.Context, userID int64, file string) (io.ReadSeekCloser, string, error) {
	if userID < 1 || !validAvatarFilename.MatchString(file) {
		return nil, "", ErrAvatarNotFound
	}
	key := fmt.Sprintf("avatars/%d/%s", userID, file)
	ok, err := s.repo.HasAvatar(ctx, userID, key)
	if err != nil {
		return nil, "", err
	}
	if !ok {
		return nil, "", ErrAvatarNotFound
	}
	if s.storage == nil {
		return nil, "", ErrStorageDown
	}
	rc, err := s.storage.Open(ctx, key)
	if err != nil {
		return nil, "", fmt.Errorf("%w: %w", ErrStorageDown, err)
	}
	return rc, path.Ext(file), nil
}
