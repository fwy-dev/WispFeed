package notify_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/fwy-dev/WispFeed/internal/apitest"
	"github.com/fwy-dev/WispFeed/internal/jobs"
	"github.com/fwy-dev/WispFeed/internal/notify"
	"github.com/fwy-dev/WispFeed/internal/timeline"
)

func TestPerItemReadFollowAndMentionNotifications(t *testing.T) {
	cfg := apitest.New(t, 1000)
	h := cfg.Router(t.Context())
	nSvc := notify.NewService(notify.NewRepository(cfg.DB, cfg.Redis))
	worker := jobs.NewWorker(cfg.DB)
	worker.Handle(timeline.FanOut, cfg.Timelines.RunFanOut)
	worker.Handle(notify.Like, nSvc.RunLike)
	worker.Handle(notify.Comment, nSvc.RunComment)
	worker.Handle(notify.Follow, nSvc.RunFollow)

	req := func(method, path, token, body string, want int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(body))
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s %s: got %d (%s), want %d", method, path, w.Code, w.Body.String(), want)
		}
		return w
	}
	signup := func(handle string) string {
		t.Helper()
		var out struct{ Token string }
		json.Unmarshal(req("POST", "/users", "", fmt.Sprintf(`{"handle":%q,"password":"test password"}`, handle), 201).Body.Bytes(), &out)
		return out.Token
	}
	settle := func() {
		t.Helper()
		for {
			ok, err := worker.RunOne(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			if !ok {
				return
			}
		}
	}

	alice, bob, carol := signup("alice"), signup("bob"), signup("carol")

	// Bob 关注 Alice（重复关注和取关再关注去重），Alice 收到 1 条 follow 通知
	req("POST", "/users/alice/follow", bob, "", 204)
	req("POST", "/users/alice/follow", bob, "", 204)
	// Alice 发帖，Bob 评论并 @carol 与 @alice（alice 已收 comment，不应重复收 mention；carol 收 mention）
	var post struct{ ID int64 }
	json.Unmarshal(req("POST", "/posts", alice, `{"body":"hello mentions"}`, 201).Body.Bytes(), &post)
	req("POST", fmt.Sprintf("/posts/%d/comments", post.ID), bob, `{"body":"hi @carol and @alice check mail@carol.com"}`, 201)
	// Carol 给帖子点赞，Alice 再多一条 like 通知（此时 Alice 有 3 条未读：like, comment, follow）
	req("POST", fmt.Sprintf("/posts/%d/like", post.ID), carol, "", 204)
	settle()

	// Carol 收到 1 条来自 bob 的 mention 通知
	var carolPage notify.Page
	json.Unmarshal(req("GET", "/notifications", carol, "", 200).Body.Bytes(), &carolPage)
	if len(carolPage.Notifications) != 1 || carolPage.Notifications[0].Kind != notify.Mention || carolPage.Notifications[0].Actor != "bob" {
		t.Fatalf("carol mention 通知异常: %+v", carolPage.Notifications)
	}

	// Alice 收到 3 条未读通知：like(最新)、comment、follow(最早)
	var alicePage notify.Page
	json.Unmarshal(req("GET", "/notifications", alice, "", 200).Body.Bytes(), &alicePage)
	if len(alicePage.Notifications) != 3 {
		t.Fatalf("alice 通知数 = %d, want 3 (%+v)", len(alicePage.Notifications), alicePage.Notifications)
	}
	var kinds []string
	for _, n := range alicePage.Notifications {
		kinds = append(kinds, n.Kind)
		if !n.Unread {
			t.Fatalf("新通知应为未读: %+v", n)
		}
	}
	if !slices.Equal(kinds, []string{notify.Like, notify.Comment, notify.Follow}) {
		t.Fatalf("alice 通知类型顺序 = %v", kinds)
	}

	// 逐条已读：单独把最新的 like 通知标为已读，旧的 comment 和 follow 仍保持未读！
	newestID := alicePage.Notifications[0].ID
	req("PUT", fmt.Sprintf("/notifications/%d/read", newestID), bob, "", 404) // 他人不可标记
	req("PUT", fmt.Sprintf("/notifications/%d/read", newestID), alice, "", 204)

	var unread notify.UnreadCount
	json.Unmarshal(req("GET", "/notifications/unread", alice, "", 200).Body.Bytes(), &unread)
	if unread.Unread != 2 || unread.Display != "2" {
		t.Fatalf("逐条已读后未读数错误: %+v", unread)
	}
	json.Unmarshal(req("GET", "/notifications", alice, "", 200).Body.Bytes(), &alicePage)
	if alicePage.Notifications[0].Unread || alicePage.Notifications[0].ReadAt == nil || !alicePage.Notifications[1].Unread || !alicePage.Notifications[2].Unread {
		t.Fatalf("逐条已读不应影响更早的未读通知: %+v", alicePage.Notifications)
	}

	// 全部已读
	req("POST", "/notifications/read", alice, `{"all":true}`, 204)
	json.Unmarshal(req("GET", "/notifications/unread", alice, "", 200).Body.Bytes(), &unread)
	if unread.Unread != 0 {
		t.Fatalf("全部已读后未读数应为 0: %+v", unread)
	}
}

