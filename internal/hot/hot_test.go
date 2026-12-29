package hot_test

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/fwy-dev/WispFeed/internal/apitest"
	"github.com/fwy-dev/WispFeed/internal/hot"
	"github.com/fwy-dev/WispFeed/internal/platform/testdb"
	"github.com/fwy-dev/WispFeed/internal/posts"
)

func TestWindowBucketAndSnapshotStability(t *testing.T) {
	rdb := testdb.Redis(t)
	store := hot.NewStore(rdb)
	ctx := t.Context()

	base := time.Date(2026, 12, 27, 14, 0, 0, 0, time.UTC)
	// 61 分钟前的旧热度超出 60 分钟窗口，不应计入
	oldKey := "hot:post:1m:" + base.Add(-61*time.Minute).Format("200601021504")
	if err := rdb.ZIncrBy(ctx, oldKey, 100, "99").Err(); err != nil {
		t.Fatal(err)
	}
	// 窗口内的三个帖子：post 1 = 5，post 2 = 3，post 3 = 1；post 4 净分 <= 0 应被剔除
	if err := rdb.ZIncrBy(ctx, "hot:post:1m:"+base.Add(-59*time.Minute).Format("200601021504"), 2, "1").Err(); err != nil {
		t.Fatal(err)
	}
	if err := rdb.ZIncrBy(ctx, "hot:post:1m:"+base.Format("200601021504"), 3, "1").Err(); err != nil {
		t.Fatal(err)
	}
	if err := rdb.ZIncrBy(ctx, "hot:post:1m:"+base.Format("200601021504"), 3, "2").Err(); err != nil {
		t.Fatal(err)
	}
	if err := rdb.ZIncrBy(ctx, "hot:post:1m:"+base.Format("200601021504"), 1, "3").Err(); err != nil {
		t.Fatal(err)
	}
	if err := rdb.ZIncrBy(ctx, "hot:post:1m:"+base.Add(-10*time.Minute).Format("200601021504"), 1, "4").Err(); err != nil {
		t.Fatal(err)
	}
	if err := rdb.ZIncrBy(ctx, "hot:post:1m:"+base.Format("200601021504"), -1, "4").Err(); err != nil {
		t.Fatal(err)
	}

	page1, hasMore1, ok := store.SnapshotPage(ctx, base, 0, 2)
	if !ok || !hasMore1 || len(page1) != 2 {
		t.Fatalf("page1: entries=%+v hasMore=%v ok=%v", page1, hasMore1, ok)
	}
	if page1[0].PostID != 1 || page1[0].Score != 5 || page1[1].PostID != 2 || page1[1].Score != 3 {
		t.Fatalf("page1 排序或分值错误: %+v", page1)
	}

	// 快照生成后再大幅提升 post 3 的实时热度，携带同一 asOf 翻第二页仍应保持快照稳定
	if err := rdb.ZIncrBy(ctx, "hot:post:1m:"+base.Format("200601021504"), 50, "3").Err(); err != nil {
		t.Fatal(err)
	}
	page2, hasMore2, ok := store.SnapshotPage(ctx, base, 2, 2)
	if !ok || hasMore2 || len(page2) != 1 || page2[0].PostID != 3 || page2[0].Score != 1 {
		t.Fatalf("快照第二页不稳定或未过滤非正分: entries=%+v hasMore=%v ok=%v", page2, hasMore2, ok)
	}

	// 新分钟的快照会看到最新热度变化，post 3 跃升至第一
	nextMinute := base.Add(time.Minute)
	fresh, _, ok := store.SnapshotPage(ctx, nextMinute, 0, 3)
	if !ok || len(fresh) != 3 || fresh[0].PostID != 3 || fresh[0].Score != 51 {
		t.Fatalf("新分钟快照未反映最新热度: %+v", fresh)
	}
}

