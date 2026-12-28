package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/fwy-dev/WispFeed/internal/apitest"
	"github.com/fwy-dev/WispFeed/internal/live"
	"github.com/fwy-dev/WispFeed/internal/messages"
	"github.com/fwy-dev/WispFeed/internal/platform/testdb"
	"github.com/fwy-dev/WispFeed/internal/ratelimit"
	"github.com/fwy-dev/WispFeed/internal/users"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/redis/go-redis/v9"
)

func TestPrivateMessages(t *testing.T) {
	cfg := apitest.New(t, 1000)
	h := cfg.Router(t.Context())
	a, b, c := signup(t, h, "alice"), signup(t, h, "bob"), signup(t, h, "carol")
	for _, route := range []string{"/messages", "/messages/2", "/messages/unread"} {
		request(t, h, "GET", route, "", "", 401)
	}
	request(t, h, "POST", "/messages/1", "", "{}", 401)
	request(t, h, "PUT", "/messages/1/read", "", "{}", 401)
	request(t, h, "GET", "/messages/1", a, "", 400)
	request(t, h, "GET", "/messages/99999", a, "", 404)
	send := func(token string, peer int, key, body string, status int) int64 {
		t.Helper()
		res := request(t, h, "POST", fmt.Sprintf("/messages/%d", peer), token, fmt.Sprintf(`{"client_id":%q,"body":%q,"sender_id":3}`, key, body), status)
		if status >= 400 {
			return 0
		}
		var m messages.Message
		if err := json.Unmarshal(res.Body.Bytes(), &m); err != nil || m.ID <= 0 || m.SenderID == 3 || m.RecipientID != int64(peer) {
			t.Fatal(res.Body.String())
		}
		return m.ID
	}
	send(a, 1, "key", "hi", 400)
	send(a, 2, "key", "   ", 400)
	send(a, 2, "key", strings.Repeat("字", 1001), 400)
	send(a, 2, "", "hi", 400)
	first := send(a, 2, "once", "私信一", 201)
	if send(a, 2, "once", "私信一", 200) != first {
		t.Fatal("retry duplicated")
	}
	send(a, 2, "once", "其他内容", 409)
	send(a, 3, "once", "私信一", 409)
	send(a, 2, "twice", "私信二", 403)
	request(t, h, "POST", "/users/bob/follow", a, "", 204)
	request(t, h, "POST", "/users/alice/follow", b, "", 204)
	second := send(a, 2, "twice", "私信二", 201)
	send(b, 1, "once", "收到", 201)
	check := func(who string, n int) {
		t.Helper()
		w := request(t, h, "GET", "/messages/unread", who, "", 200)
		if !strings.Contains(w.Header().Get("Cache-Control"), "no-store") || strings.TrimSpace(w.Body.String()) != fmt.Sprintf(`{"unread":%d}`, n) {
			t.Fatalf("unread %s want %d", w.Body.String(), n)
		}
	}
	check(b, 2)
	check(a, 1)
	check(c, 0)
	for _, path := range []string{"/messages", "/messages/1", "/messages/2"} {
		w := request(t, h, "GET", path, c, "", 200)
		if strings.Contains(w.Body.String(), `"body"`) {
			t.Fatal("leaked message", path)
		}
	}
	request(t, h, "PUT", "/messages/1/read", c, `{"up_to":500}`, 204)
	check(b, 2)
	thread := request(t, h, "GET", "/messages/1?limit=2", b, "", 200)
	var history struct {
		Messages []messages.Message
		Next     int64 `json:"next_cursor"`
	}
	if err := json.Unmarshal(thread.Body.Bytes(), &history); err != nil || len(history.Messages) != 2 || history.Next != second || history.Messages[0].Body != "收到" {
		t.Fatal(thread.Body.String())
	}
	older := request(t, h, "GET", fmt.Sprintf("/messages/1?cursor=%d", second), b, "", 200)
	if !strings.Contains(older.Body.String(), "私信一") || strings.Contains(older.Body.String(), "私信二") {
		t.Fatal(older.Body.String())
	}
	request(t, h, "PUT", "/messages/1/read", b, `{"up_to":0}`, 400)
	for range 2 {
		request(t, h, "PUT", "/messages/1/read", b, fmt.Sprintf(`{"up_to":%d}`, first), 204)
	}
	check(b, 1)
	inbox := request(t, h, "GET", "/messages", b, "", 200)
	var data struct {
		Convs []messages.Conversation `json:"conversations"`
	}
	if err := json.Unmarshal(inbox.Body.Bytes(), &data); err != nil || len(data.Convs) != 1 || data.Convs[0].ID != 1 || data.Convs[0].Handle != "alice" || !data.Convs[0].Mine || data.Convs[0].Unread != 1 {
		t.Fatal(inbox.Body.String())
	}
	request(t, h, "PATCH", "/me", a, `{"handle":"alice2"}`, 200)
	if !strings.Contains(request(t, h, "GET", "/messages/1", b, "", 200).Body.String(), "alice2") {
		t.Fatal("rename lost thread")
	}
	request(t, h, "PUT", "/messages/1/read", b, fmt.Sprintf(`{"up_to":%d}`, second), 204)
	check(b, 0)
	check(a, 1)

	// 只有 Alice 关注 Carol 时，双方仍各有一次首次发送机会。
	request(t, h, "POST", "/users/carol/follow", a, "", 204)
	for _, pair := range []struct{ token, path string }{{a, "/messages/3"}, {c, "/messages/1"}} {
		request(t, h, "POST", pair.path, pair.token, `{"client_id":"one","body":"你好"}`, 201)
		request(t, h, "POST", pair.path, pair.token, `{"client_id":"two","body":"再见"}`, 403)
	}
}

