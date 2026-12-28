package notify

import (
	"context"
	"errors"
	"testing"

	"github.com/fwy-dev/WispFeed/internal/live"
)

type notificationStore struct {
	Repository
	notice     *Notice
	notices    []Notice
	storeErr   error
	recipients []int64
	events     []live.Event
}

func (r *notificationStore) StoreLike(context.Context, LikeArgs) (*Notice, error) {
	return r.notice, r.storeErr
}
func (r *notificationStore) StoreComment(context.Context, CommentArgs) ([]Notice, error) {
	return r.notices, r.storeErr
}
func (r *notificationStore) Publish(_ context.Context, user int64, event live.Event) error {
	r.recipients = append(r.recipients, user)
	r.events = append(r.events, event)
	return errors.New("Redis is unavailable")
}

func TestServiceNotificationDelivery(t *testing.T) {
	repo := &notificationStore{storeErr: errors.New("write failed")}
	svc := NewService(repo)
	payload := []byte(`{"liker":2,"post":7}`)
	if err := svc.RunLike(t.Context(), payload); !errors.Is(err, repo.storeErr) || len(repo.events) != 0 {
		t.Fatalf("failed persistence: %v events=%v", err, repo.events)
	}
	repo.storeErr = nil
	repo.notice = &Notice{ID: 42, Recipient: 1, PostID: 7, Kind: Like, Actor: "bob"}
	if err := svc.RunLike(t.Context(), payload); err != nil {
		t.Fatalf("retry after publish failure: %v", err)
	}
	repo.notice = nil // 重复任务
	if err := svc.RunLike(t.Context(), payload); err != nil {
		t.Fatal(err)
	}
	if len(repo.events) != 1 || repo.recipients[0] != 1 || repo.events[0].ID != 42 || string(repo.events[0].Data) != `{"actor":"bob","post_id":7}` {
		t.Fatalf("recipients=%v events=%v", repo.recipients, repo.events)
	}

	cid := int64(9)
	repo.notices = []Notice{
		{ID: 43, Recipient: 2, PostID: 7, CommentID: &cid, Kind: Reply, Actor: "carol"},
		{ID: 44, Recipient: 1, PostID: 7, CommentID: &cid, Kind: Comment, Actor: "carol"},
	}
	if err := svc.RunComment(t.Context(), []byte(`{"comment":9}`)); err != nil {
		t.Fatal(err)
	}
	if len(repo.events) != 3 || repo.events[1].Kind != Reply || repo.events[2].Kind != Comment {
		t.Fatalf("comment events: %+v", repo.events)
	}
}

func TestFormatUnreadCap(t *testing.T) {
	for _, tc := range []struct {
		in   int
		want UnreadCount
	}{
		{-5, UnreadCount{Unread: 0, Capped: false, Display: "0"}},
		{0, UnreadCount{Unread: 0, Capped: false, Display: "0"}},
		{1, UnreadCount{Unread: 1, Capped: false, Display: "1"}},
		{99, UnreadCount{Unread: 99, Capped: false, Display: "99"}},
		{100, UnreadCount{Unread: 100, Capped: true, Display: "99+"}},
		{250, UnreadCount{Unread: 100, Capped: true, Display: "99+"}},
	} {
		if got := FormatUnread(tc.in); got != tc.want {
			t.Errorf("FormatUnread(%d) = %+v, want %+v", tc.in, got, tc.want)
		}
	}
}
