package media

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/fwy-dev/WispFeed/internal/platform/objectstore"
	"github.com/fwy-dev/WispFeed/internal/posts"
)

const (
	MinChunkSize     = 5 << 20
	DefaultChunkSize = 5 << 20
	MaxChunkSize     = 10 << 20
	UploadSessionTTL = 24 * time.Hour
)

var (
	ErrInvalidUploadReq     = errors.New("invalid chunk upload parameters")
	ErrInvalidChunkSize     = errors.New("chunk size does not match expected byte length")
	ErrChecksumMismatch     = errors.New("chunk sha256 checksum mismatch")
	ErrFileChecksumMismatch = errors.New("assembled file sha256 checksum mismatch")
	ErrMissingChunks        = errors.New("not all chunks have been uploaded")
	ErrUploadNotFound       = errors.New("no such upload session")
	ErrUploadExpired        = errors.New("upload session expired")

	validSHA256 = regexp.MustCompile(`^[0-9a-f]{64}$`)
	validUUID   = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
)

// MultipartStorage 为对象存储提供 S3/MinIO 原生分片上传能力。
type MultipartStorage interface {
	NewMultipart(ctx context.Context, key, contentType string) (string, error)
	PutPart(ctx context.Context, key, uploadID string, partNumber int, src io.Reader, size int64) (string, error)
	CompleteMultipart(ctx context.Context, key, uploadID string, parts []objectstore.CompletedPart) error
	AbortMultipart(ctx context.Context, key, uploadID string) error
}

type UploadSession struct {
	ID          string `gorm:"type:uuid;default:gen_random_uuid()"`
	UserID      int64
	ObjectKey   string
	S3UploadID  string `gorm:"column:s3_upload_id"`
	Filename    string
	ContentType string
	FileSize    int64
	ChunkSize   int
	TotalChunks int
	FileSHA256  string `gorm:"column:file_sha256"`
	Status      string
	MediaID     *int64
	CreatedAt   time.Time `gorm:"default:now();autoCreateTime:false"`
	ExpiresAt   time.Time
}

func (UploadSession) TableName() string { return "media_uploads" }

type UploadPartRecord struct {
	UploadID   string `gorm:"type:uuid"`
	PartNumber int
	SizeBytes  int
	SHA256     string    `gorm:"column:sha256"`
	ETag       string    `gorm:"column:etag"`
	CreatedAt  time.Time `gorm:"default:now();autoCreateTime:false"`
}

func (UploadPartRecord) TableName() string { return "media_upload_parts" }

type ChunkRepository interface {
	FindActiveUploadByHash(ctx context.Context, userID int64, fileSHA256 string) (*UploadSession, []int, error)
	CreateUploadSession(ctx context.Context, s *UploadSession) error
	ExtendUploadExpiry(ctx context.Context, uploadID string, expiresAt time.Time) error
	GetUploadSession(ctx context.Context, userID int64, uploadID string) (*UploadSession, []UploadPartRecord, error)
	SaveUploadPart(ctx context.Context, part UploadPartRecord) error
	CompleteUploadSession(ctx context.Context, s *UploadSession, kind posts.MediaType) (Upload, error)
	MarkUploadAborted(ctx context.Context, userID int64, uploadID string) (*UploadSession, error)
}

type InitChunkRequest struct {
	Filename    string `json:"filename"`
	ContentType string `json:"content_type"`
	FileSize    int64  `json:"file_size"`
	ChunkSize   int    `json:"chunk_size"`
	FileSHA256  string `json:"file_sha256"`
}

type ChunkSessionView struct {
	UploadID      string    `json:"upload_id"`
	Status        string    `json:"status"`
	FileSize      int64     `json:"file_size"`
	ChunkSize     int       `json:"chunk_size"`
	TotalChunks   int       `json:"total_chunks"`
	UploadedParts []int     `json:"uploaded_parts"`
	Resumed       bool      `json:"resumed,omitempty"`
	ExpiresAt     time.Time `json:"expires_at"`
	MediaID       *int64    `json:"media_id,omitempty"`
}

type ChunkPartResult struct {
	PartNumber int    `json:"part_number"`
	SizeBytes  int64  `json:"size_bytes"`
	SHA256     string `json:"sha256"`
	ETag       string `json:"etag"`
}