func TestMessagePermissions(t *testing.T) {
	cfg := apitest.New(t, 1000)
	h := cfg.Router(t.Context())
	a, b := signup(t, h, "alice"), signup(t, h, "bob")
	const first = `{"client_id":"first","body":"你好"}`
	const next = `{"client_id":"next","body":"在吗"}`
	check := func(token, path string, allowed bool) {
		t.Helper()
		for _, url := range []string{path + "?limit=1", "/messages"} {
			w := request(t, h, "GET", url, token, "", 200)
			var data struct {
				messages.SendPermission
				Conversations []messages.SendPermission
			}
			if err := json.Unmarshal(w.Body.Bytes(), &data); err != nil {
				t.Fatal(err)
			}
			if url == "/messages" {
				if len(data.Conversations) != 1 {
					t.Fatal(w.Body.String())
				}
				data.SendPermission = data.Conversations[0]
			}
			if data.CanSend != allowed || (!allowed && data.SendRestriction != "mutual_follow_required") ||
				(allowed && data.SendRestriction != "") || !strings.Contains(w.Body.String(), `"can_send"`) {
				t.Fatalf("%s want can_send=%t, got %s", url, allowed, w.Body.String())
			}
		}
	}
	request(t, h, "POST", "/messages/2", a, first, 201)
	check(a, "/messages/2", false)
	check(b, "/messages/1", true)
	request(t, h, "POST", "/messages/1", b, first, 201)
	request(t, h, "POST", "/messages/1", b, next, 403)
	if err := cfg.DB.Exec("update direct_messages set created_at=now()-interval '2 days'").Error; err != nil {
		t.Fatal(err)
	}
	checkEvents := watchMessageEvents(t, cfg.Redis)
	request(t, h, "POST", "/users/bob/follow", a, "", 204)
	check(a, "/messages/2", false)
	check(b, "/messages/1", false)
	request(t, h, "POST", "/messages/2", a, next, 403)
	request(t, h, "POST", "/messages/1", b, next, 403)
	request(t, h, "POST", "/users/alice/follow", b, "", 204)
	request(t, h, "POST", "/users/alice/follow", b, "", 204)
	checkEvents("dm_permission", 1)
	check(a, "/messages/2", true)
	check(b, "/messages/1", true)
	sent := request(t, h, "POST", "/messages/2", a, next, 201)
	checkEvents("dm", 1)
	request(t, h, "DELETE", "/users/alice/follow", b, "", 204)
	request(t, h, "DELETE", "/users/alice/follow", b, "", 204)
	check(a, "/messages/2", false)
	retry := request(t, h, "POST", "/messages/2", a, next, 200)
	if retry.Body.String() != sent.Body.String() {
		t.Fatal("lost response retry changed the original message")
	}
	checkEvents("dm_permission", 1)
	request(t, h, "POST", "/messages/2", a, `{"client_id":"next","body":"改写"}`, 409)
	request(t, h, "POST", "/messages/1", b, next, 403)
	request(t, h, "DELETE", "/users/bob/follow", a, "", 204)
	denied := request(t, h, "POST", "/messages/2", a, `{"client_id":"more","body":"再见"}`, 403)
	if !strings.Contains(denied.Body.String(), "mutual_follow_required") {
		t.Fatal(denied.Body.String())
	}
	request(t, h, "POST", "/users/alice/follow", b, "", 204)
	request(t, h, "POST", "/users/bob/follow", a, "", 204)
	check(b, "/messages/1", true)
	request(t, h, "POST", "/messages/1", b, next, 201)
}

