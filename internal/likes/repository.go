package likes

import (
	"context"
	"errors"

	"github.com/fwy-dev/WispFeed/internal/jobs"
	"github.com/fwy-dev/WispFeed/internal/notify"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type Like struct {
	PostID int64
	UserID int64
}

type LikeDelta struct {
	PostID int64
	Delta  int
}

func (LikeDelta) TableName() string { return "like_deltas" }

type repository struct {
	db     *gorm.DB
	onFold func(context.Context, ...int64)
}

func NewRepository(db *gorm.DB) Repository { return &repository{db: db} }

func NewRepositoryWithInvalidator(db *gorm.DB, onFold func(context.Context, ...int64)) Repository {
	return &repository{db: db, onFold: onFold}
}

type writer struct{ tx *gorm.DB }

func (r *repository) Transaction(ctx context.Context, fn func(Writer) error) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return fn(writer{tx: tx})
	})
}

func (w writer) Add(user, post int64) (bool, error) {
	result := w.tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&Like{PostID: post, UserID: user})
	if errors.Is(result.Error, gorm.ErrForeignKeyViolated) {
		return false, ErrNoPost
	}
	return result.RowsAffected > 0, result.Error
}

func (w writer) Remove(user, post int64) (bool, error) {
	result := w.tx.Where("post_id = ? AND user_id = ?", post, user).Delete(&Like{})
	return result.RowsAffected > 0, result.Error
}

func (w writer) EnqueueNotification(ctx context.Context, user, post int64) error {
	args := notify.LikeArgs{Liker: user, Post: post}
	return jobs.Enqueue(ctx, w.tx, notify.Like, args)
}

func (w writer) Delta(post int64, change int) error {
	return w.tx.Create(&LikeDelta{PostID: post, Delta: change}).Error
}

// 在同一条语句中移除增量并合并到帖子，保证每条增量只统计一次；合并后主动失效对应帖子的三级缓存。
func (r *repository) Fold(ctx context.Context) (int64, error) {
	var updated []int64
	err := r.db.WithContext(ctx).Raw(`
		with gone as (
			delete from like_deltas returning post_id, delta
		), sums as (
			select post_id, sum(delta) as n from gone group by post_id
		)
		update posts p set likes_count = p.likes_count + s.n
		from sums s
		where p.id = s.post_id
		returning p.id`).Scan(&updated).Error
	if err != nil {
		return 0, err
	}
	if len(updated) > 0 && r.onFold != nil {
		r.onFold(ctx, updated...)
	}
	return int64(len(updated)), nil
}
