// Package messages 提供一对一文本私信。会话由当前账号和对方的不可变用户 ID 确定。
package messages

import (
	"context"
	"errors"
	"time"

	"github.com/fwy-dev/WispFeed/internal/pagination"
	"github.com/fwy-dev/WispFeed/internal/users"
	"gorm.io/gorm"
)

type Peer struct {
	ID        int64  `json:"id"`
	Handle    string `json:"handle"`
	AvatarURL string `json:"avatar_url,omitempty"`
}
type Message struct {
	ID          int64     `json:"id"`
	SenderID    int64     `json:"sender_id"`
	RecipientID int64     `json:"recipient_id"`
	Body        string    `json:"body"`
	CreatedAt   time.Time `json:"created_at"`
}
type Conversation struct {
	Peer
	SendPermission
	LastID    int64     `json:"last_id"`
	Body      string    `json:"body"`
	Mine      bool      `json:"mine"`
	CreatedAt time.Time `json:"created_at"`
	Unread    int64     `json:"unread"`
}

type ThreadPage struct {
	SendPermission
	Peer     Peer      `json:"peer"`
	Messages []Message `json:"messages"`
	Next     *int64    `json:"next_cursor"`
}

type Repository struct{ db *gorm.DB }

var (
	errConflict   = errors.New("message key reused")
	errRestricted = errors.New("mutual_follow_required")
)

type SendPermission struct {
	CanSend         bool   `json:"can_send"`
	SendRestriction string `json:"send_restriction,omitempty"`
}

func permission(allowed bool) SendPermission {
	if !allowed {
		return SendPermission{SendRestriction: errRestricted.Error()}
	}
	return SendPermission{CanSend: true}
}

// 列表、会话和发送复用同一规则。历史只看当前用户发给对方的方向，包括互关期间的消息。
const canSendSQL = `(
  (exists (select 1 from follows where follower_id=p.me and followee_id=p.peer)
   and exists (select 1 from follows where follower_id=p.peer and followee_id=p.me))
  or not exists (select 1 from direct_messages where sender_id=p.me and recipient_id=p.peer)
)`

func canSend(db *gorm.DB, me, peer int64) (bool, error) {
	var allowed bool
	err := db.Raw("select "+canSendSQL+" from (select ?::bigint as me, ?::bigint as peer) p",
		me, peer).Row().Scan(&allowed)
	return allowed, err
}

// 始终走主库。私信量较小时按双方 ID 直接聚合，不另维护会话表。
func (r Repository) conversations(ctx context.Context, me int64, q pagination.Query) ([]Conversation, *int64, error) {
	before, n := q.Bounds()
	rows := []Conversation{}
	err := r.db.WithContext(ctx).Raw(`
 with mine as (
   select recipient_id as peer, id, false as unread from direct_messages where sender_id=?
   union all
   select sender_id, id, read_at is null from direct_messages where recipient_id=?
 ), latest as (
   select ?::bigint as me, peer, max(id) as last_id, count(*) filter(where unread) as unread
   from mine group by peer having max(id) < ? order by max(id) desc limit ?
 )
 select u.id,u.handle,case when coalesce(u.avatar_key,'')='' then '' else '/'||u.avatar_key end as avatar_url,
        p.last_id,p.unread,m.body,m.created_at,m.sender_id=p.me as mine, `+canSendSQL+` as can_send
 from latest p join users u on u.id=p.peer join direct_messages m on m.id=p.last_id
 order by p.last_id desc`, me, me, me, before, n).Scan(&rows).Error
	for i := range rows {
		rows[i].SendPermission = permission(rows[i].CanSend)
	}
	items, next := pagination.Split(q, rows, func(v Conversation) int64 { return v.LastID })
	return items, next, err
}

func (r Repository) peer(ctx context.Context, id int64) (Peer, error) {
	var p Peer
	err := r.db.WithContext(ctx).Raw(`select id,handle,case when coalesce(avatar_key,'')='' then '' else '/'||avatar_key end as avatar_url
 from users where id=? and status='active'`, id).Scan(&p).Error
	return p, err
}

func (r Repository) thread(ctx context.Context, me int64, peer Peer, q pagination.Query) (ThreadPage, error) {
	before, n := q.Bounds()
	db := r.db.WithContext(ctx)
	rows := []Message{}
	err := db.Raw(`select id,sender_id,recipient_id,body,created_at from direct_messages
 where id < ? and ((sender_id=? and recipient_id=?) or (sender_id=? and recipient_id=?))
 order by id desc limit ?`, before, me, peer.ID, peer.ID, me, n).Scan(&rows).Error
	if err != nil {
		return ThreadPage{}, err
	}
	allowed, err := canSend(db, me, peer.ID)
	if err != nil {
		return ThreadPage{}, err
	}
	page := ThreadPage{Peer: peer, SendPermission: permission(allowed)}
	page.Messages, page.Next = pagination.Split(q, rows, func(v Message) int64 { return v.ID })
	return page, nil
}

// 相同发送者的同一请求只能生成一条消息。重试时不得用相同的键改发给其他人。
func (r Repository) send(ctx context.Context, me, peer int64, body, key string) (Message, bool, error) {
	var m Message
	created := false
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := users.LockPair(tx, me, peer); err != nil {
			return err
		}
		// 成功后丢失响应的重试不受当前额度或关注关系影响。
		prev := tx.Raw(`select id,sender_id,recipient_id,body,created_at from direct_messages
			where sender_id=? and client_id=?`, me, key).Scan(&m)
		if prev.Error != nil {
			return prev.Error
		}
		if prev.RowsAffected > 0 {
			if m.RecipientID != peer || m.Body != body {
				return errConflict
			}
			return nil
		}
		allowed, err := canSend(tx, me, peer)
		if err != nil {
			return err
		}
		if !allowed {
			return errRestricted
		}
		res := tx.Raw(`insert into direct_messages(sender_id,recipient_id,body,client_id) values(?,?,?,?)
			on conflict(sender_id,client_id) do nothing returning id,sender_id,recipient_id,body,created_at`,
			me, peer, body, key).Scan(&m)
		if res.Error != nil {
			return res.Error
		}
		// 不同接收人使用不同的用户对锁，同键并发冲突由唯一约束兜底。
		if res.RowsAffected == 0 {
			return errConflict
		}
		created = true
		return nil
	})
	return m, created && err == nil, err
}

func (r Repository) read(ctx context.Context, me, peer, upTo int64) (bool, error) {
	res := r.db.WithContext(ctx).Exec(`update direct_messages set read_at=now()
 where recipient_id=? and sender_id=? and id<=? and read_at is null`, me, peer, upTo)
	return res.RowsAffected > 0, res.Error
}
func (r Repository) unread(ctx context.Context, me int64) (int64, error) {
	var n int64
	err := r.db.WithContext(ctx).Raw(`select count(*) from (select 1 from direct_messages
 where recipient_id=? and read_at is null limit 100) t`, me).Scan(&n).Error
	return n, err
}