// 以同频道的结束标记代替等待固定时长，检查已完成请求发布的全部事件。
func watchMessageEvents(t *testing.T, rdb *redis.Client) func(string, int) {
	t.Helper()
	sub := rdb.Subscribe(t.Context(), "live")
	t.Cleanup(func() { sub.Close() })
	if _, err := sub.Receive(t.Context()); err != nil {
		t.Fatal(err)
	}
	return func(kind string, perUser int) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		defer cancel()
		if err := live.Publish(ctx, rdb, 0, live.Event{Kind: "end"}); err != nil {
			t.Fatal(err)
		}
		var counts [3]int
		for {
			msg, err := sub.ReceiveTimeout(ctx, 3*time.Second)
			if err != nil {
				t.Fatal(err)
			}
			var event struct {
				User int
				live.Event
			}
			if err := json.Unmarshal([]byte(msg.(*redis.Message).Payload), &event); err != nil {
				t.Fatal(err)
			}
			if event.Kind == "end" {
				break
			}
			if event.Kind != kind || event.ID != 0 || event.User < 1 || event.User > 2 ||
				string(event.Data) != fmt.Sprintf(`{"peer_id":%d}`, 3-event.User) {
				t.Fatalf("unexpected event %+v", event)
			}
			counts[event.User]++
		}
		if counts != [3]int{0, perUser, perUser} {
			t.Fatalf("%s counts %v, expected %d per user", kind, counts, perUser)
		}
	}
}

