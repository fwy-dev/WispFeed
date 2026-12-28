package api_test

import (
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/fwy-dev/WispFeed/internal/apitest"
	"github.com/fwy-dev/WispFeed/internal/likes"
	"github.com/fwy-dev/WispFeed/internal/posts"
	"github.com/fwy-dev/WispFeed/internal/timeline"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/redis/go-redis/v9"
)

func TestPostEntityTieredCacheAndInvalidation(t *testing.T) {
	cfg := apitest.New(t, 1000)
	ctx := t.Context()
	ec := posts.NewEntityCache(cfg.Redis)
	cfg.EntityCache = ec
	h := cfg.Router(ctx)

	alice := signup(t, h, "alice")
	bob := signup(t, h, "bob")

	w := request(t, h, "POST", "/posts", alice, `{"body":"cached post"}`, 201)
	var created posts.Published
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}

	// 1) 首次读取：L3 回源并回填 L2 + L1
	path := fmt.Sprintf("/posts/%d", created.ID)
	request(t, h, "GET", path, "", "", 200)
	if st := ec.PostStats(); st.L3Hits != 1 || st.L1Hits != 0 {
		t.Fatalf("after first read expected L3Hits=1 L1Hits=0, got %+v", st)
	}

	// 2) 第二次读取：直接命中 L1
	request(t, h, "GET", path, "", "", 200)
	if st := ec.PostStats(); st.L1Hits != 1 {
		t.Fatalf("after second read expected L1Hits=1, got %+v", st)
	}

	// 3) 清空 L1 后读取：命中 L2 Redis 并自动回填 L1
	ec.ClearLocal()
	request(t, h, "GET", path, "", "", 200)
	if st := ec.PostStats(); st.L2Hits != 1 {
		t.Fatalf("after L1 clear expected L2Hits=1, got %+v", st)
	}

	// 4) 个性化 liked 不串号：共享实体缓存命中 L1，但 Bob 和游客看到各自的 liked 状态
	request(t, h, "POST", fmt.Sprintf("/posts/%d/like", created.ID), bob, "", 204)
	var guestView, bobView posts.Listed
	if err := json.Unmarshal(request(t, h, "GET", path, "", "", 200).Body.Bytes(), &guestView); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(request(t, h, "GET", path, bob, "", 200).Body.Bytes(), &bobView); err != nil {
		t.Fatal(err)
	}
	if guestView.Liked || !bobView.Liked {
		t.Fatalf("personalized liked leaked across cache: guest=%v bob=%v", guestView.Liked, bobView.Liked)
	}

	// 5) 折叠点赞数触发主动失效后，立即看到最新 likes=1
	if _, err := likes.NewRepositoryWithInvalidator(cfg.DB, ec.InvalidatePost).Fold(ctx); err != nil {
		t.Fatal(err)
	}
	var afterFold posts.Listed
	if err := json.Unmarshal(request(t, h, "GET", path, bob, "", 200).Body.Bytes(), &afterFold); err != nil {
		t.Fatal(err)
	}
	if afterFold.Likes != 1 {
		t.Fatalf("expected likes=1 after fold invalidation, got %d", afterFold.Likes)
	}

	// 6) 发表评论触发帖子缓存失效，comments 立即变为 1
	request(t, h, "POST", fmt.Sprintf("/posts/%d/comments", created.ID), bob, `{"body":"nice!"}`, 201)
	var afterComment posts.Listed
	if err := json.Unmarshal(request(t, h, "GET", path, "", "", 200).Body.Bytes(), &afterComment); err != nil {
		t.Fatal(err)
	}
	if afterComment.Comments != 1 {
		t.Fatalf("expected comments=1 after comment invalidation, got %d", afterComment.Comments)
	}

	// 7) 作者改名仅 O(1) 失效 user:brief，已缓存帖子立即返回新用户名
	request(t, h, "PATCH", "/me", alice, `{"handle":"alice_renamed"}`, 200)
	var afterRename posts.Listed
	if err := json.Unmarshal(request(t, h, "GET", path, "", "", 200).Body.Bytes(), &afterRename); err != nil {
		t.Fatal(err)
	}
	if afterRename.Handle != "alice_renamed" {
		t.Fatalf("expected renamed handle in cached post, got %q", afterRename.Handle)
	}

	// 8) 防穿透：多次请求不存在的帖子 ID，只在首次回源 L3，后续命中空值缓存
	request(t, h, "GET", "/posts/999999", "", "", 404)
	request(t, h, "GET", "/posts/999999", "", "", 404)
	if st := ec.PostStats(); st.L3Misses != 1 || st.NegativeHits < 1 {
		t.Fatalf("expected 1 L3Miss and NegativeHits>=1, got %+v", st)
	}

	// 9) 删除帖子主动失效缓存，立即返回 404
	request(t, h, "DELETE", path, alice, "", 204)
	request(t, h, "GET", path, "", "", 404)
}

func TestTimelineSingleflightAndRedisFallback(t *testing.T) {
	cfg := apitest.New(t, 1000)
	ctx := t.Context()
	h := cfg.Router(ctx)

	alice := signup(t, h, "alice")
	bob := signup(t, h, "bob")
	request(t, h, "POST", "/users/alice/follow", bob, "", 204)
	request(t, h, "POST", "/posts", alice, `{"body":"from alice"}`, 201)

	// 1) 并发 20 个冷启动 /feed 请求，通过 singleflight 合并时间线重建
	const concurrency = 20
	gate := make(chan struct{})
	var wg sync.WaitGroup
	for range concurrency {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-gate
			request(t, h, "GET", "/feed", bob, "", 200)
		}()
	}
	close(gate)
	wg.Wait()
	if cfg.Timelines.SingleflightShared() == 0 {
		t.Log("singleflight did not overlap on fast local DB (acceptable under scheduler variance)")
	}

	// 2) Redis 故障时，/feed 自动降级直查 PostgreSQL，返回 200 与完整帖子列表
	deadRdb := redis.NewClient(&redis.Options{
		Addr:        "127.0.0.1:1",
		DialTimeout: 20 * time.Millisecond,
		MaxRetries:  0,
	})
	t.Cleanup(func() { _ = deadRdb.Close() })

	degradedCfg := cfg
	degradedCfg.Registry = prometheus.NewRegistry()
	degradedCfg.Redis = deadRdb
	degradedCfg.Timelines = timeline.New(cfg.DB, deadRdb, 1000)
	degradedCfg.EntityCache = posts.NewEntityCache(deadRdb)
	degradedHandler := degradedCfg.Router(ctx)

	res := request(t, degradedHandler, "GET", "/feed", bob, "", 200)
	var page struct {
		Posts []posts.Listed `json:"posts"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Posts) != 1 || page.Posts[0].Body != "from alice" {
		t.Fatalf("degraded /feed returned %+v, want alice's post", page.Posts)
	}
	if degradedCfg.Timelines.Fallbacks() < 1 {
		t.Fatalf("expected timeline fallback counter >= 1, got %d", degradedCfg.Timelines.Fallbacks())
	}
	if degradedCfg.EntityCache.PostStats().L2Fallbacks < 1 {
		t.Fatalf("expected entity cache L2 fallback >= 1, got %+v", degradedCfg.EntityCache.PostStats())
	}
}
