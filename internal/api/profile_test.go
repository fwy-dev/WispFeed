package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/fwy-dev/WispFeed/internal/apitest"
	"github.com/fwy-dev/WispFeed/internal/comments"
	"github.com/fwy-dev/WispFeed/internal/jobs"
	"github.com/fwy-dev/WispFeed/internal/media"
	"github.com/fwy-dev/WispFeed/internal/notify"
	"github.com/fwy-dev/WispFeed/internal/posts"
	"github.com/fwy-dev/WispFeed/internal/timeline"
	"github.com/fwy-dev/WispFeed/internal/users"
)

func makePNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	img.Set(0, 0, color.RGBA{R: 255, G: 80, B: 40, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func makeJPEG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	img.Set(1, 1, color.RGBA{R: 20, G: 120, B: 220, A: 255})
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, nil); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func uploadAvatar(t *testing.T, h http.Handler, token, filename string, data []byte, want int) *httptest.ResponseRecorder {
	t.Helper()
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	part, err := w.CreateFormFile("file", filename)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequestWithContext(t.Context(), "POST", "/me/avatar", &body)
	r.Header.Set("Authorization", "Bearer "+token)
	r.Header.Set("Content-Type", w.FormDataContentType())
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	if rec.Code != want {
		t.Fatalf("POST /me/avatar: got %d (%s), want %d", rec.Code, rec.Body.String(), want)
	}
	return rec
}

func TestProfileEditRenameAndAvatar(t *testing.T) {
	cfg := apitest.New(t, 1000)
	store := &testStorage{}
	cfg.Storage = store
	h := cfg.Router(t.Context())

	alice := signup(t, h, "alice")
	bob := signup(t, h, "bob")

	// Alice 发一条帖并评论，验证改名和换头像后全部视图自动同步
	var post struct{ ID int64 }
	json.Unmarshal(request(t, h, "POST", "/posts", alice, `{"body":"hello profile"}`, 201).Body.Bytes(), &post)
	request(t, h, "POST", fmt.Sprintf("/posts/%d/comments", post.ID), alice, `{"body":"first comment"}`, 201)

	// 简介和改名校验
	request(t, h, "PATCH", "/me", alice, `{}`, 400)
	request(t, h, "PATCH", "/me", alice, fmt.Sprintf(`{"bio":%q}`, strings.Repeat("简", 161)), 400)
	request(t, h, "PATCH", "/me", alice, `{"handle":"bad!"}`, 400)
	request(t, h, "PATCH", "/me", alice, `{"handle":"bob"}`, 409)

	// 同时更新简介与用户名
	var updated users.Account
	wPatch := request(t, h, "PATCH", "/me", alice, `{"handle":"alice_new","bio":"  hello world  "}`, 200)
	json.Unmarshal(wPatch.Body.Bytes(), &updated)
	if updated.Handle != "alice_new" || updated.Bio != "hello world" {
		t.Fatalf("更新资料响应错误: %+v", updated)
	}
	// 旧用户名不再可查，新用户名可查且原 JWT 仍然有效
	request(t, h, "GET", "/users/alice", "", "", 404)
	var prof users.Profile
	json.Unmarshal(request(t, h, "GET", "/users/alice_new", bob, "", 200).Body.Bytes(), &prof)
	if prof.Handle != "alice_new" || prof.Bio != "hello world" {
		t.Fatalf("个人主页未反映新用户名与简介: %+v", prof)
	}

	// 非图片头像被拒绝
	uploadAvatar(t, h, alice, "note.txt", []byte("not an image"), 415)

	// 上传 PNG 头像到私有存储并验证读取与透传
	pngBytes := makePNG(t)
	var acc1 users.Account
	json.Unmarshal(uploadAvatar(t, h, alice, "me.png", pngBytes, 200).Body.Bytes(), &acc1)
	if !strings.HasPrefix(acc1.AvatarURL, "/avatars/1/") || !strings.HasSuffix(acc1.AvatarURL, ".png") {
		t.Fatalf("头像路径异常: %+v", acc1)
	}
	wImg := request(t, h, "GET", acc1.AvatarURL, "", "", 200)
	if !bytes.Equal(wImg.Body.Bytes(), pngBytes) || wImg.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("头像下载内容或响应头异常")
	}

	// 验证帖子、评论、个人主页、推荐均带出最新 handle 和 avatar_url
	var explore posts.Page
	json.Unmarshal(request(t, h, "GET", "/explore", "", "", 200).Body.Bytes(), &explore)
	if len(explore.Posts) != 1 || explore.Posts[0].Handle != "alice_new" || explore.Posts[0].AvatarURL != acc1.AvatarURL {
		t.Fatalf("帖子未同步新用户名与头像: %+v", explore.Posts)
	}
	var cPage comments.Page
	json.Unmarshal(request(t, h, "GET", fmt.Sprintf("/posts/%d/comments", post.ID), "", "", 200).Body.Bytes(), &cPage)
	if len(cPage.Comments) != 1 || cPage.Comments[0].Handle != "alice_new" || cPage.Comments[0].AvatarURL != acc1.AvatarURL {
		t.Fatalf("评论未同步新用户名与头像: %+v", cPage.Comments)
	}

	// 再次上传 JPEG 替换头像：旧头像立即 404，并入队 media.remove 异步清理 MinIO 旧对象
	oldKey := strings.TrimPrefix(acc1.AvatarURL, "/")
	jpgBytes := makeJPEG(t)
	var acc2 users.Account
	json.Unmarshal(uploadAvatar(t, h, alice, "me.jpg", jpgBytes, 200).Body.Bytes(), &acc2)
	if acc2.AvatarURL == acc1.AvatarURL || !strings.HasSuffix(acc2.AvatarURL, ".jpg") {
		t.Fatalf("替换头像未生成新路径: %+v", acc2)
	}
	request(t, h, "GET", acc1.AvatarURL, "", "", 404)
	wJpg := request(t, h, "GET", acc2.AvatarURL, "", "", 200)
	if !bytes.Equal(wJpg.Body.Bytes(), jpgBytes) {
		t.Fatal("新头像内容不匹配")
	}

	worker := jobs.NewWorker(cfg.DB)
	worker.Handle(timeline.FanOut, cfg.Timelines.RunFanOut)
	worker.Handle(notify.Comment, func(context.Context, []byte) error { return nil })
	worker.Handle(media.RemoveObjects, media.RemovalHandler(store, time.Minute))
	for {
		ok, err := worker.RunOne(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if !ok {
			break
		}
	}
	if _, stillThere := store.objects[oldKey]; stillThere {
		t.Fatalf("旧头像对象 %q 未被清理", oldKey)
	}

	// 清除头像与清空简介
	var cleared users.Account
	json.Unmarshal(request(t, h, "DELETE", "/me/avatar", alice, "", 200).Body.Bytes(), &cleared)
	if cleared.AvatarURL != "" {
		t.Fatalf("移除头像后仍返回 avatar_url: %+v", cleared)
	}
	request(t, h, "GET", acc2.AvatarURL, "", "", 404)

	var clearedBio users.Account
	json.Unmarshal(request(t, h, "PATCH", "/me", alice, `{"bio":""}`, 200).Body.Bytes(), &clearedBio)
	if clearedBio.Bio != "" {
		t.Fatalf("清空简介失败: %+v", clearedBio)
	}
}
