package api_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/fwy-dev/WispFeed/internal/apitest"
	"github.com/fwy-dev/WispFeed/internal/posts"
)

func TestPublishIdempotency(t *testing.T) {
	cfg := apitest.New(t, 1000)
	h := cfg.Router(t.Context())
	alice, bob := signup(t, h, "alice"), signup(t, h, "bob")
	db := cfg.DB.WithContext(t.Context())
	if err := db.Exec(`insert into post_media (user_id,media_type,object_key,size_bytes,status)
        values (1,'image','first',10,'ready'),(1,'video','second',20,'ready')`).Error; err != nil {
		t.Fatal(err)
	}

	const payload = `{"body":"演出","media_ids":[2,1],"client_request_id":"show-1"}`
	const n = 20
	start := make(chan struct{})
	results := make(chan *httptest.ResponseRecorder, n)
	for range n {
		go func() {
			r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/posts", strings.NewReader(payload))
			r.Header.Set("Authorization", "Bearer "+alice)
			w := httptest.NewRecorder()
			<-start
			h.ServeHTTP(w, r)
			results <- w
		}()
	}
	close(start)
	var original string
	status := map[int]int{}
	for range n {
		res := <-results
		status[res.Code]++
		if original == "" {
			original = res.Body.String()
		}
		if res.Body.String() != original {
			t.Errorf("different publish responses: %s vs %s", original, res.Body)
		}
	}
	if status[201] != 1 || status[200] != n-1 {
		t.Fatalf("statuses %v, response %s", status, original)
	}
	var post posts.Published
	if err := json.Unmarshal([]byte(original), &post); err != nil || post.ID <= 0 || post.UserID != 1 || post.CreatedAt.IsZero() || post.Body != "演出" ||
		len(post.Attachments) != 2 || post.Attachments[0].MediaID != 2 || post.Attachments[1].MediaID != 1 || strings.Contains(original, "show-1") {
		t.Fatalf("invalid publish response: %s, %v", original, err)
	}
	// 响应丢失后重试必须绕过已被绑定的附件，且不得再次投递。
	if retry := request(t, h, "POST", "/posts", alice, payload, 200); retry.Body.String() != original {
		t.Fatal(retry.Body)
	}
	for _, other := range []string{
		`{"body":"新正文","media_ids":[2,1],"client_request_id":"show-1"}`,
		`{"body":"演出","media_ids":[1,2],"client_request_id":"show-1"}`,
		`{"body":"演出","media_ids":[2,3],"client_request_id":"show-1"}`,
		`{"body":"演出","client_request_id":"show-1"}`,
	} {
		request(t, h, "POST", "/posts", alice, other, 409)
	}
	var total, bound, fanout, allJobs int
	err := db.Raw(`select (select count(*) from posts),
        (select count(*) from post_media where post_id=?),
        (select count(*) from jobs where kind='fanout' and (payload->>'post')::bigint=? and payload->>'author'='1'),
        (select count(*) from jobs)`, post.ID, post.ID).Row().Scan(&total, &bound, &fanout, &allJobs)
	if err != nil || total != 1 || bound != 2 || fanout != 1 || allJobs != 1 {
		t.Fatalf("posts=%d bound=%d fanout=%d jobs=%d err=%v", total, bound, fanout, allJobs, err)
	}

	// 同一编号在另一个账号下可以独立发布。文本完全相同也不能跨请求去重。
	const text = `{"body":"演出","client_request_id":"show-1"}`
	first := request(t, h, "POST", "/posts", bob, text, 201)
	if replay := request(t, h, "POST", "/posts", bob, text, 200); replay.Body.String() != first.Body.String() {
		t.Fatalf("wrong replay: %s", replay.Body)
	}
	request(t, h, "POST", "/posts", bob, `{"body":"演出","client_request_id":"show-2"}`, 201)
	for range 2 {
		request(t, h, "POST", "/posts", bob, `{"body":"演出"}`, 201)
	}
	for _, key := range []string{"", "   ", "bad/id", strings.Repeat("a", 65)} {
		request(t, h, "POST", "/posts", alice, fmt.Sprintf(`{"body":"x","client_request_id":%q}`, key), 400)
	}
	request(t, h, "DELETE", fmt.Sprintf("/posts/%d", post.ID), alice, "", 204)
	request(t, h, "POST", "/posts", alice, text, 201)
}

func TestPublishRequestIDRollsBackWithFanOut(t *testing.T) {
	cfg := apitest.New(t, 1000)
	h := cfg.Router(t.Context())
	alice := signup(t, h, "alice")
	db := cfg.DB.WithContext(t.Context())
	if err := db.Exec(`insert into post_media(user_id,media_type,object_key,size_bytes,status)
        values (1,'image','retry',10,'ready')`).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`insert into jobs (id,kind,payload) overriding system value values(1,'reserved','{}')`).Error; err != nil {
		t.Fatal(err)
	}
	const payload = `{"media_ids":[1],"client_request_id":"retry"}`
	request(t, h, "POST", "/posts", alice, payload, 500)
	var count int
	if err := db.Raw(`select (select count(*) from posts)+(select count(*) from post_media where post_id is not null)`).Row().Scan(&count); err != nil || count != 0 {
		t.Fatalf("partial commit: %d %v", count, err)
	}
	request(t, h, "POST", "/posts", alice, payload, 201)
	request(t, h, "POST", "/posts", alice, payload, 200)
}
