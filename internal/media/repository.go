package media

import (
	"context"
	"errors"

	"github.com/fwy-dev/WispFeed/internal/jobs"
	"github.com/fwy-dev/WispFeed/internal/posts"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type repository struct {
	db         *gorm.DB
	invalidate func(context.Context, ...int64)
}

func (r *repository) WithInvalidator(fn func(context.Context, ...int64)) *repository {
	r.invalidate = fn
	return r
}

func NewRepository(db *gorm.DB) *repository { return &repository{db: db} }

func (r *repository) Reserve(ctx context.Context, m *posts.PostMedia) error {
	return r.db.WithContext(ctx).Create(m).Error
}

// 视频就绪和任务入队使用同一事务，只有待处理记录能变更状态
func (r *repository) Finish(ctx context.Context, id int64, status posts.MediaStatus) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var m posts.PostMedia
		result := tx.Model(&m).Clauses(clause.Returning{Columns: []clause.Column{{Name: "media_type"}}}).
			Where("id = ? AND status = ? AND post_id IS NULL", id, posts.MediaPending).
			Update("status", status)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return errors.New("upload is no longer pending")
		}
		if status == posts.MediaReady && m.MediaType == posts.MediaVideo {
			return jobs.Enqueue(ctx, tx, ProcessVideo, videoArgs{MediaID: id})
		}
		return nil
	})
}

// 查询主库，确保刚发布的文件立即可读
func (r *repository) PublishedKey(ctx context.Context, id int64, variant Variant) (string, error) {
	var m posts.PostMedia
	err := r.db.WithContext(ctx).Select("object_key", "cover_key", "playback_key").
		Where("id = ? AND post_id IS NOT NULL AND status = ?", id, posts.MediaReady).Take(&m).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", err
	}
	switch variant {
	case Original:
		return m.ObjectKey, nil
	case Cover:
		if m.CoverKey != nil {
			return *m.CoverKey, nil
		}
	case Playback:
		if m.PlaybackKey != nil {
			return *m.PlaybackKey, nil
		}
	}
	return "", ErrNotFound
}

func (r *repository) Video(ctx context.Context, id int64) (*posts.PostMedia, error) {
	var m posts.PostMedia
	err := r.db.WithContext(ctx).Where("id = ? AND media_type = ? AND status = ?", id, posts.MediaVideo, posts.MediaReady).Take(&m).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	return &m, err
}

// 在写入对象前登记临时键，防止异常退出留下孤立文件
func (r *repository) Stage(ctx context.Context, key string) error {
	return r.db.WithContext(ctx).Exec("insert into media_staging(object_key) values (?)", key).Error
}

func (r *repository) SaveVariant(ctx context.Context, m *posts.PostMedia, variant Variant, key string, size int64) (bool, error) {
	var saved bool
	var updated posts.PostMedia
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		q := tx.Model(&updated).Clauses(clause.Returning{Columns: []clause.Column{{Name: "post_id"}}}).Where("id = ? AND object_key = ? AND status = ?", m.ID, m.ObjectKey, posts.MediaReady)
		var result *gorm.DB
		switch variant {
		case Cover:
			result = q.Where("cover_key IS NULL").Update("cover_key", key)
		case Playback:
			result = q.Where("playback_key IS NULL").Updates(map[string]any{"playback_key": key, "playback_size_bytes": size})
		default:
			return errors.New("unknown video variant")
		}
		if result.Error != nil || result.RowsAffected == 0 {
			return result.Error
		}
		// 发布和移除暂存标记必须原子完成，标记已被清理时不能再发布。
		stage := tx.Exec("delete from media_staging where object_key=?", key)
		if stage.Error != nil {
			return stage.Error
		}
		if stage.RowsAffected == 0 {
			return errors.New("video output already expired")
		}
		saved = true
		return nil
	})
	// 视频处理开始时可能还是草稿。以保存派生文件时的归属为准。
	if err == nil && saved && updated.PostID != nil && r.invalidate != nil {
		r.invalidate(ctx, *updated.PostID)
	}
	return saved, err
}
