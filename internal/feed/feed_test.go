package feed_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/fwy-dev/WispFeed/internal/apitest"
	"github.com/fwy-dev/WispFeed/internal/feed"
	"github.com/fwy-dev/WispFeed/internal/jobs"
	"github.com/fwy-dev/WispFeed/internal/likes"
	"github.com/fwy-dev/WispFeed/internal/notify"
	"github.com/fwy-dev/WispFeed/internal/posts"
	"github.com/fwy-dev/WispFeed/internal/timeline"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
)

// 每个测试使用独立的真实服务和测试库
type client struct {
	t   *testing.T
	url string
	rdb *redis.Client
	w   *jobs.Worker
	db  *gorm.DB
	tl  *timeline.Store
}

func newClient(t *testing.T) *client {
	cfg := apitest.New(t, 2)
	db, rdb, tl := cfg.DB, cfg.Redis, cfg.Timelines
	n := notify.NewService(notify.NewRepository(db, rdb))
	w := jobs.NewWorker(db)
	w.Handle(timeline.FanOut, tl.RunFanOut)
	w.Handle(notify.Like, n.RunLike)
	w.Handle(notify.Comment, n.RunComment)
	w.Handle(notify.Follow, n.RunFollow)
	srv := httptest.NewServer(cfg.Router(t.Context()))
	t.Cleanup(srv.Close)
	return &client{t: t, url: srv.URL, rdb: rdb, w: w, tl: tl, db: db}
}

