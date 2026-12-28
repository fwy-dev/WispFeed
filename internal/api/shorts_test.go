package api_test

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/fwy-dev/WispFeed/internal/apitest"
	"github.com/fwy-dev/WispFeed/internal/likes"
	"github.com/fwy-dev/WispFeed/internal/posts"
)

func TestExploreVideosFeed(t *testing.T) {
	cfg := apitest.New(t, 1000)
	ctx := t.Context()
	h := cfg.Router(ctx)

	alice := signup(t, h, "alice")
	bob := signup(t, h, "bob")

	// 准备图片、已就绪视频、带封面与播放版视频等附件
	coverKey := "private/clip2.jpg"
	playbackKey := "private/clip2-play.mp4"
	playbackSize := int64(750)
	uploads := []posts.PostMedia{
		{UserID: 1, MediaType: posts.MediaImage, Status: posts.MediaReady, ObjectKey: "private/photo.png", SizeBytes: 120},
		{UserID: 1, MediaType: posts.MediaVideo, Status: posts.MediaReady, ObjectKey: "private/clip1.mp4", SizeBytes: 500},
		{UserID: 1, MediaType: posts.MediaVideo, Status: posts.MediaReady, ObjectKey: "private/clip2.mp4", CoverKey: &coverKey, PlaybackKey: &playbackKey, PlaybackSizeBytes: &playbackSize, SizeBytes: 800},
		{UserID: 1, MediaType: posts.MediaImage, Status: posts.MediaReady, ObjectKey: "private/thumb.png", SizeBytes: 90},
		{UserID: 1, MediaType: posts.MediaVideo, Status: posts.MediaReady, ObjectKey: "private/clip3.mp4", SizeBytes: 950},
	}
	if err := cfg.DB.WithContext(ctx).Create(&uploads).Error; err != nil {
		t.Fatal(err)
	}

	// 1) 纯文本帖（不应出现在 /explore/videos）
	request(t, h, "POST", "/posts", alice, `{"body":"plain text"}`, 201)
	// 2) 纯图片帖（不应出现在 /explore/videos）
	request(t, h, "POST", "/posts", alice, fmt.Sprintf(`{"body":"only photo","media_ids":[%d]}`, uploads[0].ID), 201)
	// 3) 视频帖 1
	w1 := request(t, h, "POST", "/posts", alice, fmt.Sprintf(`{"body":"short one","media_ids":[%d]}`, uploads[1].ID), 201)
	// 4) 视频帖 2（带封面与播放版）
	w2 := request(t, h, "POST", "/posts", alice, fmt.Sprintf(`{"body":"short two","media_ids":[%d]}`, uploads[2].ID), 201)
	// 5) 混合图文+视频帖（包含视频，应出现）
	w3 := request(t, h, "POST", "/posts", alice, fmt.Sprintf(`{"body":"short three","media_ids":[%d,%d]}`, uploads[3].ID, uploads[4].ID), 201)

	var p1, p2, p3 posts.Published
	for _, pair := range []struct {
		raw []byte
		dst *posts.Published
	}{{w1.Body.Bytes(), &p1}, {w2.Body.Bytes(), &p2}, {w3.Body.Bytes(), &p3}} {
		if err := json.Unmarshal(pair.raw, pair.dst); err != nil {
			t.Fatal(err)
		}
	}

	// Bob 点赞最新的视频帖并折叠点赞数
	request(t, h, "POST", fmt.Sprintf("/posts/%d/like", p3.ID), bob, "", 204)
	if _, err := likes.NewRepository(cfg.DB).Fold(ctx); err != nil {
		t.Fatal(err)
	}

	// 游客分页查询第一页（limit=2）
	res1 := request(t, h, "GET", "/explore/videos?limit=2", "", "", 200)
	if res1.Header().Get("Vary") != "Authorization" {
		t.Fatalf("expected Vary: Authorization, got %q", res1.Header().Get("Vary"))
	}
	var page1 posts.Page
	if err := json.Unmarshal(res1.Body.Bytes(), &page1); err != nil {
		t.Fatal(err)
	}
	if len(page1.Posts) != 2 || page1.Posts[0].ID != p3.ID || page1.Posts[1].ID != p2.ID {
		t.Fatalf("page1 posts = %+v, want [%d, %d]", page1.Posts, p3.ID, p2.ID)
	}
	if page1.Posts[0].Liked || page1.Posts[0].Likes != 1 {
		t.Fatalf("guest view should have liked=false, likes=1, got %+v", page1.Posts[0])
	}
	if page1.NextCursor == nil || *page1.NextCursor != p2.ID {
		t.Fatalf("page1 next_cursor = %v, want %d", page1.NextCursor, p2.ID)
	}
	// 验证播放版与封面地址映射
	if len(page1.Posts[1].Attachments) != 1 ||
		page1.Posts[1].Attachments[0].URL != fmt.Sprintf("/media/%d/playback", uploads[2].ID) ||
		page1.Posts[1].Attachments[0].CoverURL != fmt.Sprintf("/media/%d/cover", uploads[2].ID) {
		t.Fatalf("unexpected video attachment urls: %+v", page1.Posts[1].Attachments)
	}

	// 游客查询第二页，仅剩最早一条视频帖，不包含纯文和纯图帖
	res2 := request(t, h, "GET", fmt.Sprintf("/explore/videos?limit=2&cursor=%d", *page1.NextCursor), "", "", 200)
	var page2 posts.Page
	if err := json.Unmarshal(res2.Body.Bytes(), &page2); err != nil {
		t.Fatal(err)
	}
	if len(page2.Posts) != 1 || page2.Posts[0].ID != p1.ID || page2.NextCursor != nil {
		t.Fatalf("page2 = %+v, want only post %d with nil cursor", page2, p1.ID)
	}

	// 登录态查询带个性化 liked=true
	signedRes := request(t, h, "GET", "/explore/videos?limit=2", bob, "", 200)
	var signedPage posts.Page
	if err := json.Unmarshal(signedRes.Body.Bytes(), &signedPage); err != nil {
		t.Fatal(err)
	}
	if len(signedPage.Posts) != 2 || !signedPage.Posts[0].Liked || signedPage.Posts[1].Liked {
		t.Fatalf("signed view liked mismatch: %+v", signedPage.Posts)
	}

	// 非法令牌返回 401
	request(t, h, "GET", "/explore/videos", "invalid.jwt.token", "", 401)
}
