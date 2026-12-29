package api_test

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/fwy-dev/WispFeed/internal/apitest"
	"github.com/fwy-dev/WispFeed/internal/users"
)

func TestSuggestionsFilterBeforeLimit(t *testing.T) {
	cfg := apitest.New(t, 1000)
	h := cfg.Router(t.Context())
	token := signup(t, h, "viewer")

	// 榜首被封禁，随后 50 人已关注，余下 4 人粉丝数相同。
	if err := cfg.DB.WithContext(t.Context()).Exec(`
        insert into users (handle, password_hash, status, followers_count)
        values ('blocked', '!', 'banned', 100);
        insert into users (handle, password_hash, followers_count)
        select 'author' || n, '!', case when n <= 50 then 1 else 0 end
        from generate_series(1, 54) n order by n;
        insert into follows (follower_id, followee_id)
        select viewer.id, author.id from users viewer cross join users author
        where viewer.handle = 'viewer' and author.followers_count = 1
    `).Error; err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		token string
		want  []string
	}{
		{"", []string{"author1", "author2", "author3"}},
		{token, []string{"author51", "author52", "author53"}},
	} {
		var response struct{ Users []users.Suggestion }
		body := request(t, h, "GET", "/suggestions", tc.token, "", 200).Body
		if err := json.NewDecoder(body).Decode(&response); err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, user := range response.Users {
			got = append(got, user.Handle)
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("推荐账号 = %v，期望 %v", got, tc.want)
		}
	}
}
