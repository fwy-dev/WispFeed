package media

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	"github.com/fwy-dev/WispFeed/internal/jobs"
	"github.com/fwy-dev/WispFeed/internal/posts"
	"gorm.io/gorm"
)

const RemoveObjects = "media.remove"

// 删除和发帖竞争同一行。等到锁释放，数据库会重新判断附件是否已发布。
func (r *repository) Discard(ctx context.Context, user, id int64) error {
	result := r.db.WithContext(ctx).Where("id=? and user_id=? and post_id is null and status=?", id, user, posts.MediaReady).Delete(&posts.PostMedia{})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return ErrNotFound
	}
	return nil
}

// 每次只锁一小批。跳过正在发布或被其他工作进程领取的附件。
func (r *repository) Expire(ctx context.Context, before time.Time) error {
	db := r.db.WithContext(ctx)
	if err := db.Exec(`delete from post_media where id in (
  select id from post_media where post_id is null and created_at < ?
  order by created_at limit 100 for update skip locked
 )`, before).Error; err != nil {
		return err
	}
	return db.Exec(`with expired as (
  delete from media_staging where object_key in (
   select object_key from media_staging where created_at < ?
   order by created_at limit 100 for update skip locked
  ) returning object_key
 ) insert into jobs(kind,payload)
 select 'media.remove',jsonb_build_object('keys',array[object_key]) from expired`, before).Error
}

// 扫描已过期的未完成分片上传会话，标记中止并释放 MinIO 中的分片碎片。
func (r *repository) ExpireUploads(ctx context.Context, store Storage, now time.Time) error {
	var expired []UploadSession
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Raw(`
			with stale as (
				select id from media_uploads
				where status = 'uploading' and expires_at < ?
				order by expires_at
				limit 100
				for update skip locked
			)
			update media_uploads u
			set status = 'aborted'
			from stale
			where u.id = stale.id
			returning u.id, u.object_key, u.s3_upload_id`, now).Scan(&expired).Error; err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return err
	}
	mp, ok := store.(MultipartStorage)
	if !ok {
		return nil
	}
	for _, s := range expired {
		if err := mp.AbortMultipart(ctx, s.ObjectKey, s.S3UploadID); err != nil {
			slog.Warn("abort expired multipart upload failed", "upload_id", s.ID, "error", err)
		}
	}
	return nil
}

func (r *repository) Sweep(ctx context.Context, ttl time.Duration, store ...Storage) {
	var st Storage
	if len(store) > 0 {
		st = store[0]
	}
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for ctx.Err() == nil {
		now := time.Now().UTC()
		if err := r.Expire(ctx, now.Add(-ttl)); err != nil && ctx.Err() == nil {
			slog.Error("media cleanup failed", "error", err)
		}
		if err := r.ExpireUploads(ctx, st, now); err != nil && ctx.Err() == nil {
			slog.Error("chunk upload cleanup failed", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// 对不存在的对象重复执行 MinIO 删除是安全的。部分失败时整批随任务重试。
func RemovalHandler(store Storage, lease time.Duration) jobs.Handler {
	return func(parent context.Context, payload []byte) error {
		if store == nil {
			return ErrUnavailable
		}
		var args struct {
			Keys []string `json:"keys"`
		}
		if err := json.Unmarshal(payload, &args); err != nil {
			return err
		}
		if len(args.Keys) == 0 {
			return errors.New("missing media keys")
		}
		ctx, cancel := context.WithTimeout(parent, lease-lease/5)
		defer cancel()
		for _, key := range args.Keys {
			if err := store.Remove(ctx, key); err != nil {
				return err
			}
		}
		return nil
	}
}
