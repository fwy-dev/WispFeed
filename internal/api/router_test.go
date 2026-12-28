package api_test

import (
	"bufio"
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
	"github.com/fwy-dev/WispFeed/internal/ratelimit"
)

func request(t *testing.T, h http.Handler, method, path, token, body string, want int) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(body))
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != want {
		t.Fatalf("%s %s: got %d, want %d", method, path, w.Code, want)
	}
	return w
}

func signup(t *testing.T, h http.Handler, handle string) string {
	t.Helper()
	w := request(t, h, "POST", "/users", "", fmt.Sprintf(`{"handle":%q,"password":"test password"}`, handle), 201)
	var out struct{ Token string }
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || out.Token == "" {
		t.Fatalf("missing signup token: %v", err)
	}
	return out.Token
}

func TestPublicAPI(t *testing.T) {
	cfg := apitest.New(t, 1000)
	h := cfg.Router(t.Context())
	alice := signup(t, h, "alice")
	for _, route := range []string{
		"GET /me", "GET /me/likes", "PATCH /me", "POST /me/password", "POST /me/avatar", "DELETE /me/avatar",
		"GET /feed", "GET /live", "POST /logout/all",
		"GET /notifications", "GET /notifications/unread", "POST /notifications/read", "PUT /notifications/1/read",
		"DELETE /posts/1", "DELETE /media/1", "POST /media/upload",
		"POST /uploads/init", "GET /uploads/00000000-0000-0000-0000-000000000000",
		"PUT /uploads/00000000-0000-0000-0000-000000000000/parts/1",
		"POST /uploads/00000000-0000-0000-0000-000000000000/complete",
		"DELETE /uploads/00000000-0000-0000-0000-000000000000",
		"POST /posts",
		"POST /posts/1/comments", "DELETE /comments/1",
		"POST /posts/1/like", "DELETE /posts/1/like",
		"POST /users/alice/follow", "DELETE /users/alice/follow",
	} {
		method, path, _ := strings.Cut(route, " ")
		w := request(t, h, method, path, "", "", 401)
		if w.Body.String() != "{\"error\":\"missing bearer token\"}\n" || len(w.Header().Values("RateLimit")) != 1 {
			t.Errorf("%s: expected only the IP limit and the missing token error", route)
		}
	}
	for _, path := range []string{"/explore", "/explore/likes", "/explore/hot", "/explore/videos", "/suggestions", "/users/alice", "/users/alice/posts", "/users/alice/following", "/users/alice/followers"} {
		w := request(t, h, "GET", path, "", "", 200)
		if w.Header().Get("Vary") != "Authorization" {
			t.Errorf("%s: expected Vary: Authorization", path)
		}
		request(t, h, "GET", path, "invalid", "", 401)
	}
	request(t, h, "GET", "/posts/1", "", "", 404)
	request(t, h, "GET", "/posts/1", "invalid", "", 401)
	request(t, h, "GET", "/me", "invalid", "", 401)
	w := request(t, h, "GET", "/me", alice, "", 200)
	if got := w.Body.String(); got != "{\"handle\":\"alice\",\"id\":1}\n" || w.Header().Get("Content-Type") != "application/json" {
		t.Errorf("unexpected /me response: %q", got)
	}
	request(t, h, "GET", "/users/alice%2Fposts", "", "", 404)
	request(t, h, "GET", "/feed?cursor=bad", alice, "", 400)
	request(t, h, "POST", "/posts", alice, strings.Repeat(" ", 1<<20)+`{"body":"too late"}`, 400)
	request(t, h, "POST", "/posts/bad/like", alice, "", 404)
	request(t, h, "HEAD", "/me", alice, "", 200)
	for _, path := range []string{"/feed/", "/metrics", "/healthz", "/readyz", "/debug/pprof/"} {
		request(t, h, "GET", path, alice, "", 404)
	}
	for path, want := range map[string]string{"/feed": "GET, HEAD", "/posts/1/like": "DELETE, POST"} {
		w := request(t, h, "PUT", path, alice, "", 405)
		if got := w.Header().Get("Allow"); got != want {
			t.Errorf("PUT %s: Allow %q, want %q", path, got, want)
		}
	}
}

// 配额耗尽后必须在写标记和业务处理之前中止
func TestWriteGuards(t *testing.T) {
	cfg := apitest.New(t, 1000)
	cfg.PerUser = ratelimit.New("user", 1, 1)
	h := cfg.Router(t.Context())
	alice, bob := signup(t, h, "alice"), signup(t, h, "bob")
	request(t, h, "GET", "/users/alice", alice, "", 200) // 可选鉴权不消耗用户配额
	request(t, h, "GET", "/me", alice, "", 200)
	w := request(t, h, "POST", "/posts", alice, `{"body":"blocked"}`, 429)
	if w.Header().Get("Retry-After") == "" || len(w.Header().Values("RateLimit")) != 2 {
		t.Fatal("expected retry advice and both rate limits")
	}
	request(t, h, "POST", "/posts", bob, `{"body":"allowed"}`, 201)
	var n int
	if err := cfg.DB.WithContext(t.Context()).Raw("select count(*) from posts").Row().Scan(&n); err != nil || n != 1 {
		t.Fatalf("expected exactly one post, got %d: %v", n, err)
	}
	for key, want := range map[string]int64{"wrote:1": 0, "wrote:2": 1} {
		if got, err := cfg.Redis.Exists(t.Context(), key).Result(); err != nil || got != want {
			t.Errorf("exists %s = %d, want %d: %v", key, got, want, err)
		}
	}
}

