package api_test

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/fwy-dev/WispFeed/internal/apitest"
	"github.com/fwy-dev/WispFeed/internal/posts"
	"github.com/fwy-dev/WispFeed/internal/ratelimit"
	"github.com/fwy-dev/WispFeed/internal/users"
	"golang.org/x/crypto/bcrypt"
)

func TestPasswordLogin(t *testing.T) {
	cfg := apitest.New(t, 1000)
	h := cfg.Router(t.Context())
	for _, body := range []string{`{}`, `{"handle":"alice"}`, `{"handle":"alice","password":"   "}`, `{"handle":"alice","password":"` + strings.Repeat("密", 25) + `"}`, `{"handle":"?","password":"test password"}`} {
		request(t, h, "POST", "/users", "", body, 400)
	}
	const credentials = `{"handle":"alice","password":" my password "}`
	for _, route := range []struct {
		path   string
		status int
	}{{"/users", 201}, {"/login", 200}} {
		w := request(t, h, "POST", route.path, "", credentials, route.status)
		if w.Header().Get("Cache-Control") != "no-store" || strings.Contains(w.Body.String(), "password") {
			t.Fatal("响应包含密码或缺少缓存限制")
		}
		var login users.Login
		if err := json.Unmarshal(w.Body.Bytes(), &login); err != nil {
			t.Fatal(err)
		}
		id, expires, err := cfg.Tokens.Verify(login.Token)
		if err != nil || id != 1 || login.ID != id || login.Handle != "alice" || !expires.Equal(login.ExpiresAt) {
			t.Fatalf("登录响应错误: %v", err)
		}
		if login.RefreshToken == "" || !login.RefreshExpiresAt.After(login.ExpiresAt) {
			t.Fatalf("登录未返回有效刷新令牌: %+v", login)
		}
		request(t, h, "GET", "/me", login.Token, "", 200)
		request(t, h, "GET", "/feed", login.Token+"x", "", 401)
	}
	var user users.User
	if err := cfg.DB.First(&user, 1).Error; err != nil {
		t.Fatal(err)
	}
	if cost, err := bcrypt.Cost([]byte(user.PasswordHash)); err != nil || cost != 12 {
		t.Fatal("未保存 bcrypt 哈希")
	}
	request(t, h, "GET", "/me", "old-login-key", "", 401)
	wrong := request(t, h, "POST", "/login", "", `{"handle":"alice","password":"my password"}`, 401)
	if err := cfg.DB.Model(&user).Update("status", users.Banned).Error; err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{credentials, `{"handle":"nobody","password":"my password"}`, `{"handle":"alice"}`} {
		w := request(t, h, "POST", "/login", "", body, 401)
		if w.Body.String() != wrong.Body.String() {
			t.Error("登录失败原因泄露账号状态")
		}
	}
}

