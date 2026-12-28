package likes_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/fwy-dev/WispFeed/internal/apitest"
	"github.com/fwy-dev/WispFeed/internal/auth"
	"github.com/fwy-dev/WispFeed/internal/jobs"
	"github.com/fwy-dev/WispFeed/internal/likes"
	"github.com/fwy-dev/WispFeed/internal/notify"
	"github.com/fwy-dev/WispFeed/internal/timeline"
	"gorm.io/gorm"
)

// 测试使用真实接口、数据库和任务处理器
type app struct {
	tokens *auth.Tokens
	t      *testing.T
	url    string
	db     *gorm.DB
	n      *notify.Service
	w      *jobs.Worker
}

func newApp(t *testing.T) *app {
	cfg := apitest.New(t, 1000)
	db := cfg.DB
	n := notify.NewService(notify.NewRepository(db, cfg.Redis))
	w := jobs.NewWorker(db)
	w.Handle(notify.Like, n.RunLike)
	w.Handle(timeline.FanOut, cfg.Timelines.RunFanOut)
	srv := httptest.NewServer(cfg.Router(t.Context()))
	t.Cleanup(srv.Close)
	return &app{tokens: cfg.Tokens, t: t, url: srv.URL, db: db, n: n, w: w}
}

// 发送请求并按需解码响应
func (a *app) do(method, path, token, body string, out any) int {
	req, err := http.NewRequest(method, a.url+path, strings.NewReader(body))
	if err != nil {
		a.t.Error(err)
		return 0
	}
	req.Header.Set("Authorization", "Bearer "+token)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		a.t.Error(err)
		return 0
	}
	defer res.Body.Close()
	if out != nil {
		if err := json.NewDecoder(res.Body).Decode(out); err != nil {
			a.t.Errorf("%s %s: %v", method, path, err)
		}
	}
	return res.StatusCode
}

// 校验请求的返回状态
func (a *app) must(want int, method, path, token, body string, out any) {
	a.t.Helper()
	if got := a.do(method, path, token, body, out); got != want {
		a.t.Fatalf("%s %s: status %d, want %d", method, path, got, want)
	}
}

// 注册用户并取得令牌
func (a *app) signUp(handle string) string {
	a.t.Helper()
	var out struct {
		Token string `json:"token"`
	}
	a.must(http.StatusCreated, "POST", "/users", "", fmt.Sprintf(`{"handle":%q,"password":"test password"}`, handle), &out)
	return out.Token
}

// 立即合并增量并执行后台任务
func (a *app) settle() {
	a.t.Helper()
	ctx := context.Background()
	if _, err := likes.NewRepository(a.db).Fold(ctx); err != nil {
		a.t.Fatal(err)
	}
	for {
		ok, err := a.w.RunOne(ctx)
		if err != nil {
			a.t.Fatal(err)
		}
		if !ok {
			return
		}
	}
}

// 查询单个数值
func (a *app) count(sql string) int {
	a.t.Helper()
	var n int
	if err := a.db.WithContext(context.Background()).Raw(sql).Row().Scan(&n); err != nil {
		a.t.Fatal(err)
	}
	return n
}

// 重复点赞只计一次
func TestLikeTwice(t *testing.T) {
	a := newApp(t)
	ann, bob := a.signUp("ann"), a.signUp("bob")
	a.must(http.StatusCreated, "POST", "/posts", ann, `{"body": "hello"}`, nil)

	a.must(http.StatusNoContent, "POST", "/posts/1/like", bob, "", nil)
	a.must(http.StatusNoContent, "POST", "/posts/1/like", bob, "", nil)
	a.settle()
	if n := a.count(`select likes_count from posts where id = 1`); n != 1 {
		t.Fatalf("two likes by one user: the count is %d, want 1", n)
	}
	a.must(http.StatusNoContent, "DELETE", "/posts/1/like", bob, "", nil)
	a.must(http.StatusNoContent, "DELETE", "/posts/1/like", bob, "", nil)
	a.settle()
	if n := a.count(`select likes_count from posts where id = 1`); n != 0 {
		t.Fatalf("after the unlike: the count is %d, want 0", n)
	}
	a.must(http.StatusNotFound, "POST", "/posts/2/like", bob, "", nil)
}

// 一百人各点赞两次，同时并发汇总
func TestLikeCrowd(t *testing.T) {
	a := newApp(t)
	a.must(http.StatusCreated, "POST", "/posts", a.signUp("ann"), `{"body": "hello"}`, nil)
	// 批量创建测试粉丝，避免并发点赞测试反复计算密码哈希。
	var ids []int64
	if err := a.db.Raw(`insert into users(handle,password_hash)
        select 'fan' || i, '!' from generate_series(1,100) i returning id`).Scan(&ids).Error; err != nil {
		t.Fatal(err)
	}
	if len(ids) != 100 {
		t.Fatalf("粉丝数 %d", len(ids))
	}
	var fans []string
	for _, id := range ids {
		token, err := a.tokens.Issue(id)
		if err != nil {
			t.Fatal(err)
		}
		fans = append(fans, token.Token)
	}

	var done atomic.Bool
	var crowd, folders sync.WaitGroup
	for range 2 {
		folders.Go(func() {
			for !done.Load() {
				if _, err := likes.NewRepository(a.db).Fold(context.Background()); err != nil {
					t.Error(err)
					return
				}
			}
		})
	}
	start := make(chan struct{})
	for _, fan := range fans {
		crowd.Go(func() {
			<-start
			for range 2 {
				if got := a.do("POST", "/posts/1/like", fan, "", nil); got != http.StatusNoContent {
					t.Errorf("a like answered %d", got)
				}
			}
		})
	}
	close(start)
	crowd.Wait()
	done.Store(true)
	folders.Wait()
	a.settle()

	if n := a.count(`select count(*) from likes`); n != 100 {
		t.Fatalf("%d likes, want 100", n)
	}
	if n := a.count(`select likes_count from posts where id = 1`); n != 100 {
		t.Fatalf("the count is %d, want 100", n)
	}
	if n := a.count(`select count(*) from like_deltas`); n != 0 {
		t.Fatalf("%d deltas are left, want none", n)
	}
}