func TestLikeNotificationAggregation(t *testing.T) {
	cfg := apitest.New(t, 1000)
	ctx := t.Context()
	h := cfg.Router(ctx)
	ns := notify.NewService(notify.NewRepository(cfg.DB, cfg.Redis))
	w := jobs.NewWorker(cfg.DB)
	w.Handle(timeline.FanOut, cfg.Timelines.RunFanOut)
	w.Handle(notify.Like, ns.RunLike)

	req := func(method, path, token, body string, want int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequestWithContext(ctx, method, path, strings.NewReader(body))
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		rw := httptest.NewRecorder()
		h.ServeHTTP(rw, r)
		if rw.Code != want {
			t.Fatalf("%s %s: got %d (%s), want %d", method, path, rw.Code, rw.Body.String(), want)
		}
		for {
			ok, err := w.RunOne(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if !ok {
				break
			}
		}
		return rw
	}
	signup := func(handle string) string {
		t.Helper()
		var out struct{ Token string }
		json.Unmarshal(req("POST", "/users", "", fmt.Sprintf(`{"handle":%q,"password":"test password"}`, handle), 201).Body.Bytes(), &out)
		return out.Token
	}

	alice, bob, carol, dave, eve := signup("alice"), signup("bob"), signup("carol"), signup("dave"), signup("eve")
	req("POST", "/posts", alice, `{"body":"viral video"}`, 201)

	// bob、carol、dave 依次点赞，自动折叠为 1 条未读聚合通知
	req("POST", "/posts/1/like", bob, "", 204)
	req("POST", "/posts/1/like", carol, "", 204)
	req("POST", "/posts/1/like", dave, "", 204)
	// bob 重复触发任务应被 notification_like_actors 幂等过滤
	if err := ns.RunLike(ctx, []byte(`{"liker":2,"post":1}`)); err != nil {
		t.Fatal(err)
	}

	var page notify.Page
	json.Unmarshal(req("GET", "/notifications", alice, "", 200).Body.Bytes(), &page)
	if len(page.Notifications) != 1 {
		t.Fatalf("expected 1 aggregated notification, got %d (%+v)", len(page.Notifications), page.Notifications)
	}
	agg := page.Notifications[0]
	if agg.Actor != "dave" || agg.ActorCount != 3 || !slices.Equal(agg.RecentActors, []string{"dave", "carol", "bob"}) {
		t.Fatalf("unexpected aggregated notification: %+v", agg)
	}

	// 将该条标记已读后，eve 的新点赞应开启一条新的未读通知
	req("PUT", fmt.Sprintf("/notifications/%d/read", agg.ID), alice, "", 204)
	req("POST", "/posts/1/like", eve, "", 204)

	var page2 notify.Page
	json.Unmarshal(req("GET", "/notifications", alice, "", 200).Body.Bytes(), &page2)
	if len(page2.Notifications) != 2 || page2.Notifications[0].Actor != "eve" || page2.Notifications[0].ActorCount != 1 || !page2.Notifications[0].Unread || page2.Notifications[1].Unread {
		t.Fatalf("expected fresh unread notification after read: %+v", page2.Notifications)
	}
}
