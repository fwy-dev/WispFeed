package media

import (
	"context"
	"errors"
	"time"

	"github.com/fwy-dev/WispFeed/internal/jobs"
	"github.com/fwy-dev/WispFeed/internal/posts"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func (r *repository) FindActiveUploadByHash(ctx context.Context, userID int64, fileSHA256 string) (*UploadSession, []int, error) {
	var s UploadSession
	err := r.db.WithContext(ctx).
		Where("user_id = ? AND file_sha256 = ? AND status = 'uploading'", userID, fileSHA256).
		Take(&s).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	var parts []int
	if err := r.db.WithContext(ctx).
		Table("media_upload_parts").
		Where("upload_id = ?", s.ID).
		Order("part_number asc").
		Pluck("part_number", &parts).Error; err != nil {
		return nil, nil, err
	}
	if parts == nil {
		parts = []int{}
	}
	return &s, parts, nil
}

func (r *repository) CreateUploadSession(ctx context.Context, s *UploadSession) error {
	return r.db.WithContext(ctx).Create(s).Error
}

func (r *repository) ExtendUploadExpiry(ctx context.Context, uploadID string, expiresAt time.Time) error {
	return r.db.WithContext(ctx).Model(&UploadSession{}).
		Where("id = ? AND status = 'uploading'", uploadID).
		Update("expires_at", expiresAt).Error
}

func (r *repository) GetUploadSession(ctx context.Context, userID int64, uploadID string) (*UploadSession, []UploadPartRecord, error) {
	var s UploadSession
	err := r.db.WithContext(ctx).
		Where("id = ? AND user_id = ?", uploadID, userID).
		Take(&s).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil, ErrUploadNotFound
	}
	if err != nil {
		return nil, nil, err
	}
	parts := []UploadPartRecord{}
	if err := r.db.WithContext(ctx).
		Where("upload_id = ?", s.ID).
		Order("part_number asc").
		Find(&parts).Error; err != nil {
		return nil, nil, err
	}
	return &s, parts, nil
}

func (r *repository) SaveUploadPart(ctx context.Context, part UploadPartRecord) error {
	return r.db.WithContext(ctx).
		Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "upload_id"}, {Name: "part_number"}},
			DoUpdates: clause.AssignmentColumns([]string{"size_bytes", "sha256", "etag"}),
		}).
		Create(&part).Error
}

// 在同一事务内写入 post_media、为视频入队转码任务，并将分片会话标记为已完成。
func (r *repository) CompleteUploadSession(ctx context.Context, s *UploadSession, kind posts.MediaType) (Upload, error) {
	var result Upload
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var locked UploadSession
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ? AND user_id = ?", s.ID, s.UserID).
			Take(&locked).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrUploadNotFound
		}
		if err != nil {
			return err
		}
		if locked.Status == "completed" && locked.MediaID != nil {
			result = Upload{MediaID: *locked.MediaID, MediaType: kind, SizeBytes: locked.FileSize, Status: posts.MediaReady}
			return nil
		}
		if locked.Status != "uploading" {
			return ErrUploadNotFound
		}
		m := posts.PostMedia{
			UserID:    locked.UserID,
			MediaType: kind,
			ObjectKey: locked.ObjectKey,
			SizeBytes: locked.FileSize,
			Status:    posts.MediaReady,
		}
		if err := tx.Create(&m).Error; err != nil {
			return err
		}
		if kind == posts.MediaVideo {
			if err := jobs.Enqueue(ctx, tx, ProcessVideo, videoArgs{MediaID: m.ID}); err != nil {
				return err
			}
		}
		if err := tx.Model(&UploadSession{}).
			Where("id = ?", locked.ID).
			Updates(map[string]any{"status": "completed", "media_id": m.ID}).Error; err != nil {
			return err
		}
		result = Upload{MediaID: m.ID, MediaType: kind, SizeBytes: locked.FileSize, Status: posts.MediaReady}
		return nil
	})
	return result, err
}

func (r *repository) MarkUploadAborted(ctx context.Context, userID int64, uploadID string) (*UploadSession, error) {
	var s UploadSession
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ? AND user_id = ? AND status = 'uploading'", uploadID, userID).
			Take(&s).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrUploadNotFound
		}
		if err != nil {
			return err
		}
		s.Status = "aborted"
		return tx.Model(&UploadSession{}).Where("id = ?", s.ID).Update("status", "aborted").Error
	})
	if err != nil {
		return nil, err
	}
	return &s, nil
}