// 重复执行点赞任务不能重复通知
func TestLikeJobTwice(t *testing.T) {
	a := newApp(t)
	ann, bob := a.signUp("ann"), a.signUp("bob")
	a.must(http.StatusCreated, "POST", "/posts", ann, `{"body": "hello"}`, nil)
	a.must(http.StatusNoContent, "POST", "/posts/1/like", bob, "", nil)
	a.must(http.StatusNoContent, "POST", "/posts/1/like", ann, "", nil)
	a.settle()

	// 再次执行已完成的任务
	if err := a.n.RunLike(context.Background(), []byte(`{"liker": 2, "post": 1}`)); err != nil {
		t.Fatalf("the second run failed: %v", err)
	}
	if n := a.count(`select count(*) from notifications`); n != 1 {
		t.Fatalf("%d notifications, want 1", n)
	}
}

// 创建一条帖子和来自不同用户的多条通知
func (a *app) crowded(n int) (ann string) {
	a.t.Helper()
	ann = a.signUp("ann")
	a.must(http.StatusCreated, "POST", "/posts", ann, `{"body": "hello"}`, nil)
	err := a.db.WithContext(context.Background()).Exec(`
		with fans as (
			insert into users (handle, password_hash)
			select 'fan' || i, '!' from generate_series(1, ?::int) i
			returning id
		)
		insert into notifications (user_id, kind, actor_id, post_id)
		select 1, 'like', id, 1 from fans order by id`, n).Error
	if err != nil {
		a.t.Fatal(err)
	}
	return ann
}

func TestUnread(t *testing.T) {
	a := newApp(t)
	ann := a.crowded(150)
	unread := func() notify.UnreadCount {
		t.Helper()
		var out notify.UnreadCount
		a.must(http.StatusOK, "GET", "/notifications/unread", ann, "", &out)
		return out
	}
	steps := []struct {
		upTo int                // 标记已读到此 ID
		want notify.UnreadCount // 检查标记后的未读数与 99+ 封顶展示
	}{
		{0, notify.UnreadCount{Unread: notify.MaxUnread, Capped: true, Display: "99+"}},
		{50, notify.UnreadCount{Unread: notify.MaxUnread, Capped: true, Display: "99+"}}, // 恰好 100 条未读，仍封顶 99+
		{51, notify.UnreadCount{Unread: 99, Capped: false, Display: "99"}},               // 恰好 99 条未读，精确展示
		{100, notify.UnreadCount{Unread: 50, Capped: false, Display: "50"}},
		{148, notify.UnreadCount{Unread: 2, Capped: false, Display: "2"}},
		{20, notify.UnreadCount{Unread: 2, Capped: false, Display: "2"}},  // 已读位置不能后退
		{999, notify.UnreadCount{Unread: 0, Capped: false, Display: "0"}}, // 传入过大的 ID 时只标到本人的最新通知
	}
	for i, s := range steps {
		if s.upTo > 0 {
			seen := fmt.Sprintf(`{"up_to": %d}`, s.upTo)
			a.must(http.StatusNoContent, "POST", "/notifications/read", ann, seen, nil)
		}
		if got := unread(); got != s.want {
			t.Fatalf("step %d: unread = %+v, want %+v", i+1, got, s.want)
		}
	}
}

func TestNotificationPages(t *testing.T) {
	a := newApp(t)
	ann := a.crowded(5)
	a.must(http.StatusNoContent, "POST", "/notifications/read", ann, `{"up_to": 3}`, nil)

	var got, unread []int64
	path := "/notifications?limit=2"
	for {
		var page notify.Page
		a.must(http.StatusOK, "GET", path, ann, "", &page)
		for _, n := range page.Notifications {
			got = append(got, n.ID)
			if n.Unread {
				unread = append(unread, n.ID)
			}
		}
		if page.NextCursor == nil {
			break
		}
		path = fmt.Sprintf("/notifications?limit=2&cursor=%d", *page.NextCursor)
	}
	if want := []int64{5, 4, 3, 2, 1}; !slices.Equal(got, want) {
		t.Fatalf("notification ids = %v, want %v", got, want)
	}
	if want := []int64{5, 4}; !slices.Equal(unread, want) {
		t.Fatalf("unread ids = %v, want %v", unread, want)
	}
}
