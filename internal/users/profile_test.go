package users_test

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/fwy-dev/WispFeed/internal/apitest"
)

// 检查令牌归属、个人资料和不同访问者看到的内容
func TestProfiles(t *testing.T) {
	cfg := apitest.New(t, 1000)
	db := cfg.DB
	mux := cfg.Router(t.Context())
	// 发送请求并返回状态码和响应体
	call := func(method, path, token, body string) (int, string) {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec.Code, strings.TrimSpace(rec.Body.String())
	}
	tokens := map[string]string{}
	for _, h := range []string{"alice", "bob", "carol", "dave", "erin"} {
		_, body := call("POST", "/users", "", fmt.Sprintf(`{"handle":%q,"password":"test password"}`, h))
		var out struct{ Token string }
		json.Unmarshal([]byte(body), &out)
		tokens[h] = out.Token
	}
	// 三个账号的粉丝数依次为三、二、一
	for _, f := range [][2]string{{"bob", "alice"}, {"carol", "alice"}, {"dave", "alice"},
		{"carol", "bob"}, {"alice", "bob"}, {"dave", "carol"}} {
		call("POST", "/users/"+f[1]+"/follow", tokens[f[0]], "")
	}
	if err := db.WithContext(t.Context()).Exec(`insert into posts (user_id, body) values (1, 'a'), (1, 'b')`).Error; err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name, path, token string
		status            int
		want              string // 忽略注册时间字段后的响应体
	}{
		{"who am I", "/me", tokens["bob"], 200, `{"handle":"bob","id":2}`},
		{"a profile I follow", "/users/alice", tokens["bob"], 200,
			`{"followed_by_me":true,"followers":3,"following":1,"handle":"alice","id":1,"posts":2}`},
		{"one I don't", "/users/carol", tokens["bob"], 200,
			`{"followed_by_me":false,"followers":1,"following":2,"handle":"carol","id":3,"posts":0}`},
		{"for nobody", "/users/alice", "", 200,
			`{"followed_by_me":false,"followers":3,"following":1,"handle":"alice","id":1,"posts":2}`},
		{"nobody by that name", "/users/zed", "", 404, `{"error":"no such user"}`},
		{"who to follow, for guest", "/suggestions", "", 200,
			`{"users":[{"followers":3,"handle":"alice"},{"followers":2,"handle":"bob"},` +
				`{"followers":1,"handle":"carol"}]}`},
		{"who to follow, for erin", "/suggestions", tokens["erin"], 200,
			`{"users":[{"followers":3,"handle":"alice"},{"followers":2,"handle":"bob"},` +
				`{"followers":1,"handle":"carol"}]}`},
		{"not the ones dave follows", "/suggestions", tokens["dave"], 200,
			`{"users":[{"followers":2,"handle":"bob"},{"followers":0,"handle":"erin"}]}`},
	} {
		status, body := call("GET", tc.path, tc.token, "")
		var got map[string]any
		json.Unmarshal([]byte(body), &got)
		delete(got, "joined")
		b, _ := json.Marshal(got)
		if status != tc.status || string(b) != tc.want {
			t.Errorf("%s: got %d %s, want %d %s", tc.name, status, b, tc.status, tc.want)
		}
	}
}