func TestLikesDualCursorAndHotRoutes(t *testing.T) {
	cfg := apitest.New(t, 1000)
	h := cfg.Router(t.Context())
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

	alice, bob, carol := signup("alice"), signup("bob"), signup("carol")
	// 制造 5 条帖子，其中 3 条拥有相同的 likes_count=2，验证双字段游标不漏不重
	if err := cfg.DB.Exec(`
		insert into posts (user_id, body, likes_count) values
			(1, 'p1', 2),
			(1, 'p2', 5),
			(1, 'p3', 2),
			(1, 'p4', 0),
			(1, 'p5', 2)`).Error; err != nil {
		t.Fatal(err)
	}

	// 非法双字段游标参数应返回 400
	for _, bad := range []string{
		"/explore/likes?cursor_likes=2",
		"/explore/likes?cursor_id=3",
		"/explore/likes?cursor_likes=-1&cursor_id=3",
		"/explore/likes?cursor_likes=2&cursor_id=0",
		"/explore/likes?limit=0",
		"/explore/hot?offset=-1",
		"/explore/hot?as_of=-5",
		"/explore/hot?window_only=2",
		"/explore/hot?window_only=1&cursor_likes=2&cursor_id=5",
	} {
		req("GET", bad, "", "", 400)
	}

	// 首页只请求近期热度，发现页仍可回退至累计点赞榜。
	var window hot.Page
	if err := json.Unmarshal(req("GET", "/explore/hot?limit=2&window_only=1", "", "", 200).Body.Bytes(), &window); err != nil {
		t.Fatal(err)
	}
	if window.Source != "window" || window.Posts == nil || len(window.Posts) != 0 || window.HasMore {
		t.Fatalf("无近期互动时首页应得到空热榜: %+v", window)
	}

	var fallback hot.Page
	json.Unmarshal(req("GET", "/explore/hot?limit=2", "", "", 200).Body.Bytes(), &fallback)
	if fallback.Source != "fallback" || len(fallback.Posts) != 2 || fallback.Posts[0].ID != 2 || fallback.Posts[1].ID != 5 || fallback.NextCursor == nil {
		t.Fatalf("热榜降级响应异常: %+v", fallback)
	}

	// 用双字段游标 (cursor_likes, cursor_id) 遍历点赞榜全部 5 条帖子
	var gotIDs []int64
	path := "/explore/likes?limit=2"
	for {
		w := req("GET", path, "", "", 200)
		if w.Header().Get("Vary") != "Authorization" {
			t.Fatal("/explore/likes 缺少 Vary: Authorization")
		}
		var page posts.LikesPage
		json.Unmarshal(w.Body.Bytes(), &page)
		for _, p := range page.Posts {
			gotIDs = append(gotIDs, p.ID)
			if p.Liked {
				t.Fatalf("游客点赞状态应为 false: %+v", p)
			}
		}
		if page.NextCursor == nil {
			break
		}
		path = fmt.Sprintf("/explore/likes?limit=2&cursor_likes=%d&cursor_id=%d", page.NextCursor.Likes, page.NextCursor.ID)
	}
	// 预期严格顺序：id=2(5赞), id=5(2赞), id=3(2赞), id=1(2赞), id=4(0赞)
	if want := []int64{2, 5, 3, 1, 4}; !slices.Equal(gotIDs, want) {
		t.Fatalf("点赞榜双字段游标顺序 = %v, want %v", gotIDs, want)
	}

	// 制造实时互动写入时间窗口：
	// post 4: 评论(+2) + 点赞(+1) = 3
	// post 1: 评论(+2) = 2
	// post 3: 点赞(+1) = 1
	req("POST", "/posts/4/comments", bob, `{"body":"hot comment"}`, 201)
	req("POST", "/posts/4/like", carol, "", 204)
	req("POST", "/posts/1/comments", carol, `{"body":"second hot"}`, 201)
	req("POST", "/posts/3/like", bob, "", 204)

	// 请求热榜第 1 页（limit=2），以 carol 身份访问以校验个性化 liked 字段
	var hp1 hot.Page
	wHot := req("GET", "/explore/hot?limit=2&window_only=1", carol, "", 200)
	if wHot.Header().Get("Vary") != "Authorization" {
		t.Fatal("/explore/hot 缺少 Vary: Authorization")
	}
	json.Unmarshal(wHot.Body.Bytes(), &hp1)
	if hp1.Source != "window" || !hp1.HasMore || hp1.NextOffset == nil || *hp1.NextOffset != 2 || hp1.AsOf == 0 {
		t.Fatalf("热榜窗口第一页元数据异常: %+v", hp1)
	}
	if len(hp1.Posts) != 2 || hp1.Posts[0].ID != 4 || hp1.Posts[0].HotScore != 3 || !hp1.Posts[0].Liked || hp1.Posts[1].ID != 1 || hp1.Posts[1].HotScore != 2 || hp1.Posts[1].Liked {
		t.Fatalf("热榜第一页数据或个性化状态错误: %+v", hp1.Posts)
	}

	// 在翻第 2 页前，给 post 3 再加两条评论（实时热度暴涨），但携带同一 as_of 快照翻页不漂移
	req("POST", "/posts/3/comments", alice, `{"body":"boost 1"}`, 201)
	req("POST", "/posts/3/comments", carol, `{"body":"boost 2"}`, 201)

	var hp2 hot.Page
	json.Unmarshal(req("GET", fmt.Sprintf("/explore/hot?limit=2&as_of=%d&offset=%d", hp1.AsOf, *hp1.NextOffset), carol, "", 200).Body.Bytes(), &hp2)
	if hp2.Source != "window" || hp2.HasMore || len(hp2.Posts) != 1 || hp2.Posts[0].ID != 3 || hp2.Posts[0].HotScore != 1 {
		t.Fatalf("热榜快照第二页漂移: %+v", hp2)
	}

	// SoftJWTAuth 拒绝非法令牌
	req("GET", "/explore/likes", "bad-token", "", 401)
	req("GET", "/explore/hot", "bad-token", "", 401)
}