func TestLiveThroughRouter(t *testing.T) {
	cfg := apitest.New(t, 1000)
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	h := cfg.Router(ctx)
	alice := signup(t, h, "alice")
	signup(t, h, "bob")
	request(t, h, "POST", "/posts", alice, `{"body":"hello"}`, 201)
	if err := cfg.DB.WithContext(ctx).Exec(`insert into notifications (user_id,kind,actor_id,post_id) values (1,'like',2,1)`).Error; err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(h)
	defer srv.Close()
	req, err := http.NewRequestWithContext(t.Context(), "GET", srv.URL+"/live", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+alice)
	req.Header.Set("Last-Event-ID", "0")
	client := srv.Client()
	client.Timeout = 5 * time.Second
	res, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != 200 || res.Header.Get("Content-Type") != "text/event-stream" || res.Header.Get("X-Accel-Buffering") != "no" {
		t.Fatalf("unexpected stream response: %d %v", res.StatusCode, res.Header)
	}
	lines := bufio.NewScanner(res.Body)
	expect := func(want ...string) {
		t.Helper()
		for _, s := range want {
			if !lines.Scan() || lines.Text() != s {
				t.Fatalf("got %q, want %q: %v", lines.Text(), s, lines.Err())
			}
		}
	}
	expect(": connected", "", "id: 1", "event: like", `data: {"actor":"bob","post_id":1}`, "")
	cfg.Hub.Deliver(1, live.Event{Kind: "post", Data: []byte(`{"post_id":2}`)})
	expect("event: post", `data: {"post_id":2}`, "")
	stop()
	if lines.Scan() || lines.Err() != nil {
		t.Fatalf("expected EOF on shutdown, got %q: %v", lines.Text(), lines.Err())
	}
	if cfg.Hub.Open() != 0 {
		t.Fatal("stream left registered after shutdown")
	}
}

func TestIPLimitBeforeAuth(t *testing.T) {
	cfg := apitest.New(t, 1000)
	cfg.PerIP = ratelimit.New("ip", 1, 1)
	h := cfg.Router(t.Context())
	request(t, h, "GET", "/me", "", "", 401)
	w := request(t, h, "GET", "/me", "", "", 429)
	if len(w.Header().Values("RateLimit")) != 1 || w.Header().Get("Retry-After") == "" {
		t.Fatal("expected IP limit headers")
	}
}

func TestPathCompatibility(t *testing.T) {
	cfg := apitest.New(t, 1000)
	h := cfg.Router(t.Context())
	signup(t, h, "alice")
	request(t, h, "GET", "/us%65rs/alice", "", "", 200)
	request(t, h, "GET", "/f%65ed", "", "", 401)
	for path, want := range map[string]string{
		"/users//alice":       "/users/alice",
		"/users/./alice?q=1":  "/users/alice?q=1",
		"/users/bob/../alice": "/users/alice",
	} {
		w := request(t, h, "GET", path, "", "", 307)
		if got := w.Header().Get("Location"); got != want {
			t.Errorf("GET %s redirects to %q, want %q", path, got, want)
		}
	}
	// 先重定向非规范写路径，避免副作用
	request(t, h, "POST", "/users//alice/follow", "", "", 307)
}

// 预占两个任务 ID，模拟数据库入队失败
func TestWritesRollBackOnEnqueueFailure(t *testing.T) {
	cfg := apitest.New(t, 1000)
	h := cfg.Router(t.Context())
	alice, bob := signup(t, h, "alice"), signup(t, h, "bob")
	db := cfg.DB.WithContext(t.Context())
	if err := db.Exec(`insert into jobs (id, kind, payload) overriding system value
		values (1, 'reserved', '{}'), (2, 'reserved', '{}')`).Error; err != nil {
		t.Fatal(err)
	}

	request(t, h, "POST", "/posts", alice, `{"body":"must roll back"}`, 500)
	var id int64
	if err := db.Raw("insert into posts (user_id, body) values (1, 'kept') returning id").Row().Scan(&id); err != nil {
		t.Fatal(err)
	}
	request(t, h, "POST", fmt.Sprintf("/posts/%d/like", id), bob, "", 500)
	for table, want := range map[string]int64{"posts": 1, "likes": 0, "like_deltas": 0, "jobs": 2} {
		var got int64
		if err := db.Table(table).Count(&got).Error; err != nil || got != want {
			t.Errorf("%s after rollback: got %d, want %d, err %v", table, got, want, err)
		}
	}
}

func TestEmptyListsAndDatabaseErrors(t *testing.T) {
	cfg := apitest.New(t, 1000)
	h := cfg.Router(t.Context())
	token := signup(t, h, "alice")
	for path, field := range map[string]string{
		"/explore": "posts", "/explore/likes": "posts", "/explore/hot": "posts", "/explore/videos": "posts",
		"/feed": "posts", "/me/likes": "posts", "/users/alice/posts": "posts",
		"/users/alice/following": "users", "/users/alice/followers": "users",
		"/notifications": "notifications", "/suggestions": "users",
	} {
		w := request(t, h, "GET", path, token, "", 200)
		var page map[string]json.RawMessage
		if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil || string(page[field]) != "[]" {
			t.Errorf("%s: expected empty %s array, got %s", path, field, w.Body)
		}
	}
	request(t, h, "POST", "/users", "", `{"handle":"alice","password":"test password"}`, 409)
	request(t, h, "POST", "/posts/999/like", token, "", 404)
	request(t, h, "GET", "/users/missing", token, "", 404)
	request(t, h, "POST", "/users/missing/follow", token, "", 404)
}
