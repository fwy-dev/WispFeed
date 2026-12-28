package api_test

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/fwy-dev/WispFeed/internal/apitest"
	"github.com/fwy-dev/WispFeed/internal/posts"
	"github.com/fwy-dev/WispFeed/internal/users"
)

func TestSocialListsAndMyLikedPosts(t *testing.T) {
	cfg := apitest.New(t, 1000)
	h := cfg.Router(t.Context())

	alice := signup(t, h, "alice")
	bob := signup(t, h, "bob")
	carol := signup(t, h, "carol")
	dave := signup(t, h, "dave")

	// alice 关注 bob、carol、dave；bob 和 carol 关注 alice
	request(t, h, "POST", "/users/bob/follow", alice, "", 204)
	request(t, h, "POST", "/users/carol/follow", alice, "", 204)
	request(t, h, "POST", "/users/dave/follow", alice, "", 204)
	request(t, h, "POST", "/users/alice/follow", bob, "", 204)
	request(t, h, "POST", "/users/alice/follow", carol, "", 204)
	// bob 也关注 dave，用于校验登录态个性化 followed_by_me
	request(t, h, "POST", "/users/dave/follow", bob, "", 204)

	// 1) 查询 alice 的关注列表（limit=2 游标分页），以 bob 身份查看
	var fPage1 users.SocialPage
	w1 := request(t, h, "GET", "/users/alice/following?limit=2", bob, "", 200)
	if w1.Header().Get("Vary") != "Authorization" {
		t.Fatal("expected Vary: Authorization on /following")
	}
	if err := json.Unmarshal(w1.Body.Bytes(), &fPage1); err != nil {
		t.Fatal(err)
	}
	if len(fPage1.Users) != 2 || fPage1.Users[0].Handle != "dave" || !fPage1.Users[0].FollowedByMe || fPage1.Users[1].Handle != "carol" || fPage1.Users[1].FollowedByMe || fPage1.NextCursor == nil {
		t.Fatalf("following page 1 mismatch: %+v", fPage1)
	}

	var fPage2 users.SocialPage
	w2 := request(t, h, "GET", fmt.Sprintf("/users/alice/following?limit=2&cursor=%d", *fPage1.NextCursor), "", "", 200)
	if err := json.Unmarshal(w2.Body.Bytes(), &fPage2); err != nil {
		t.Fatal(err)
	}
	if len(fPage2.Users) != 1 || fPage2.Users[0].Handle != "bob" || fPage2.Users[0].FollowedByMe || fPage2.NextCursor != nil {
		t.Fatalf("following page 2 mismatch: %+v", fPage2)
	}

	// 2) 查询 alice 的粉丝列表（游客与登录态）
	var flwPage users.SocialPage
	if err := json.Unmarshal(request(t, h, "GET", "/users/alice/followers?limit=10", alice, "", 200).Body.Bytes(), &flwPage); err != nil {
		t.Fatal(err)
	}
	if len(flwPage.Users) != 2 || flwPage.Users[0].Handle != "carol" || !flwPage.Users[0].FollowedByMe || flwPage.Users[1].Handle != "bob" || !flwPage.Users[1].FollowedByMe {
		t.Fatalf("followers mismatch: %+v", flwPage)
	}

	// 不存在的用户返回 404
	request(t, h, "GET", "/users/nobody/following", "", "", 404)
	request(t, h, "GET", "/users/nobody/followers", "", "", 404)

	// 3) 我赞过的帖子列表（GET /me/likes，分页并保持 liked=true）
	request(t, h, "POST", "/posts", bob, `{"body":"bob post 1"}`, 201)
	request(t, h, "POST", "/posts", carol, `{"body":"carol post 2"}`, 201)
	request(t, h, "POST", "/posts", dave, `{"body":"dave post 3"}`, 201)

	request(t, h, "POST", "/posts/1/like", alice, "", 204)
	request(t, h, "POST", "/posts/3/like", alice, "", 204)

	var liked1 posts.Page
	if err := json.Unmarshal(request(t, h, "GET", "/me/likes?limit=1", alice, "", 200).Body.Bytes(), &liked1); err != nil {
		t.Fatal(err)
	}
	if len(liked1.Posts) != 1 || liked1.Posts[0].ID != 3 || !liked1.Posts[0].Liked || liked1.NextCursor == nil {
		t.Fatalf("liked page 1 mismatch: %+v", liked1)
	}
	var liked2 posts.Page
	if err := json.Unmarshal(request(t, h, "GET", fmt.Sprintf("/me/likes?limit=1&cursor=%d", *liked1.NextCursor), alice, "", 200).Body.Bytes(), &liked2); err != nil {
		t.Fatal(err)
	}
	if len(liked2.Posts) != 1 || liked2.Posts[0].ID != 1 || !liked2.Posts[0].Liked || liked2.NextCursor != nil {
		t.Fatalf("liked page 2 mismatch: %+v", liked2)
	}

	// 取消赞后从 /me/likes 消失
	request(t, h, "DELETE", "/posts/3/like", alice, "", 204)
	var likedAfterUnlike posts.Page
	if err := json.Unmarshal(request(t, h, "GET", "/me/likes", alice, "", 200).Body.Bytes(), &likedAfterUnlike); err != nil {
		t.Fatal(err)
	}
	if len(likedAfterUnlike.Posts) != 1 || likedAfterUnlike.Posts[0].ID != 1 {
		t.Fatalf("liked after unlike mismatch: %+v", likedAfterUnlike)
	}
}