// 发送请求并校验状态码，按需解码 JSON
func (c *client) call(method, path, token, body string, want int, out any) {
	c.t.Helper()
	req, err := http.NewRequest(method, c.url+path, strings.NewReader(body))
	if err != nil {
		c.t.Fatal(err)
	}
	if token != "" { // 匿名请求
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != want {
		c.t.Fatalf("%s %s: status %d, want %d", method, path, res.StatusCode, want)
	}
	c.work() // 处理本次请求产生的任务
	if out == nil {
		return
	}
	if err := json.NewDecoder(res.Body).Decode(out); err != nil {
		c.t.Fatalf("%s %s: %v", method, path, err)
	}
}

// 持续执行到队列清空，跳过轮询等待
func (c *client) work() {
	c.t.Helper()
	for {
		ok, err := c.w.RunOne(context.Background())
		if err != nil {
			c.t.Fatal(err)
		}
		if !ok {
			return
		}
	}
}

// 注册用户并返回令牌
func (c *client) signUp(handle string) string {
	c.t.Helper()
	var out struct {
		Token string `json:"token"`
	}
	c.call("POST", "/users", "", fmt.Sprintf(`{"handle":%q,"password":"test password"}`, handle), http.StatusCreated, &out)
	return out.Token
}

func TestFeedPaging(t *testing.T) {
	c := newClient(t)
	alice, bob, carol := c.signUp("alice"), c.signUp("bob"), c.signUp("carol")
	c.call("POST", "/users/alice/follow", carol, "", http.StatusNoContent, nil)
	c.call("POST", "/users/bob/follow", carol, "", http.StatusNoContent, nil)
	for i, token := range []string{alice, bob, alice, bob, carol} {
		c.call("POST", "/posts", token, fmt.Sprintf(`{"body": "post %d"}`, i+1), http.StatusCreated, nil)
	}

	var got []int64
	path := "/feed?limit=2"
	for {
		var page feed.Page
		c.call("GET", path, carol, "", http.StatusOK, &page)
		for _, p := range page.Posts {
			got = append(got, p.ID)
		}
		if page.NextCursor == nil {
			break
		}
		path = fmt.Sprintf("/feed?limit=2&cursor=%d", *page.NextCursor)
		c.call("POST", "/posts", bob, `{"body": "while you were reading"}`, http.StatusCreated, nil)
	}
	if want := []int64{4, 3, 2, 1}; !slices.Equal(got, want) {
		t.Fatalf("feed ids = %v, want %v", got, want)
	}
}

func TestTimeline(t *testing.T) {
	c := newClient(t)
	ctx := context.Background()
	alice, bob := c.signUp("alice"), c.signUp("bob")
	c.call("POST", "/users/alice/follow", bob, "", http.StatusNoContent, nil)
	post := func(token string) {
		c.call("POST", "/posts", token, `{"body": "hello"}`, http.StatusCreated, nil)
	}
	post(alice)
	post(alice)

	// 首次读取之前不应创建时间线
	if n := c.rdb.Exists(ctx, "timeline:2").Val(); n != 0 {
		t.Fatal("a post started a timeline for a reader who has none")
	}
	// 首次读取应载入两条帖子
	var page feed.Page
	c.call("GET", "/feed", bob, "", http.StatusOK, &page)
	if len(page.Posts) != 2 {
		t.Fatalf("first read: %d posts, want 2", len(page.Posts))
	}
	// 此后新帖直接推送，零值为时间线标记
	post(alice)
	got := c.rdb.ZRange(ctx, "timeline:2", 0, -1).Val()
	if want := []string{"0", "1", "2", "3"}; !slices.Equal(got, want) {
		t.Fatalf("cached timeline = %v, want %v", got, want)
	}
	// 插入本人帖子，验证读取命中缓存
	post(bob)
	c.rdb.ZAdd(ctx, "timeline:2", redis.Z{Score: 4, Member: 4})
	c.call("GET", "/feed?limit=1", bob, "", http.StatusOK, &page)
	if len(page.Posts) != 1 || page.Posts[0].ID != 4 {
		t.Fatalf("page = %+v, want post 4: the read didn't come from Redis", page.Posts)
	}
}

func TestBigAccount(t *testing.T) {
	c := newClient(t) // 测试中两个粉丝即达到大账号阈值
	ctx := context.Background()
	alice, bob, carol, dave := c.signUp("alice"), c.signUp("bob"), c.signUp("carol"), c.signUp("dave")
	c.call("POST", "/users/alice/follow", bob, "", http.StatusNoContent, nil)
	c.call("POST", "/users/alice/follow", carol, "", http.StatusNoContent, nil)
	// 重复关注只计一次，避免误判为大账号
	c.call("POST", "/users/dave/follow", bob, "", http.StatusNoContent, nil)
	c.call("POST", "/users/dave/follow", bob, "", http.StatusNoContent, nil)
	// 先读取一次以建立时间线
	c.call("GET", "/feed", bob, "", http.StatusOK, nil)
	for _, token := range []string{dave, alice, dave, alice} {
		c.call("POST", "/posts", token, `{"body": "hello"}`, http.StatusCreated, nil)
	}

	// 小账号写时推送，大账号读时拉取
	got := c.rdb.ZRange(ctx, "timeline:2", 0, -1).Val()
	if want := []string{"0", "1", "3"}; !slices.Equal(got, want) {
		t.Fatalf("bob's timeline = %v, want %v", got, want)
	}
	// 合并后最新帖子仍排第一
	var page feed.Page
	c.call("GET", "/feed?limit=1", bob, "", http.StatusOK, &page)
	if len(page.Posts) != 1 || page.Posts[0].ID != 4 {
		t.Fatalf("page = %+v, want post 4, pulled from a big account", page.Posts)
	}
}

// 重复分发不得改变结果
func TestFanOutTwice(t *testing.T) {
	c := newClient(t)
	ctx := context.Background()
	alice, bob := c.signUp("alice"), c.signUp("bob")
	c.call("POST", "/users/alice/follow", bob, "", http.StatusNoContent, nil)
	c.call("GET", "/feed", bob, "", http.StatusOK, nil) // 时间线已建立
	c.call("POST", "/posts", alice, `{"body": "hello"}`, http.StatusCreated, nil)

	// 手动重放已执行的任务
	if err := c.tl.RunFanOut(ctx, []byte(`{"author": 1, "post": 1}`)); err != nil {
		t.Fatal(err)
	}
	got := c.rdb.ZRange(ctx, "timeline:2", 0, -1).Val()
	if want := []string{"0", "1"}; !slices.Equal(got, want) {
		t.Fatalf("bob's timeline = %v, want %v", got, want)
	}
}

// 列表应包含点赞总数和当前用户的点赞状态
func TestLiked(t *testing.T) {
	c := newClient(t)
	alice, bob := c.signUp("alice"), c.signUp("bob")
	c.call("POST", "/users/alice/follow", bob, "", http.StatusNoContent, nil)
	for i := range 3 {
		c.call("POST", "/posts", alice, fmt.Sprintf(`{"body": "hello %d"}`, i+1),
			http.StatusCreated, nil)
	}
	c.call("POST", "/posts/2/like", bob, "", http.StatusNoContent, nil)
	if _, err := likes.NewRepository(c.db).Fold(context.Background()); err != nil {
		t.Fatal(err)
	}

	// 逐帖记录 ID、点赞数、点赞状态和下一页游标
	list := func(path, token string) []string {
		var page struct {
			NextCursor *int64         `json:"next_cursor"`
			Posts      []posts.Listed `json:"posts"`
		}
		c.call("GET", path, token, "", http.StatusOK, &page)
		var got []string
		for _, p := range page.Posts {
			got = append(got, fmt.Sprint(p.ID, " ", p.Likes, " ", p.Liked))
		}
		if page.NextCursor != nil {
			got = append(got, fmt.Sprint("next ", *page.NextCursor))
		}
		return got
	}
	for _, tc := range []struct {
		name, path, token string
		want              []string
	}{
		{"the feed", "/feed", bob, []string{"3 0 false", "2 1 true", "1 0 false"}},
		{"a profile", "/users/alice/posts?limit=2", bob, []string{"3 0 false", "2 1 true", "next 2"}},
		{"its next page", "/users/alice/posts?limit=2&cursor=2", bob, []string{"1 0 false"}},
		{"for nobody", "/users/alice/posts", "", []string{"3 0 false", "2 1 false", "1 0 false"}},
	} {
		if got := list(tc.path, tc.token); !slices.Equal(got, tc.want) {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}

	// 作者收到带被点赞正文的通知，以及更早的关注通知
	var told notify.Page
	c.call("GET", "/notifications", alice, "", http.StatusOK, &told)
	if len(told.Notifications) != 2 ||
		told.Notifications[0].Kind != notify.Like || told.Notifications[0].Body != "hello 2" ||
		told.Notifications[1].Kind != notify.Follow || told.Notifications[1].Actor != "bob" {
		t.Errorf("notifications = %+v, want like for \"hello 2\" and follow from bob", told.Notifications)
	}
}

// 发布前预热时间线，验证按帖子分发
func TestMediaPages(t *testing.T) {
	c := newClient(t)
	alice, bob := c.signUp("alice"), c.signUp("bob")
	c.call("POST", "/users/alice/follow", bob, "", 204, nil)
	c.call("GET", "/feed", bob, "", 200, nil)
	ctx := t.Context()
	uploads := []posts.PostMedia{
		{UserID: 1, MediaType: posts.MediaImage, Status: posts.MediaReady, ObjectKey: "private/photo.png", SizeBytes: 23},
		{UserID: 1, MediaType: posts.MediaVideo, Status: posts.MediaReady, ObjectKey: "private/movie.mp4", SizeBytes: 70},
		{UserID: 1, MediaType: posts.MediaImage, Status: posts.MediaReady, ObjectKey: "private/photo2.png", SizeBytes: 30},
		{UserID: 1, MediaType: posts.MediaVideo, Status: posts.MediaReady, ObjectKey: "private/movie2.mp4", SizeBytes: 99},
		{UserID: 1, MediaType: posts.MediaVideo, Status: posts.MediaPending, ObjectKey: "private/pending.mp4", SizeBytes: 62},
	}
	if err := c.db.WithContext(ctx).Create(&uploads).Error; err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{
		`{}`, `{"media_ids":[]}`, `{"media_ids":[0]}`, `{"media_ids":[-1]}`, `{"media_ids":["1"]}`,
		`{"body":"bad","media_ids":[1,1]}`, `{"media_ids":[1,5]}`, `{"body":"no","media_ids":[9999]}`,
	} {
		c.call("POST", "/posts", alice, body, 400, nil)
	}
	cases := []struct {
		request, caption string
		ids              []int64
	}{
		{`{"body":"text"}`, "text", nil},
		{`{"media_ids":[4]}`, "", []int64{4}},
		{`{"body":"photo","media_ids":[3]}`, "photo", []int64{3}},
		{`{"media_ids":[2,1]}`, "", []int64{2, 1}},
	}
	var created []posts.Published
	for _, tc := range cases {
		var post posts.Published
		c.call("POST", "/posts", alice, tc.request, 201, &post)
		if post.Body != tc.caption || post.Attachments == nil || len(post.Attachments) != len(tc.ids) {
			t.Fatalf("bad post: %+v", post)
		}
		for i, id := range tc.ids {
			m := uploads[id-1]
			expected := posts.Attachment{MediaID: id, MediaType: m.MediaType, Position: i, SizeBytes: m.SizeBytes, URL: fmt.Sprintf("/media/%d", id)}
			if post.Attachments[i] != expected {
				t.Fatalf("attachment = %+v, want %+v", post.Attachments[i], expected)
			}
		}
		created = append(created, post)
	}
	slices.Reverse(created)
	mixed := created[0]
	c.call("POST", fmt.Sprintf("/posts/%d/like", mixed.ID), bob, "", 204, nil)
	if _, err := likes.NewRepository(c.db).Fold(ctx); err != nil {
		t.Fatal(err)
	}
	var notes notify.Page
	c.call("GET", "/notifications", alice, "", 200, &notes)
	if len(notes.Notifications) != 2 ||
		notes.Notifications[0].Kind != notify.Like || notes.Notifications[0].PostID != mixed.ID || notes.Notifications[0].Actor != "bob" ||
		notes.Notifications[1].Kind != notify.Follow || notes.Notifications[1].Actor != "bob" {
		t.Fatalf("wrong notification: %+v", notes)
	}
	for _, route := range []struct{ path, token string }{{"/feed", bob}, {"/users/alice/posts", bob}, {"/users/alice/posts", ""}} {
		for start := 0; start < len(created); start += 2 {
			path := route.path + "?limit=2"
			if start > 0 {
				path += fmt.Sprintf("&cursor=%d", created[start-1].ID)
			}
			var page feed.Page
			c.call("GET", path, route.token, "", 200, &page)
			if len(page.Posts) != 2 {
				t.Fatalf("%s got %d posts", path, len(page.Posts))
			}
			for i, p := range page.Posts {
				want := created[start+i]
				if p.ID != want.ID || p.Body != want.Body || p.Attachments == nil || !slices.Equal(p.Attachments, want.Attachments) {
					t.Fatalf("%s: %+v want %+v", path, p, want)
				}
				if p.ID == mixed.ID && (p.Likes != 1 || p.Liked != (route.token == bob)) {
					t.Fatalf("wrong like state: %+v", p)
				}
			}
			if start == 0 && (page.NextCursor == nil || *page.NextCursor != page.Posts[1].ID) || start > 0 && page.NextCursor != nil {
				t.Fatalf("%s: wrong cursor", path)
			}
		}
	}
}

func TestDeletedPostDoesNotEndPage(t *testing.T) {
	c := newClient(t)
	a, b := c.signUp("alice"), c.signUp("bob")
	c.call("POST", "/users/alice/follow", b, "", 204, nil)
	c.call("GET", "/feed", b, "", 200, nil)
	for range 5 {
		c.call("POST", "/posts", a, `{"body":"hello"}`, 201, nil)
	}
	c.call("DELETE", "/posts/5", a, "", 204, nil)
	var page feed.Page
	c.call("GET", "/feed?limit=2", b, "", 200, &page)
	if len(page.Posts) != 2 || page.Posts[0].ID != 4 || page.Posts[1].ID != 3 || page.NextCursor == nil || *page.NextCursor != 3 {
		t.Fatalf("page after deletion: %+v", page)
	}
}

// 粉丝从 2 降到 1 时，留在关注列表里的读者仍要读到只走过读扩散的帖子。
func TestDemotionKeepsPulledPosts(t *testing.T) {
	c := newClient(t)
	author, reader, other, regular := c.signUp("author"), c.signUp("reader"), c.signUp("other"), c.signUp("regular")
	c.call("POST", "/users/author/follow", reader, "", 204, nil)
	c.call("POST", "/users/author/follow", other, "", 204, nil)
	c.call("POST", "/users/regular/follow", reader, "", 204, nil)
	for range 2 {
		c.call("POST", "/posts", regular, `{"body":"regular"}`, 201, nil)
	}
	c.call("GET", "/feed?limit=1", reader, "", 200, nil)
	c.call("POST", "/posts", author, `{"body":"before demotion"}`, 201, nil)
	c.call("GET", "/feed?limit=1", reader, "", 200, nil)
	c.call("DELETE", "/users/author/follow", other, "", 204, nil)
	var page feed.Page
	c.call("GET", "/feed?limit=1", reader, "", 200, &page)
	if len(page.Posts) != 1 || page.Posts[0].Body != "before demotion" {
		t.Fatalf("after demotion: %+v", page)
	}
}
