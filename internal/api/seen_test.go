package api_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/fwy-dev/WispFeed/internal/apitest"
	"github.com/redis/go-redis/v9"
)

func TestRecommendationSeen(t *testing.T) {
	cfg := apitest.New(t, 1000)
	ctx := t.Context()
	h := cfg.Router(ctx)
	a, b := signup(t, h, "alice"), signup(t, h, "bob")
	request(t, h, "GET", "/me/seen", "", "", 401)
	request(t, h, "POST", "/me/seen", "", `{"post_ids":[1]}`, 401)
	for _, body := range []string{`{}`, `{"post_ids":[0]}`, `{"post_ids":[` + strings.Repeat("1,", 50) + `1]}`} {
		request(t, h, "POST", "/me/seen", b, body, 400)
	}
	check := func(token string, want string) {
		t.Helper()
		w := request(t, h, "GET", "/me/seen", token, "", 200)
		if strings.TrimSpace(w.Body.String()) != want || !strings.Contains(w.Header().Get("Cache-Control"), "no-store") {
			t.Fatalf("seen response %s", w.Body.String())
		}
	}
	check(b, `{"post_ids":[]}`)
	request(t, h, "POST", "/posts", a, `{"body":"event"}`, 201)
	for i := 0; i < 2; i++ {
		request(t, h, "POST", "/me/seen", b, `{"post_ids":[1,1,12345],"user_id":1}`, 204)
	}
	check(b, `{"post_ids":[1]}`)
	check(a, `{"post_ids":[]}`)
	key := "seen:user:2"
	if ttl := cfg.Redis.TTL(ctx, key).Val(); ttl < 6*24*time.Hour || ttl > 7*24*time.Hour {
		t.Fatalf("ttl=%s", ttl)
	}
	now := time.Now()
	if err := cfg.Redis.ZAdd(ctx, key, redis.Z{Score: float64(now.Add(-8 * 24 * time.Hour).UnixMilli()), Member: "77"}).Err(); err != nil {
		t.Fatal(err)
	}
	check(b, `{"post_ids":[1]}`)
	entries := make([]redis.Z, 1000)
	for i := range entries {
		entries[i] = redis.Z{Score: float64(now.Add(-time.Hour).UnixMilli()), Member: fmt.Sprint(100 + i)}
	}
	if err := cfg.Redis.ZAdd(ctx, key, entries...).Err(); err != nil {
		t.Fatal(err)
	}
	request(t, h, "POST", "/me/seen", b, `{"post_ids":[1]}`, 204)
	w := request(t, h, "GET", "/me/seen", b, "", 200)
	var got struct {
		IDs []int64 `json:"post_ids"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || len(got.IDs) != 1000 || got.IDs[0] != 1 || cfg.Redis.ZCard(ctx, key).Val() != 1000 {
		t.Fatalf("trim failed: %v, got %d", err, len(got.IDs))
	}
}
