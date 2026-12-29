package api_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/fwy-dev/WispFeed/internal/apitest"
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
	db := cfg.DB.WithContext(t.Context())
	grant := func(on bool) {
		t.Helper()
		if err := db.Exec("update users set is_admin=? where handle='moderator'", on).Error; err != nil {
			t.Fatal(err)
		}
	}
	grant(true)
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
	request(t, h, "GET", "/admin/users", moderator, "", 403)
	request(t, h, "PUT", "/admin/users/2/ban", moderator, "", 403)
}