func TestRefreshLogoutAndBanRoutes(t *testing.T) {
	cfg := apitest.New(t, 1000)
	h := cfg.Router(t.Context())
	const creds = `{"handle":"alice","password":"test password"}`

	// 设备 1 注册，设备 2 登录
	var dev1, dev2 users.Login
	w1 := request(t, h, "POST", "/users", "", creds, 201)
	if err := json.Unmarshal(w1.Body.Bytes(), &dev1); err != nil {
		t.Fatal(err)
	}
	w2 := request(t, h, "POST", "/login", "", creds, 200)
	if err := json.Unmarshal(w2.Body.Bytes(), &dev2); err != nil {
		t.Fatal(err)
	}

	// 非法刷新请求
	request(t, h, "POST", "/refresh", "", "{", 400)
	request(t, h, "POST", "/refresh", "", `{"refresh_token":""}`, 401)
	request(t, h, "POST", "/refresh", "", `{"refresh_token":"unknown"}`, 401)

	// 并发刷新同一个 refresh_token：只能成功一次，防止重放
	const workers = 4
	codes := make([]int, workers)
	bodies := make([][]byte, workers)
	var wg sync.WaitGroup
	refreshBody := fmt.Sprintf(`{"refresh_token":%q}`, dev1.RefreshToken)
	for i := range workers {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			req := httptest.NewRequest("POST", "/refresh", strings.NewReader(refreshBody))
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			codes[idx] = rec.Code
			bodies[idx] = rec.Body.Bytes()
		}(i)
	}
	wg.Wait()

	var okCount int
	var rotated users.Login
	for i, code := range codes {
		switch code {
		case 200:
			okCount++
			if err := json.Unmarshal(bodies[i], &rotated); err != nil {
				t.Fatal(err)
			}
		case 401:
		default:
			t.Fatalf("并发刷新得到意外状态码 %d: %s", code, bodies[i])
		}
	}
	if okCount != 1 {
		t.Fatalf("并发刷新同一令牌应恰好成功 1 次，得到 %d 次 (%v)", okCount, codes)
	}
	if rotated.RefreshToken == "" || rotated.RefreshToken == dev1.RefreshToken {
		t.Fatal("刷新后未轮换刷新令牌")
	}
	request(t, h, "GET", "/me", rotated.Token, "", 200)
	request(t, h, "POST", "/refresh", "", refreshBody, 401)

	// 单端退出：需要合法 JSON 与非空 refresh_token，重复退出幂等返回 204
	request(t, h, "POST", "/logout", "", "{", 400)
	request(t, h, "POST", "/logout", "", `{"refresh_token":"  "}`, 400)
	logoutBody := fmt.Sprintf(`{"refresh_token":%q}`, rotated.RefreshToken)
	wOut := request(t, h, "POST", "/logout", "", logoutBody, 204)
	if wOut.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("退出响应缺少 Cache-Control: no-store")
	}
	request(t, h, "POST", "/logout", "", logoutBody, 204)
	request(t, h, "POST", "/refresh", "", logoutBody, 401)

	// 设备 2 未受影响，仍可刷新并拿到新令牌
	w2Ref := request(t, h, "POST", "/refresh", "", fmt.Sprintf(`{"refresh_token":%q}`, dev2.RefreshToken), 200)
	if w2Ref.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("刷新响应缺少 Cache-Control: no-store")
	}
	var dev2Next users.Login
	if err := json.Unmarshal(w2Ref.Body.Bytes(), &dev2Next); err != nil {
		t.Fatal(err)
	}

	// 全端退出：必须携带 JWT，撤销该用户的所有会话
	request(t, h, "POST", "/logout/all", "", "", 401)
	wAll := request(t, h, "POST", "/logout/all", dev2Next.Token, "", 204)
	if wAll.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("全端退出缺少 Cache-Control: no-store")
	}
	request(t, h, "POST", "/refresh", "", fmt.Sprintf(`{"refresh_token":%q}`, dev2Next.RefreshToken), 401)

	// 重新登录后封禁用户：无法刷新也无法再登录
	w3 := request(t, h, "POST", "/login", "", creds, 200)
	var dev3 users.Login
	if err := json.Unmarshal(w3.Body.Bytes(), &dev3); err != nil {
		t.Fatal(err)
	}
	// 修改密码：旧密码错误返回 401，新密码非法返回 400；成功后撤销其他设备旧会话并签发新会话
	wOther := request(t, h, "POST", "/login", "", creds, 200)
	var otherDev users.Login
	if err := json.Unmarshal(wOther.Body.Bytes(), &otherDev); err != nil {
		t.Fatal(err)
	}
	request(t, h, "POST", "/me/password", dev3.Token, `{"old_password":"wrong","new_password":"new secret"}`, 401)
	request(t, h, "POST", "/me/password", dev3.Token, `{"old_password":"test password","new_password":"   "}`, 400)
	wPass := request(t, h, "POST", "/me/password", dev3.Token, `{"old_password":"test password","new_password":"new secret"}`, 200)
	if wPass.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("修改密码缺少 Cache-Control: no-store")
	}
	var rotatedPass users.Login
	if err := json.Unmarshal(wPass.Body.Bytes(), &rotatedPass); err != nil {
		t.Fatal(err)
	}
	if rotatedPass.RefreshToken == "" || rotatedPass.RefreshToken == dev3.RefreshToken {
		t.Fatal("修改密码未签发新刷新令牌")
	}
	// 其他设备和改密前的刷新令牌均被撤销，旧密码不能再登录，新密码可正常登录
	request(t, h, "POST", "/refresh", "", fmt.Sprintf(`{"refresh_token":%q}`, otherDev.RefreshToken), 401)
	request(t, h, "POST", "/refresh", "", fmt.Sprintf(`{"refresh_token":%q}`, dev3.RefreshToken), 401)
	request(t, h, "POST", "/login", "", creds, 401)
	request(t, h, "POST", "/login", "", `{"handle":"alice","password":"new secret"}`, 200)
	request(t, h, "GET", "/me", rotatedPass.Token, "", 200)

	if err := cfg.DB.Model(&users.User{}).Where("id = ?", dev3.ID).Update("status", users.Banned).Error; err != nil {
		t.Fatal(err)
	}
	request(t, h, "POST", "/refresh", "", fmt.Sprintf(`{"refresh_token":%q}`, rotatedPass.RefreshToken), 401)
	request(t, h, "POST", "/login", "", `{"handle":"alice","password":"new secret"}`, 401)
}

func TestCredentialLimit(t *testing.T) {
	cfg := apitest.New(t, 1000)
	cfg.PerAuth = ratelimit.New("auth", 1, 1)
	h := cfg.Router(t.Context())
	request(t, h, "POST", "/login", "", "{", 400)
	request(t, h, "POST", "/users", "", "{}", 429)
	request(t, h, "POST", "/refresh", "", "{}", 429)
	request(t, h, "POST", "/logout", "", "{}", 429)
	request(t, h, "GET", "/me", "", "", 401)
}

