package api_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/fwy-dev/WispFeed/internal/apitest"
	"github.com/fwy-dev/WispFeed/internal/ratelimit"
	"github.com/fwy-dev/WispFeed/internal/users"
)

func TestAdminPermissionsAndModeration(t *testing.T) {
	cfg := apitest.New(t, 1000)
	h := cfg.Router(t.Context())
	moderator := signup(t, h, "moderator")
	var member users.Login
	created := request(t, h, "POST", "/users", "", `{"handle":"reader","password":"test password","is_admin":true}`, 201)
	if err := json.Unmarshal(created.Body.Bytes(), &member); err != nil {
		t.Fatal(err)
	}
	token := member.Token
	request(t, h, "POST", "/posts", token, `{"body":"original"}`, 201)
	request(t, h, "POST", "/posts/1/comments", token, `{"body":"root"}`, 201)
	request(t, h, "POST", "/posts/1/comments", token, `{"body":"reply","parent_id":1}`, 201)

	for _, route := range []string{
		"GET /admin/posts",
		"GET /admin/comments",
		"GET /admin/users",
		"DELETE /admin/posts/1",
		"DELETE /admin/comments/2",
		"PUT /admin/users/1/ban",
		"DELETE /admin/users/1/ban",
	} {
		method, path, _ := strings.Cut(route, " ")
		request(t, h, method, path, "", "", 401)
		request(t, h, method, path, token, "", 403)
	}
	moderatorCreds := `{"handle":"moderator","password":"test password"}`
	memberCreds := `{"handle":"reader","password":"test password"}`
	request(t, h, "POST", "/admin/login", "", `{"handle":"reader","password":"wrong password"}`, 401)
	request(t, h, "POST", "/admin/login", "", `{"handle":"nobody","password":"test password"}`, 401)
	request(t, h, "POST", "/admin/login", "", memberCreds, 403)
	var readerSessions int64
	if err := cfg.DB.WithContext(t.Context()).Raw("select count(*) from user_sessions where user_id = 2").Scan(&readerSessions).Error; err != nil {
		t.Fatal(err)
	}
	if readerSessions != 1 {
		t.Fatalf("普通用户尝试登录管理后台不应创建会话，当前会话数=%d", readerSessions)
	}

	db := cfg.DB.WithContext(t.Context())
	grant := func(on bool) {
		t.Helper()
		if err := db.Exec("update users set is_admin=? where handle='moderator'", on).Error; err != nil {
			t.Fatal(err)
		}
	}
	grant(true)
	adminLogin := request(t, h, "POST", "/admin/login", "", moderatorCreds, 200)
	if adminLogin.Header().Get("Cache-Control") != "no-store" || !strings.Contains(adminLogin.Body.String(), `"is_admin":true`) {
		t.Fatalf("unexpected admin login response: %s", adminLogin.Body)
	}
	var adminSession users.Login
	if err := json.Unmarshal(adminLogin.Body.Bytes(), &adminSession); err != nil || adminSession.Token == "" || adminSession.RefreshToken == "" {
		t.Fatalf("invalid admin login payload: %v", err)
	}
	request(t, h, "GET", "/admin/users", adminSession.Token, "", 200)
	// 管理 Cookie 与 Nginx auth_request 鉴权验证：普通用户 403，管理员 204 并可用 Cookie 通过 /admin/auth-check。
	request(t, h, "POST", "/admin/session-cookie", token, "", 403)
	cookieRec := request(t, h, "POST", "/admin/session-cookie", adminSession.Token, "", 204)
	if len(cookieRec.Result().Cookies()) != 1 {
		t.Fatal("missing admin session cookie")
	}
	request(t, h, "GET", "/admin/auth-check", "", "", 401)
	request(t, h, "GET", "/admin/auth-check", token, "", 403)
	request(t, h, "GET", "/admin/auth-check", adminSession.Token, "", 204)
	request(t, h, "GET", "/admin/ops/monitoring", token, "", 403)
	request(t, h, "GET", "/admin/ops/monitoring", adminSession.Token, "", 200)
	status := request(t, h, "GET", "/admin/ops/status", adminSession.Token, "", 200)
	if !strings.Contains(status.Body.String(), `"enabled":false`) {
		t.Fatal("未配置执行器时必须禁用操作")
	}
	for _, path := range []string{"/admin/ops/bench/run", "/admin/ops/seed/run"} {
		request(t, h, "POST", path, token, "{}", 403)
		request(t, h, "POST", path, adminSession.Token, "{}", 503)
	}
	if !strings.Contains(request(t, h, "GET", "/me", moderator, "", 200).Body.String(), `"is_admin":true`) {
		t.Fatal("missing admin flag")
	}
	list := request(t, h, "GET", "/admin/users?handle=reader", moderator, "", 200)
	body := list.Body.String()
	if !strings.Contains(body, "reader") || strings.Contains(body, "moderator") ||
		strings.Contains(body, "password") || !strings.Contains(list.Header().Get("Cache-Control"), "no-store") {
		t.Fatalf("unexpected response %s", list.Body)
	}
	request(t, h, "PUT", "/admin/users/1/ban", moderator, "", 404)
	request(t, h, "DELETE", "/admin/posts/0", moderator, "", 400)
	request(t, h, "GET", "/admin/posts", moderator, "", 200)
	replies := request(t, h, "GET", "/admin/comments?limit=1", moderator, "", 200)
	if !strings.Contains(replies.Body.String(), `"root_id":1`) || !strings.Contains(replies.Body.String(), `"next_cursor":2`) {
		t.Fatal(replies.Body.String())
	}
	request(t, h, "DELETE", "/admin/comments/2", moderator, "", 204)
	request(t, h, "DELETE", "/admin/comments/2", moderator, "", 404)
	var total, children int
	err := db.Raw(`
		select comments_count, reply_count
		from posts join comments on comments.post_id = posts.id
		where comments.id = 1`).Row().Scan(&total, &children)
	if err != nil || total != 1 || children != 0 {
		t.Fatalf("counts %d %d err=%v", total, children, err)
	}
	request(t, h, "POST", "/posts/1/comments", token, `{"body":"another","parent_id":1}`, 201)
	request(t, h, "DELETE", "/admin/comments/1", moderator, "", 204)
	if got := request(t, h, "GET", "/admin/comments", moderator, "", 200); !strings.Contains(got.Body.String(), `"comments":[]`) {
		t.Fatal(got.Body.String())
	}
	request(t, h, "DELETE", "/admin/posts/1", moderator, "", 204)
	request(t, h, "GET", "/posts/1", token, "", 404)

	request(t, h, "PUT", "/admin/users/2/ban", moderator, "", 204)
	request(t, h, "POST", "/posts", token, `{"body":"blocked"}`, 401)
	request(t, h, "POST", "/messages/1", token, `{"body":"blocked"}`, 401)
	creds := `{"handle":"reader","password":"test password"}`
	request(t, h, "POST", "/login", "", creds, 401)
	request(t, h, "DELETE", "/admin/users/2/ban", moderator, "", 204)
	request(t, h, "POST", "/refresh", "", `{"refresh_token":"`+member.RefreshToken+`"}`, 401)
	request(t, h, "POST", "/login", "", creds, 200)

	grant(false)
	request(t, h, "POST", "/admin/login", "", moderatorCreds, 403)
	request(t, h, "GET", "/admin/users", moderator, "", 403)
	request(t, h, "PUT", "/admin/users/2/ban", moderator, "", 403)
}

func TestGrafanaQuotaIsIndependent(t *testing.T) {
	cfg := apitest.New(t, 1000)
	cfg.PerIP = ratelimit.New("ip", 1, 1)
	cfg.PerGrafana = ratelimit.New("grafana", 2, 1)
	h := cfg.Router(t.Context())
	request(t, h, "GET", "/admin/auth-check", "", "", 401)
	request(t, h, "GET", "/admin/auth-check", "", "", 401)
	request(t, h, "GET", "/admin/auth-check", "", "", 429)
	request(t, h, "GET", "/explore", "", "", 200)
	request(t, h, "GET", "/explore", "", "", 429)
}
