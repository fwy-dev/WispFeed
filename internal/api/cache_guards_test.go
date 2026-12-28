package api_test

import (
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/fwy-dev/WispFeed/internal/apitest"
	"github.com/fwy-dev/WispFeed/internal/jobs"
	"github.com/fwy-dev/WispFeed/internal/notify"
	"github.com/fwy-dev/WispFeed/internal/posts"
	"github.com/fwy-dev/WispFeed/internal/timeline"
	"github.com/fwy-dev/WispFeed/internal/users"
)

func TestCacheThreeGuardsAndCelebrityCache(t *testing.T) {
	// 将大 V 阈值设为 2，便于直接验证大 V 发帖缓存 author:posts:<id>
	cfg := apitest.New(t, 2)
	ctx := t.Context()
	ec := posts.NewEntityCache(cfg.Redis)
	pc := users.NewProfileCache(cfg.Redis)
	cfg.EntityCache = ec
	cfg.ProfileCache = pc
	h := cfg.Router(ctx)

	ns := notify.NewService(notify.NewRepository(cfg.DB, cfg.Redis))
	w := jobs.NewWorker(cfg.DB)
	w.Handle(timeline.FanOut, cfg.Timelines.RunFanOut)
	w.Handle(notify.Follow, ns.RunFollow)
	drain := func() {
		t.Helper()
		for {
			ok, err := w.RunOne(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if !ok {
				return
			}
		}
	}

	star := signup(t, h, "star")
	fan1 := signup(t, h, "fan1")
	fan2 := signup(t, h, "fan2")
	quiet := signup(t, h, "quiet")

	// 1) 防缓存穿透（Penetration）：高频请求不存在的用户名与帖子 ID，各只回源 DB 1 次，其余全部命中空值缓存
	for range 20 {
		request(t, h, "GET", "/users/ghost_user_999", "", "", 404)
		request(t, h, "GET", "/posts/888888", "", "", 404)
	}
	if st := pc.Stats(); st.L3Misses != 1 || st.NegativeHits != 19 {
		t.Fatalf("profile penetration guard failed: %+v", st)
	}
	if st := ec.PostStats(); st.L3Misses != 1 || st.NegativeHits != 19 {
		t.Fatalf("post penetration guard failed: %+v", st)
	}
	// 新用户注册为 ghost_user_999 时，空值缓存自动失效，立刻可见
	signup(t, h, "ghost_user_999")
	request(t, h, "GET", "/users/ghost_user_999", "", "", 200)

	// 2) 防缓存击穿（Breakdown）：并发 25 请求同时访问冷启动热点主页 /users/star，仅回源 1 次 DB
	pc.ClearLocal()
	_ = cfg.Redis.Del(ctx, "user:profile:star").Err()
	beforeProfileL3 := pc.Stats().L3Hits
	const workers = 25
	gate := make(chan struct{})
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-gate
			request(t, h, "GET", "/users/star", "", "", 200)
		}()
	}
	close(gate)
	wg.Wait()
	if got := pc.Stats().L3Hits - beforeProfileL3; got != 1 {
		t.Fatalf("profile singleflight breakdown guard expected 1 L3 load, got %d (stats=%+v)", got, pc.Stats())
	}

	// 3) 大 V 发帖列表缓存（author:posts:1）+ 推拉结合 + 主动增删同步
	// fan1 和 fan2 关注 star（star 达到 big=2 成为大 V），fan1 同时关注普通号 quiet
	request(t, h, "POST", "/users/star/follow", fan1, "", 204)
	request(t, h, "POST", "/users/star/follow", fan2, "", 204)
	request(t, h, "POST", "/users/quiet/follow", fan1, "", 204)

	// 校验 Profile 缓存主动失效：star 粉丝数实时为 2，且 fan1 视角 followed_by_me=true、游客为 false
	var guestStar, fan1Star users.Profile
	if err := json.Unmarshal(request(t, h, "GET", "/users/star", "", "", 200).Body.Bytes(), &guestStar); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(request(t, h, "GET", "/users/star", fan1, "", 200).Body.Bytes(), &fan1Star); err != nil {
		t.Fatal(err)
	}
	if guestStar.Followers != 2 || guestStar.FollowedByMe || !fan1Star.FollowedByMe {
		t.Fatalf("profile cache consistency/personalization mismatch: guest=%+v fan1=%+v", guestStar, fan1Star)
	}

	// quiet 发 2 条、star 发 2 条，确保 fan1 时间线有足够普通帖以触发 pullCelebrities 合并路径
	request(t, h, "POST", "/posts", quiet, `{"body":"quiet 1"}`, 201)
	request(t, h, "POST", "/posts", quiet, `{"body":"quiet 2"}`, 201)
	request(t, h, "POST", "/posts", star, `{"body":"star 1"}`, 201)
	wStar2 := request(t, h, "POST", "/posts", star, `{"body":"star 2"}`, 201)
	var starPost2 posts.Published
	if err := json.Unmarshal(wStar2.Body.Bytes(), &starPost2); err != nil {
		t.Fatal(err)
	}
	drain()

	// 首次读取 fan1 首页（limit=2）：重建 fan1 时间线与大 V 缓存 author:posts:1
	request(t, h, "GET", "/feed?limit=2", fan1, "", 200)
	// 第二次读取 fan1 首页：直接命中大 V 发帖缓存，不再回查 PG LATERAL
	res := request(t, h, "GET", "/feed?limit=2", fan1, "", 200)
	var page struct {
		Posts []posts.Listed `json:"posts"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Posts) != 2 || page.Posts[0].Body != "star 2" || page.Posts[1].Body != "star 1" {
		t.Fatalf("expected star's latest 2 posts merged from celebrity cache, got %+v", page.Posts)
	}
	if cfg.Timelines.CelebrityHits() < 1 {
		t.Fatalf("expected CelebrityHits >= 1, got hits=%d misses=%d",
			cfg.Timelines.CelebrityHits(), cfg.Timelines.CelebrityMisses())
	}

	// 大 V 再发新帖，Push 增量写入 author:posts:1 缓存；删帖时 RemoveAuthorPost 立即剔除
	wStar3 := request(t, h, "POST", "/posts", star, `{"body":"star 3"}`, 201)
	var starPost3 posts.Published
	if err := json.Unmarshal(wStar3.Body.Bytes(), &starPost3); err != nil {
		t.Fatal(err)
	}
	drain()

	var afterNew struct{ Posts []posts.Listed }
	json.Unmarshal(request(t, h, "GET", "/feed?limit=2", fan1, "", 200).Body.Bytes(), &afterNew)
	if len(afterNew.Posts) != 2 || afterNew.Posts[0].ID != starPost3.ID {
		t.Fatalf("expected new celebrity post %d in feed, got %+v", starPost3.ID, afterNew.Posts)
	}

	request(t, h, "DELETE", fmt.Sprintf("/posts/%d", starPost3.ID), star, "", 204)
	var afterDel struct{ Posts []posts.Listed }
	json.Unmarshal(request(t, h, "GET", "/feed?limit=2", fan1, "", 200).Body.Bytes(), &afterDel)
	if len(afterDel.Posts) != 2 || afterDel.Posts[0].ID != starPost2.ID {
		t.Fatalf("expected deleted celebrity post removed immediately, got %+v", afterDel.Posts)
	}

	// 4) 防缓存雪崩（Avalanche）：重新读取一次被删帖失效后的主页，再确认各核心缓存键均带有 TTL + 随机抖动
	request(t, h, "GET", "/users/star", "", "", 200)
	for key, bounds := range map[string][2]time.Duration{
		"user:profile:star": {time.Minute, 4 * time.Minute},
		"author:posts:1":    {5 * time.Hour, 9 * time.Hour},
		"timeline:2":        {6 * 24 * time.Hour, 8 * 24 * time.Hour},
	} {
		ttl, err := cfg.Redis.TTL(ctx, key).Result()
		if err != nil || ttl < bounds[0] || ttl > bounds[1] {
			t.Fatalf("key %s TTL = %v, want within [%v, %v] (err=%v)", key, ttl, bounds[0], bounds[1], err)
		}
	}
}

func TestCreateEvictsCachedNotFound(t *testing.T) {
	cfg := apitest.New(t, 2)
	h := cfg.Router(t.Context())
	token := signup(t, h, "writer")
	request(t, h, "GET", "/posts/1", "", "", 404)
	request(t, h, "POST", "/posts", token, `{"body":"now published"}`, 201)
	request(t, h, "GET", "/posts/1", "", "", 200)
}