func TestSoftJWTAuthGuestAndPersonalized(t *testing.T) {
	cfg := apitest.New(t, 1000)
	h := cfg.Router(t.Context())
	alice := signup(t, h, "alice")
	bob := signup(t, h, "bob")
	carol := signup(t, h, "carol")

	// Alice 和 Bob 各发一条帖；Carol 关注 Alice 并给 Alice 的帖子点赞
	var p1, p2 struct{ ID int64 }
	if err := json.Unmarshal(request(t, h, "POST", "/posts", alice, `{"body":"from alice"}`, 201).Body.Bytes(), &p1); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(request(t, h, "POST", "/posts", bob, `{"body":"from bob"}`, 201).Body.Bytes(), &p2); err != nil {
		t.Fatal(err)
	}
	request(t, h, "POST", "/users/alice/follow", carol, "", 204)
	request(t, h, "POST", fmt.Sprintf("/posts/%d/like", p1.ID), carol, "", 204)

	// 游客浏览全站最新流（含分页）：能看到未关注的全部公开帖子，且 liked 恒为 false
	wGuestPage1 := request(t, h, "GET", "/explore?limit=1", "", "", 200)
	if wGuestPage1.Header().Get("Vary") != "Authorization" {
		t.Fatal("/explore 缺少 Vary: Authorization")
	}
	var guestPage1 posts.Page
	if err := json.Unmarshal(wGuestPage1.Body.Bytes(), &guestPage1); err != nil {
		t.Fatal(err)
	}
	if len(guestPage1.Posts) != 1 || guestPage1.Posts[0].ID != p2.ID || guestPage1.Posts[0].Liked || guestPage1.NextCursor == nil {
		t.Fatalf("游客第一页异常: %+v", guestPage1)
	}
	var guestPage2 posts.Page
	if err := json.Unmarshal(request(t, h, "GET", fmt.Sprintf("/explore?limit=1&cursor=%d", *guestPage1.NextCursor), "", "", 200).Body.Bytes(), &guestPage2); err != nil {
		t.Fatal(err)
	}
	if len(guestPage2.Posts) != 1 || guestPage2.Posts[0].ID != p1.ID || guestPage2.Posts[0].Liked || guestPage2.NextCursor != nil {
		t.Fatalf("游客第二页异常: %+v", guestPage2)
	}

	// 登录态浏览同一全站最新流：Carol 看到自己点过赞的帖子 liked=true
	var carolExplore posts.Page
	if err := json.Unmarshal(request(t, h, "GET", "/explore?limit=10", carol, "", 200).Body.Bytes(), &carolExplore); err != nil {
		t.Fatal(err)
	}
	if len(carolExplore.Posts) != 2 || carolExplore.Posts[0].Liked || !carolExplore.Posts[1].Liked {
		t.Fatalf("登录态探索流个性化点赞状态错误: %+v", carolExplore.Posts)
	}

	// 单帖详情：游客 liked=false，Carol liked=true，非法/不存在返回 404
	var guestPost, carolPost posts.Listed
	if err := json.Unmarshal(request(t, h, "GET", fmt.Sprintf("/posts/%d", p1.ID), "", "", 200).Body.Bytes(), &guestPost); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(request(t, h, "GET", fmt.Sprintf("/posts/%d", p1.ID), carol, "", 200).Body.Bytes(), &carolPost); err != nil {
		t.Fatal(err)
	}
	if guestPost.Liked || !carolPost.Liked || guestPost.Handle != "alice" {
		t.Fatalf("单帖详情个性化状态错误: guest=%+v carol=%+v", guestPost, carolPost)
	}
	request(t, h, "GET", "/posts/bad", "", "", 404)
	request(t, h, "GET", "/posts/999999", "", "", 404)

	// 推荐关注：游客看到热门用户 alice，Carol 已关注 alice 且排除自己，因此看到 bob
	var guestSug, carolSug struct{ Users []users.Suggestion }
	if err := json.Unmarshal(request(t, h, "GET", "/suggestions", "", "", 200).Body.Bytes(), &guestSug); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(request(t, h, "GET", "/suggestions", carol, "", 200).Body.Bytes(), &carolSug); err != nil {
		t.Fatal(err)
	}
	if len(guestSug.Users) != 3 || guestSug.Users[0].Handle != "alice" {
		t.Fatalf("游客推荐列表异常: %+v", guestSug.Users)
	}
	if len(carolSug.Users) != 1 || carolSug.Users[0].Handle != "bob" {
		t.Fatalf("登录态推荐列表未过滤已关注与自己: %+v", carolSug.Users)
	}

	// 个人主页：游客 followed_by_me=false，Carol followed_by_me=true
	var guestProfile, carolProfile users.Profile
	if err := json.Unmarshal(request(t, h, "GET", "/users/alice", "", "", 200).Body.Bytes(), &guestProfile); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(request(t, h, "GET", "/users/alice", carol, "", 200).Body.Bytes(), &carolProfile); err != nil {
		t.Fatal(err)
	}
	if guestProfile.FollowedByMe || !carolProfile.FollowedByMe {
		t.Fatalf("个人主页关注状态错误: guest=%+v carol=%+v", guestProfile, carolProfile)
	}

	// 所有 SoftJWTAuth 端点收到无效 JWT 时都必须返回 401，而非降级成游客
	for _, path := range []string{"/explore", fmt.Sprintf("/posts/%d", p1.ID), "/suggestions", "/users/alice", "/users/alice/posts"} {
		request(t, h, "GET", path, "invalid.jwt.token", "", 401)
	}
}