func TestExpiredHotPageNeverRestartsRanking(t *testing.T) {
	rd := testdb.Redis(t)
	ctx := t.Context()
	now := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	store := hot.NewStore(rd)
	bucket := "hot:post:1m:" + now.Format("200601021504")
	for _, id := range []int64{1, 2, 3} {
		if err := rd.ZIncrBy(ctx, bucket, float64(id), fmt.Sprint(id)).Err(); err != nil {
			t.Fatal(err)
		}
	}
	first, more, ok := store.SnapshotPage(ctx, now, 0, 1)
	if !ok || !more || first[0].PostID != 3 {
		t.Fatalf("first=%v more=%v ok=%v", first, more, ok)
	}
	if err := rd.Del(ctx, "hot:post:merge:1m:"+now.Format("200601021504")).Err(); err != nil {
		t.Fatal(err)
	}
	if err := rd.ZIncrBy(ctx, bucket, 10, "1").Err(); err != nil {
		t.Fatal(err)
	}
	for _, source := range []*hot.Store{store, hot.NewStore(nil)} {
		// 无需 PostReader。若此处重新生成快照或切换到点赞榜，测试将失败。
		page, err := hot.NewService(source, nil).List(ctx, 0, hot.Query{AsOf: now.Unix(), Offset: 1, Limit: 1})
		if err != nil || page.Source != "window" || page.HasMore || len(page.Posts) != 0 {
			t.Fatalf("next page=%+v, err=%v", page, err)
		}
	}
}

func TestWindowOnlyDoesNotQueryLikesWhenRedisUnavailable(t *testing.T) {
	// 不提供帖子仓库，任何回退查询都会使测试失败。
	page, err := hot.NewService(hot.NewStore(nil), nil).List(t.Context(), 0, hot.Query{WindowOnly: true})
	if err != nil || page.Source != "window" || len(page.Posts) != 0 {
		t.Fatalf("page=%+v, err=%v", page, err)
	}
}