func allowedChunkType(mime string) (posts.MediaType, string, int64, bool) {
	switch mime {
	case "video/mp4":
		return posts.MediaVideo, ".mp4", VideoLimit, true
	case "image/jpeg":
		return posts.MediaImage, ".jpg", ImageLimit, true
	case "image/png":
		return posts.MediaImage, ".png", ImageLimit, true
	case "image/gif":
		return posts.MediaImage, ".gif", ImageLimit, true
	default:
		return "", "", 0, false
	}
}

func (s *Service) chunkDeps() (ChunkRepository, MultipartStorage, error) {
	cr, ok1 := s.repo.(ChunkRepository)
	mp, ok2 := s.store.(MultipartStorage)
	if !ok1 || !ok2 {
		return nil, nil, ErrUnavailable
	}
	return cr, mp, nil
}

// InitChunkUpload 初始化分片上传；若同用户同 SHA-256 已有活跃会话则自动断点续传。
func (s *Service) InitChunkUpload(ctx context.Context, userID int64, req InitChunkRequest) (ChunkSessionView, error) {
	cr, mp, err := s.chunkDeps()
	if err != nil {
		return ChunkSessionView{}, err
	}
	kind, ext, limit, ok := allowedChunkType(strings.TrimSpace(req.ContentType))
	if !ok {
		return ChunkSessionView{}, ErrInvalid
	}
	if req.FileSize <= 0 {
		return ChunkSessionView{}, ErrInvalidUploadReq
	}
	if req.FileSize > limit {
		return ChunkSessionView{}, ErrTooLarge
	}
	fileHash := strings.ToLower(strings.TrimSpace(req.FileSHA256))
	if !validSHA256.MatchString(fileHash) {
		return ChunkSessionView{}, ErrInvalidUploadReq
	}
	chunkSize := req.ChunkSize
	if chunkSize == 0 {
		chunkSize = DefaultChunkSize
	}
	if chunkSize < 1 || chunkSize > MaxChunkSize {
		return ChunkSessionView{}, ErrInvalidUploadReq
	}
	if req.FileSize > int64(chunkSize) && chunkSize < s.minChunkSize {
		return ChunkSessionView{}, ErrInvalidUploadReq
	}
	totalChunks := int((req.FileSize + int64(chunkSize) - 1) / int64(chunkSize))
	filename := strings.TrimSpace(req.Filename)
	if filename == "" {
		filename = "upload" + ext
	}

	now := time.Now().UTC()
	existing, parts, err := cr.FindActiveUploadByHash(ctx, userID, fileHash)
	if err != nil {
		return ChunkSessionView{}, err
	}
	if existing != nil {
		if now.Before(existing.ExpiresAt) &&
			existing.FileSize == req.FileSize &&
			existing.ChunkSize == chunkSize &&
			existing.ContentType == req.ContentType {
			nextExpiry := now.Add(UploadSessionTTL)
			_ = cr.ExtendUploadExpiry(ctx, existing.ID, nextExpiry)
			return ChunkSessionView{
				UploadID:      existing.ID,
				Status:        existing.Status,
				FileSize:      existing.FileSize,
				ChunkSize:     existing.ChunkSize,
				TotalChunks:   existing.TotalChunks,
				UploadedParts: parts,
				Resumed:       true,
				ExpiresAt:     nextExpiry,
			}, nil
		}
		// 已过期或分片参数变更：中止旧会话后再建新会话。
		if _, abortErr := cr.MarkUploadAborted(ctx, userID, existing.ID); abortErr == nil {
			_ = mp.AbortMultipart(ctx, existing.ObjectKey, existing.S3UploadID)
		}
	}

	objectKey := fmt.Sprintf("%ss/%d/%s%s", kind, userID, rand.Text(), ext)
	s3UploadID, err := mp.NewMultipart(ctx, objectKey, req.ContentType)
	if err != nil {
		return ChunkSessionView{}, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	session := UploadSession{
		UserID:      userID,
		ObjectKey:   objectKey,
		S3UploadID:  s3UploadID,
		Filename:    filename,
		ContentType: req.ContentType,
		FileSize:    req.FileSize,
		ChunkSize:   chunkSize,
		TotalChunks: totalChunks,
		FileSHA256:  fileHash,
		Status:      "uploading",
		ExpiresAt:   now.Add(UploadSessionTTL),
	}
	if err := cr.CreateUploadSession(ctx, &session); err != nil {
		_ = mp.AbortMultipart(ctx, objectKey, s3UploadID)
		return ChunkSessionView{}, err
	}
	return ChunkSessionView{
		UploadID:      session.ID,
		Status:        session.Status,
		FileSize:      session.FileSize,
		ChunkSize:     session.ChunkSize,
		TotalChunks:   session.TotalChunks,
		UploadedParts: []int{},
		Resumed:       false,
		ExpiresAt:     session.ExpiresAt,
	}, nil
}

func (s *Service) ChunkUploadStatus(ctx context.Context, userID int64, uploadID string) (ChunkSessionView, error) {
	cr, _, err := s.chunkDeps()
	if err != nil {
		return ChunkSessionView{}, err
	}
	if !validUUID.MatchString(uploadID) {
		return ChunkSessionView{}, ErrUploadNotFound
	}
	session, parts, err := cr.GetUploadSession(ctx, userID, uploadID)
	if err != nil {
		return ChunkSessionView{}, err
	}
	nums := make([]int, len(parts))
	for i, p := range parts {
		nums[i] = p.PartNumber
	}
	return ChunkSessionView{
		UploadID:      session.ID,
		Status:        session.Status,
		FileSize:      session.FileSize,
		ChunkSize:     session.ChunkSize,
		TotalChunks:   session.TotalChunks,
		UploadedParts: nums,
		ExpiresAt:     session.ExpiresAt,
		MediaID:       session.MediaID,
	}, nil
}

// UploadChunk 接收单个分片，在本地落盘校验字节长度与 SHA-256 通过后再上传至 MinIO。
func (s *Service) UploadChunk(ctx context.Context, userID int64, uploadID string, partNumber int, expectedSHA256 string, body io.Reader) (ChunkPartResult, error) {
	cr, mp, err := s.chunkDeps()
	if err != nil {
		return ChunkPartResult{}, err
	}
	if !validUUID.MatchString(uploadID) {
		return ChunkPartResult{}, ErrUploadNotFound
	}
	expectedHash := strings.ToLower(strings.TrimSpace(expectedSHA256))
	if !validSHA256.MatchString(expectedHash) {
		return ChunkPartResult{}, ErrInvalidUploadReq
	}
	session, _, err := cr.GetUploadSession(ctx, userID, uploadID)
	if err != nil {
		return ChunkPartResult{}, err
	}
	if session.Status != "uploading" {
		return ChunkPartResult{}, ErrUploadNotFound
	}
	if !time.Now().UTC().Before(session.ExpiresAt) {
		return ChunkPartResult{}, ErrUploadExpired
	}
	if partNumber < 1 || partNumber > session.TotalChunks {
		return ChunkPartResult{}, ErrInvalidUploadReq
	}
	expectedSize := int64(session.ChunkSize)
	if partNumber == session.TotalChunks {
		expectedSize = session.FileSize - int64(session.TotalChunks-1)*int64(session.ChunkSize)
	}

	tmp, err := os.CreateTemp("", "feed-chunk-*")
	if err != nil {
		return ChunkPartResult{}, err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()

	hasher := sha256.New()
	written, err := io.Copy(io.MultiWriter(tmp, hasher), io.LimitReader(body, expectedSize+1))
	if err != nil {
		return ChunkPartResult{}, err
	}
	if written != expectedSize {
		return ChunkPartResult{}, ErrInvalidChunkSize
	}
	actualHash := hex.EncodeToString(hasher.Sum(nil))
	if actualHash != expectedHash {
		return ChunkPartResult{}, ErrChecksumMismatch
	}
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		return ChunkPartResult{}, err
	}

	etag, err := mp.PutPart(ctx, session.ObjectKey, session.S3UploadID, partNumber, tmp, expectedSize)
	if err != nil {
		return ChunkPartResult{}, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	if err := cr.SaveUploadPart(ctx, UploadPartRecord{
		UploadID:   session.ID,
		PartNumber: partNumber,
		SizeBytes:  int(expectedSize),
		SHA256:     actualHash,
		ETag:       etag,
	}); err != nil {
		return ChunkPartResult{}, err
	}
	return ChunkPartResult{
		PartNumber: partNumber,
		SizeBytes:  expectedSize,
		SHA256:     actualHash,
		ETag:       etag,
	}, nil
}

// CompleteChunkUpload 合并 MinIO 全部分片，校验整文件 SHA-256 和媒体魔数后创建 post_media 并入队视频处理。
func (s *Service) CompleteChunkUpload(ctx context.Context, userID int64, uploadID string) (Upload, error) {
	cr, mp, err := s.chunkDeps()
	if err != nil {
		return Upload{}, err
	}
	if !validUUID.MatchString(uploadID) {
		return Upload{}, ErrUploadNotFound
	}
	session, parts, err := cr.GetUploadSession(ctx, userID, uploadID)
	if err != nil {
		return Upload{}, err
	}
	if session.Status == "completed" && session.MediaID != nil {
		kind, _, _, _ := allowedChunkType(session.ContentType)
		return Upload{MediaID: *session.MediaID, MediaType: kind, SizeBytes: session.FileSize, Status: posts.MediaReady}, nil
	}
	if session.Status != "uploading" {
		return Upload{}, ErrUploadNotFound
	}
	if !time.Now().UTC().Before(session.ExpiresAt) {
		return Upload{}, ErrUploadExpired
	}
	if len(parts) != session.TotalChunks {
		return Upload{}, ErrMissingChunks
	}
	completed := make([]objectstore.CompletedPart, len(parts))
	for i, p := range parts {
		if p.PartNumber != i+1 {
			return Upload{}, ErrMissingChunks
		}
		completed[i] = objectstore.CompletedPart{PartNumber: p.PartNumber, ETag: p.ETag}
	}

	if err := mp.CompleteMultipart(ctx, session.ObjectKey, session.S3UploadID, completed); err != nil {
		return Upload{}, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}

	// 读取合并后的对象做整文件 SHA-256 与魔数/封装校验，防止伪造分片绕过安全检查。
	format, verifyErr := s.verifyAssembledObject(ctx, session)
	if verifyErr != nil {
		s.cleanupBadAssembly(ctx, cr, userID, session)
		return Upload{}, verifyErr
	}

	upload, err := cr.CompleteUploadSession(ctx, session, format.kind)
	if err != nil {
		return Upload{}, err
	}
	return upload, nil
}

func (s *Service) verifyAssembledObject(ctx context.Context, session *UploadSession) (format, error) {
	rc, err := s.store.Open(ctx, session.ObjectKey)
	if err != nil {
		return format{}, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	defer rc.Close()

	tmp, err := os.CreateTemp("", "feed-assembled-*")
	if err != nil {
		return format{}, err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()

	hasher := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, hasher), io.LimitReader(rc, session.FileSize+1))
	if err != nil {
		return format{}, err
	}
	if n != session.FileSize || hex.EncodeToString(hasher.Sum(nil)) != session.FileSHA256 {
		return format{}, ErrFileChecksumMismatch
	}
	f, err := inspect(tmp, n)
	if err != nil {
		return format{}, err
	}
	if f.mime != session.ContentType {
		return format{}, ErrInvalid
	}
	return f, nil
}

func (s *Service) cleanupBadAssembly(parent context.Context, cr ChunkRepository, userID int64, session *UploadSession) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), 5*time.Second)
	defer cancel()
	_, _ = cr.MarkUploadAborted(ctx, userID, session.ID)
	if err := s.store.Remove(ctx, session.ObjectKey); err != nil {
		slog.Warn("bad assembled upload needs cleanup", "key", session.ObjectKey, "error", err)
	}
}

func (s *Service) AbortChunkUpload(ctx context.Context, userID int64, uploadID string) error {
	cr, mp, err := s.chunkDeps()
	if err != nil {
		return err
	}
	if !validUUID.MatchString(uploadID) {
		return ErrUploadNotFound
	}
	session, err := cr.MarkUploadAborted(ctx, userID, uploadID)
	if err != nil {
		return err
	}
	if err := mp.AbortMultipart(ctx, session.ObjectKey, session.S3UploadID); err != nil {
		slog.Warn("abort multipart upload failed", "upload_id", uploadID, "error", err)
	}
	return nil
}
