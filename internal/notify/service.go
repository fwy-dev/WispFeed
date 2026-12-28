// notify 包向作者、被回复者、被关注者和被提及者发送互动通知
package notify

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strconv"
	"time"

	"github.com/fwy-dev/WispFeed/internal/live"
	"github.com/fwy-dev/WispFeed/internal/pagination"
)

// 通知与任务类型
const (
	Like    = "like"
	Comment = "comment"
	Reply   = "reply"
	Follow  = "follow"
	Mention = "mention"
)

// 点赞通知任务参数
type LikeArgs struct {
	Liker int64 `json:"liker"`
	Post  int64 `json:"post"`
}

// 评论/回复/@提及通知任务参数
type CommentArgs struct {
	Comment int64 `json:"comment"`
}

// 关注通知任务参数
type FollowArgs struct {
	Follower int64 `json:"follower"`
	Followee int64 `json:"followee"`
}

// 通知列表中的一条记录
type Notification struct {
	ID           int64      `json:"id"`
	Kind         string     `json:"kind"`
	Actor        string     `json:"actor"`
	ActorCount   int        `json:"actor_count,omitempty"`
	RecentActors []string   `json:"recent_actors,omitempty" gorm:"-"`
	PostID       int64      `json:"post_id,omitempty"`
	CommentID    *int64     `json:"comment_id,omitempty"`
	CommentBody  string     `json:"comment_body,omitempty"`
	CreatedAt    time.Time  `json:"created_at"`
	ReadAt       *time.Time `json:"read_at,omitempty"`
	Unread       bool       `json:"unread"`
	Body         string     `json:"body"` // 对应的帖子正文（关注通知为空）
}

// 通知分页，最后一页游标为空
type Page struct {
	NextCursor    *int64         `json:"next_cursor"`
	Notifications []Notification `json:"notifications"`
}

// 未读计数封顶阈值：超过 99 时数据库只扫描到 100 条并返回 99+
const (
	UnreadCap = 99
	MaxUnread = UnreadCap + 1
)

// UnreadCount 包含精确或封顶后的未读数与展示文本
type UnreadCount struct {
	Unread  int    `json:"unread"`
	Capped  bool   `json:"capped"`
	Display string `json:"display"`
}

func FormatUnread(n int) UnreadCount {
	if n < 0 {
		n = 0
	}
	if n > UnreadCap {
		return UnreadCount{Unread: MaxUnread, Capped: true, Display: "99+"}
	}
	return UnreadCount{Unread: n, Capped: false, Display: strconv.Itoa(n)}
}

var (
	ErrInvalidMarker = errors.New("up_to must be a notification id")
	ErrNotFound      = errors.New("no such notification")
)

// 标识新写入或聚合更新的通知及其接收者
type Notice struct {
	ID, Recipient, PostID int64
	CommentID             *int64
	Kind, Actor           string
	ActorCount            int
}

type Repository interface {
	StoreLike(ctx context.Context, a LikeArgs) (*Notice, error)
	StoreComment(ctx context.Context, a CommentArgs) ([]Notice, error)
	StoreFollow(ctx context.Context, a FollowArgs) (*Notice, error)
	Publish(ctx context.Context, user int64, e live.Event) error
	Since(ctx context.Context, user, after int64) ([]Notification, error)
	List(ctx context.Context, user, before int64, count int) ([]Notification, error)
	Unread(ctx context.Context, user int64, limit int) (int, error)
	Read(ctx context.Context, user, upTo int64) error
	ReadAll(ctx context.Context, user int64) error
	ReadOne(ctx context.Context, user, id int64) error
}

type Service struct{ repo Repository }

func NewService(repo Repository) *Service { return &Service{repo: repo} }

// 处理点赞任务，先保存通知，再向作者推送
func (s *Service) RunLike(ctx context.Context, payload []byte) error {
	var a LikeArgs
	if err := json.Unmarshal(payload, &a); err != nil {
		return err
	}
	notice, err := s.repo.StoreLike(ctx, a)
	if err != nil || notice == nil {
		return err
	}
	s.announce(ctx, *notice)
	return nil
}

// 处理评论/回复/@提及任务，先持久化通知，再推送实时事件
func (s *Service) RunComment(ctx context.Context, payload []byte) error {
	var a CommentArgs
	if err := json.Unmarshal(payload, &a); err != nil {
		return err
	}
	notices, err := s.repo.StoreComment(ctx, a)
	if err != nil {
		return err
	}
	for _, n := range notices {
		s.announce(ctx, n)
	}
	return nil
}

// 处理关注任务，先持久化通知，再向被关注者推送实时事件
func (s *Service) RunFollow(ctx context.Context, payload []byte) error {
	var a FollowArgs
	if err := json.Unmarshal(payload, &a); err != nil {
		return err
	}
	notice, err := s.repo.StoreFollow(ctx, a)
	if err != nil || notice == nil {
		return err
	}
	s.announce(ctx, *notice)
	return nil
}

func (s *Service) announce(ctx context.Context, n Notice) {
	// 实时投递失败时可在重连后从数据库补发
	ctx, cancel := context.WithTimeout(ctx, 250*time.Millisecond)
	defer cancel()
	e := event(n.ID, n.Kind, n.Actor, n.PostID, n.CommentID, n.ActorCount)
	if err := s.repo.Publish(ctx, n.Recipient, e); err != nil {
		slog.Warn("a notification was not announced", "id", n.ID, "error", err)
	}
}

// 将通知转换成流事件
func event(id int64, kind, actor string, post int64, comment *int64, actorCount int) live.Event {
	body := map[string]any{"actor": actor}
	if post > 0 {
		body["post_id"] = post
	}
	if comment != nil {
		body["comment_id"] = *comment
	}
	if actorCount > 1 {
		body["actor_count"] = actorCount
	}
	data, _ := json.Marshal(body)
	return live.Event{ID: id, Kind: kind, Data: data}
}

// 把指定 ID 之后的通知按时间顺序转成事件
func (s *Service) Since(ctx context.Context, user, after int64) ([]live.Event, error) {
	notes, err := s.repo.Since(ctx, user, after)
	if err != nil {
		return nil, err
	}
	events := make([]live.Event, 0, len(notes))
	for _, n := range notes {
		events = append(events, event(n.ID, n.Kind, n.Actor, n.PostID, n.CommentID, n.ActorCount))
	}
	return events, nil
}

func (s *Service) List(ctx context.Context, user int64, q pagination.Query) (Page, error) {
	before, count := q.Bounds()
	rows, err := s.repo.List(ctx, user, before, count)
	if err != nil {
		return Page{}, err
	}
	items, next := pagination.Split(q, rows, func(n Notification) int64 { return n.ID })
	return Page{Notifications: items, NextCursor: next}, nil
}

func (s *Service) Unread(ctx context.Context, user int64) (int, error) {
	return s.repo.Unread(ctx, user, MaxUnread)
}

func (s *Service) UnreadSummary(ctx context.Context, user int64) (UnreadCount, error) {
	n, err := s.Unread(ctx, user)
	if err != nil {
		return UnreadCount{}, err
	}
	return FormatUnread(n), nil
}

func (s *Service) Read(ctx context.Context, user, upTo int64) error {
	if upTo < 1 {
		return ErrInvalidMarker
	}
	return s.repo.Read(ctx, user, upTo)
}

func (s *Service) ReadAll(ctx context.Context, user int64) error {
	return s.repo.ReadAll(ctx, user)
}

func (s *Service) ReadOne(ctx context.Context, user, id int64) error {
	if id < 1 {
		return ErrNotFound
	}
	return s.repo.ReadOne(ctx, user, id)
}
