package likes

import (
	"context"
	"errors"

	"github.com/fwy-dev/WispFeed/internal/jobs"
	"github.com/fwy-dev/WispFeed/internal/notify"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// OrderedEvent 表示携带单调递增版本号 seq 的异步点赞/取消赞事件，用于 MQ 乱序与重复消费治理。
type OrderedEvent struct {
	EventID string `json:"event_id"`
	UserID  int64  `json:"user_id"`
	PostID  int64  `json:"post_id"`
	Liked   bool   `json:"liked"`
	Seq     int64  `json:"seq"`
}

// ApplyOrderedEvent 在单事务内执行：
// 1) 事件 ID 幂等去重（mq_processed_events）；
// 2) 基于 seq 的 CAS 乱序丢弃（旧版本号事件直接忽略，防止先取消赞后点赞乱序导致数据翻转）；
// 3) 仅在真实状态变更时更新 likes、like_deltas 与通知任务。
func ApplyOrderedEvent(ctx context.Context, db *gorm.DB, ev OrderedEvent) (applied bool, err error) {
	if ev.UserID < 1 || ev.PostID < 1 || ev.Seq < 1 {
		return false, errors.New("invalid ordered like event")
	}
	err = db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if ev.EventID != "" {
			dedup := tx.Exec(`
				insert into mq_processed_events (consumer, event_id)
				values ('like.ordered', ?)
				on conflict do nothing`, ev.EventID)
			if dedup.Error != nil {
				return dedup.Error
			}
			if dedup.RowsAffected == 0 {
				return nil
			}
		}

		// 基于 seq 做原子比较更新：若已处理过更高或相等序号的事件，则丢弃迟到的旧事件
		cas := tx.Exec(`
			insert into like_op_state (user_id, post_id, liked, seq, updated_at)
			values (?, ?, ?, ?, now())
			on conflict (user_id, post_id) do update
			set liked = excluded.liked,
			    seq = excluded.seq,
			    updated_at = now()
			where like_op_state.seq < excluded.seq`,
			ev.UserID, ev.PostID, ev.Liked, ev.Seq)
		if errors.Is(cas.Error, gorm.ErrForeignKeyViolated) {
			return ErrNoPost
		}
		if cas.Error != nil {
			return cas.Error
		}
		if cas.RowsAffected == 0 {
			return nil
		}

		if ev.Liked {
			ins := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&Like{PostID: ev.PostID, UserID: ev.UserID})
			if ins.Error != nil {
				return ins.Error
			}
			if ins.RowsAffected > 0 {
				if err := tx.Create(&LikeDelta{PostID: ev.PostID, Delta: 1}).Error; err != nil {
					return err
				}
				if err := jobs.Enqueue(ctx, tx, notify.Like, notify.LikeArgs{Liker: ev.UserID, Post: ev.PostID}); err != nil {
					return err
				}
			}
		} else {
			del := tx.Where("post_id = ? AND user_id = ?", ev.PostID, ev.UserID).Delete(&Like{})
			if del.Error != nil {
				return del.Error
			}
			if del.RowsAffected > 0 {
				if err := tx.Create(&LikeDelta{PostID: ev.PostID, Delta: -1}).Error; err != nil {
					return err
				}
			}
		}
		applied = true
		return nil
	})
	return applied, err
}