func postMessage(ctx context.Context, h http.Handler, token, key string) *httptest.ResponseRecorder {
	body := fmt.Sprintf(`{"client_id":%q,"body":"hello"}`, key)
	r := httptest.NewRequestWithContext(ctx, "POST", "/messages/2", strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestMessageConcurrency(t *testing.T) {
	for _, same := range []bool{false, true} {
		t.Run(fmt.Sprintf("same_key=%t", same), func(t *testing.T) {
			cfg := apitest.New(t, 1000)
			h1 := cfg.Router(t.Context())
			a, b := signup(t, h1, "alice"), signup(t, h1, "bob")
			cfg.DB = testdb.Open(t)
			cfg.Registry = prometheus.NewRegistry()
			cfg.Hub = live.NewHub()
			cfg.Timelines = nil
			h2 := cfg.Router(t.Context())
			checkEvents := watchMessageEvents(t, cfg.Redis)
			start := make(chan struct{})
			results := make(chan *httptest.ResponseRecorder, 20)
			for i := range 20 {
				go func() {
					key := "shared"
					if !same {
						key = fmt.Sprintf("k%d", i)
					}
					<-start
					results <- postMessage(t.Context(), []http.Handler{h1, h2}[i%2], a, key)
				}()
			}
			close(start)
			statuses := map[int]int{}
			var id int64
			for range 20 {
				w := <-results
				statuses[w.Code]++
				if w.Code == 201 || w.Code == 200 {
					var m messages.Message
					if err := json.Unmarshal(w.Body.Bytes(), &m); err != nil || m.ID <= 0 || (id != 0 && id != m.ID) {
						t.Errorf("inconsistent response %s", w.Body.String())
					}
					id = m.ID
				}
			}
			want := 403
			if same {
				want = 200
			}
			if statuses[201] != 1 || statuses[want] != 19 {
				t.Fatalf("unexpected statuses %v", statuses)
			}
			var count int
			if err := cfg.DB.Raw("select count(*) from direct_messages").Row().Scan(&count); err != nil || count != 1 {
				t.Fatalf("messages=%d err=%v", count, err)
			}
			if w := request(t, h2, "GET", "/messages/unread", b, "", 200); strings.TrimSpace(w.Body.String()) != `{"unread":1}` {
				t.Fatal(w.Body.String())
			}
			checkEvents("dm", 1)
		})
	}
}

func TestMessageRateLimit(t *testing.T) {
	cfg := apitest.New(t, 1000)
	cfg.PerUser = ratelimit.New("user", 1, 1)
	h := cfg.Router(t.Context())
	a := signup(t, h, "alice")
	signup(t, h, "bob")
	request(t, h, "POST", "/messages/2", a, `{"client_id":"a","body":"hi"}`, 201)
	request(t, h, "POST", "/messages/2", a, `{"client_id":"b","body":"hi"}`, 429)
}

func TestMessageWaitsForFollowChange(t *testing.T) {
	cfg := apitest.New(t, 1000)
	h := cfg.Router(t.Context())
	a, b := signup(t, h, "alice"), signup(t, h, "bob")
	request(t, h, "POST", "/users/bob/follow", a, "", 204)
	request(t, h, "POST", "/users/alice/follow", b, "", 204)
	request(t, h, "POST", "/messages/2", a, `{"client_id":"first","body":"hi"}`, 201)

	// 暂缓提交 B → A 的变更，确认 A → B 的发送确实在等同一把锁。
	for _, follow := range []bool{false, true} {
		t.Run(fmt.Sprintf("follow=%t", follow), func(t *testing.T) {
			if follow {
				request(t, h, "DELETE", "/users/alice/follow", b, "", 204)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			tx := cfg.DB.WithContext(ctx).Begin()
			defer tx.Rollback()
			repo := users.NewRepository(tx, nil)
			want := 403
			var err error
			if follow {
				_, err = repo.Follow(ctx, 2, 1)
				want = 201
			} else {
				_, _, err = repo.Unfollow(ctx, 2, 1)
			}
			if err != nil {
				t.Fatal(err)
			}
			done := make(chan *httptest.ResponseRecorder, 1)
			go func() { done <- postMessage(ctx, h, a, "more") }()
			for {
				var waiting bool
				err := tx.Raw(`select exists (select 1 from pg_locks where locktype='advisory'
					and not granted and pg_backend_pid()=any(pg_blocking_pids(pid)))`).Row().Scan(&waiting)
				if err != nil {
					t.Fatal(err)
				}
				if waiting {
					break
				}
				select {
				case w := <-done:
					t.Fatalf("send finished before commit: %d", w.Code)
				case <-time.After(5 * time.Millisecond):
				}
			}
			if err := tx.Commit().Error; err != nil {
				t.Fatal(err)
			}
			if w := <-done; w.Code != want {
				t.Fatalf("got %d, want %d", w.Code, want)
			}
		})
	}
}
