package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fwy-dev/WispFeed/internal/apitest"
	"github.com/fwy-dev/WispFeed/internal/jobs"
	"github.com/fwy-dev/WispFeed/internal/media"
	"github.com/fwy-dev/WispFeed/internal/posts"
)

type testStorage struct {
	key, mime, removed string
	data               []byte
	failure            error
	objects            map[string][]byte
}

type testFile struct{ *bytes.Reader }

func (f testFile) Close() error { return nil }

func (s *testStorage) Open(ctx context.Context, key string) (io.ReadSeekCloser, error) {
	if s.failure != nil {
		return nil, s.failure
	}
	data, ok := s.objects[key]
	if !ok {
		return nil, errors.New("unknown object")
	}
	return testFile{bytes.NewReader(data)}, nil
}

func (s *testStorage) Put(_ context.Context, key string, r io.Reader, _ int64, mime string) error {
	s.key, s.mime = key, mime
	if s.failure != nil {
		return s.failure
	}
	var err error
	s.data, err = io.ReadAll(r)
	if s.objects == nil {
		s.objects = make(map[string][]byte)
	}
	s.objects[key] = s.data
	return err
}
func (s *testStorage) Remove(_ context.Context, key string) error {
	s.removed = key
	if s.failure != nil {
		return s.failure
	}
	delete(s.objects, key)
	return nil
}

func sendFile(t *testing.T, h http.Handler, token string, want int, files ...[]byte) []byte {
	t.Helper()
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	for _, data := range files {
		w, err := form.CreateFormFile("file", "misleading-name.jpg")
		if err != nil {
			t.Fatal(err)
		}
		if _, err = w.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := form.Close(); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequestWithContext(t.Context(), "POST", "/media/upload", &body)
	r.Header.Set("Authorization", "Bearer "+token)
	r.Header.Set("Content-Type", form.FormDataContentType())
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != want {
		t.Fatalf("upload: got %d, want %d: %s", w.Code, want, w.Body)
	}
	return w.Body.Bytes()
}

func TestUploadRoute(t *testing.T) {
	cfg := apitest.New(t, 1000)
	store := &testStorage{}
	cfg.Storage = store
	h := cfg.Router(t.Context())
	token := signup(t, h, "alice")
	var pngFile bytes.Buffer
	if err := png.Encode(&pngFile, image.NewRGBA(image.Rect(0, 0, 3, 3))); err != nil {
		t.Fatal(err)
	}
	data := pngFile.Bytes()
	request(t, h, "POST", "/media/upload", token, "{}", 400)
	sendFile(t, h, token, 400)
	sendFile(t, h, token, 400, data, data)
	sendFile(t, h, token, 415, []byte("not an image"))
	sendFile(t, h, token, 415, nil)
	if store.key != "" {
		t.Fatal("rejected file reached storage")
	}
	body := sendFile(t, h, token, 201, data)
	var out media.Upload
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatal(err)
	}
	if out.MediaID == 0 || out.Status != posts.MediaReady || out.MediaType != posts.MediaImage || out.SizeBytes != int64(len(data)) {
		t.Fatalf("bad response %s", body)
	}
	if store.mime != "image/png" || !bytes.Equal(store.data, data) || !strings.HasSuffix(store.key, ".png") || strings.Contains(store.key, "misleading") || bytes.Contains(body, []byte(store.key)) {
		t.Fatal("incorrect object, MIME or leaked key")
	}
	db := cfg.DB.WithContext(t.Context())
	var m posts.PostMedia
	if err := db.First(&m, out.MediaID).Error; err != nil {
		t.Fatal(err)
	}
	if m.UserID != 1 || m.PostID != nil || m.Status != posts.MediaReady || m.ObjectKey != store.key {
		t.Fatalf("unexpected record %+v", m)
	}
	// 上传者也不能通过公开地址读取草稿
	path := fmt.Sprintf("/media/%d", out.MediaID)
	request(t, h, "GET", path, "", "", 404)
	request(t, h, "GET", path, token, "", 404)
	request(t, h, "GET", "/media/99999", "", "", 404)
	input := fmt.Sprintf(`{"media_ids":[%d]}`, out.MediaID)
	bob := signup(t, h, "bob")
	request(t, h, "POST", "/posts", bob, input, 400)
	request(t, h, "GET", path, "", "", 404)
	created := request(t, h, "POST", "/posts", token, input, 201).Body.Bytes()
	var pub posts.Published
	if err := json.Unmarshal(created, &pub); err != nil {
		t.Fatal(err)
	}
	if pub.Body != "" || pub.UserID != 1 || len(pub.Attachments) != 1 || pub.Attachments[0].URL != path || bytes.Contains(created, []byte(store.key)) {
		t.Fatalf("bad publication %s", created)
	}
	request(t, h, "POST", "/posts", token, input, 400)
	request(t, h, "GET", path+"/cover", "", "", 404)
	request(t, h, "GET", path+"/playback", "", "", 404)
	var count int64
	if err := db.Table("jobs").Where("kind = ?", media.ProcessVideo).Count(&count).Error; err != nil || count != 0 {
		t.Fatalf("image created video jobs: %d (%v)", count, err)
	}
	content := request(t, h, "GET", path, "", "", 200)
	if !bytes.Equal(content.Body.Bytes(), data) || content.Header().Get("Content-Type") != "image/png" {
		t.Fatal("published media did not return the uploaded image")
	}
	head := request(t, h, "HEAD", path, "", "", 200)
	if head.Body.Len() != 0 || head.Header().Get("Content-Length") != fmt.Sprint(len(data)) {
		t.Fatal("unexpected HEAD response")
	}
	r := httptest.NewRequestWithContext(t.Context(), "GET", path, nil)
	r.Header.Set("Range", "bytes=2-7")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 206 || !bytes.Equal(w.Body.Bytes(), data[2:8]) {
		t.Fatalf("range status=%d, body=%x", w.Code, w.Body.Bytes())
	}
	store.failure = errors.New("test storage offline")
	sendFile(t, h, token, 503, data)
	if store.removed != store.key || store.key == m.ObjectKey {
		t.Fatal("wrong cleanup key")
	}
	var failed posts.PostMedia
	if err := db.Where("object_key = ?", store.key).First(&failed).Error; err != nil || failed.Status != posts.MediaFailed {
		t.Fatalf("failed row: %+v %v", failed, err)
	}
}

// 动态生成单帧视频，无需提交二进制样本
func TestVideoWorker(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("install FFmpeg to run video integration tests")
	}
	for _, fast := range []bool{false, true} {
		t.Run(fmt.Sprintf("faststart=%t", fast), func(t *testing.T) {
			ctx := t.Context()
			filename := filepath.Join(t.TempDir(), "clip.mp4")
			args := []string{"-nostdin", "-v", "error", "-f", "lavfi", "-i", "testsrc2=size=480x960:rate=1", "-frames:v", "1", "-threads", "1", "-c:v", "mpeg4"}
			if fast {
				args = append(args, "-movflags", "+faststart")
			}
			if out, err := exec.CommandContext(ctx, "ffmpeg", append(args, filename)...).CombinedOutput(); err != nil {
				t.Fatalf("%v: %s", err, out)
			}
			original, err := os.ReadFile(filename)
			if err != nil {
				t.Fatal(err)
			}
			cfg := apitest.New(t, 1000)
			store := &testStorage{}
			cfg.Storage = store
			cfg.EntityCache = posts.NewEntityCache(cfg.Redis)
			h := cfg.Router(ctx)
			token := signup(t, h, "alice")
			var upload media.Upload
			if err := json.Unmarshal(sendFile(t, h, token, 201, original), &upload); err != nil {
				t.Fatal(err)
			}
			if upload.MediaType != posts.MediaVideo || upload.Status != posts.MediaReady {
				t.Fatalf("upload: %+v", upload)
			}
			path := fmt.Sprintf("/media/%d", upload.MediaID)
			body := fmt.Sprintf(`{"media_ids":[%d]}`, upload.MediaID)
			run := media.VideoHandler(media.NewRepository(cfg.DB).WithInvalidator(cfg.EntityCache.InvalidatePost), store, time.Minute)
			w := jobs.NewWorker(cfg.DB)
			w.Handle(media.ProcessVideo, run)
			if !fast {
				// 先发布，再模拟解码器不可用
				post := request(t, h, "POST", "/posts", token, body, 201)
				if bytes.Contains(post.Body.Bytes(), []byte("cover_url")) {
					t.Fatal("premature cover")
				}
				request(t, h, "GET", "/posts/1", "", "", 200) // 预热原件详情
				t.Run("missing ffmpeg", func(t *testing.T) {
					t.Setenv("PATH", t.TempDir())
					if ok, err := w.RunOne(ctx); !ok || err == nil {
						t.Fatalf("expected retryable error: %t %v", ok, err)
					}
				})
				if !bytes.Equal(request(t, h, "GET", path, "", "", 200).Body.Bytes(), original) {
					t.Fatal("original lost on failure")
				}
				request(t, h, "GET", path+"/cover", "", "", 404)
				request(t, h, "GET", path+"/playback", "", "", 404)
				// 让视频重试排在分发任务之前
				if err := cfg.DB.Exec("update jobs set run_at=now()-interval '1 hour' where kind=? and status='waiting'", media.ProcessVideo).Error; err != nil {
					t.Fatal(err)
				}
			}
			if ok, err := w.RunOne(ctx); !ok || err != nil {
				t.Fatalf("video job: %t %v", ok, err)
			}
			if fast {
				request(t, h, "GET", path+"/cover", token, "", 404)
				request(t, h, "GET", path+"/playback", token, "", 404)
				post := request(t, h, "POST", "/posts", token, body, 201)
				if !bytes.Contains(post.Body.Bytes(), []byte(path+"/cover")) {
					t.Fatal("missing cover on publish")
				}
			}
			payload := fmt.Sprintf(`{"media_id":%d}`, upload.MediaID)
			if err := run(ctx, []byte(payload)); err != nil {
				t.Fatal(err)
			}
			cover := request(t, h, "GET", path+"/cover", "", "", 200)
			img, err := jpeg.Decode(cover.Body)
			if err != nil || img.Bounds().Dx() != 320 || img.Bounds().Dy() != 640 || cover.Header().Get("Content-Type") != "image/jpeg" {
				t.Fatalf("bad cover: %v", err)
			}
			target := path
			if !fast {
				target += "/playback"
			}
			actual := request(t, h, "GET", target, "", "", 200).Body.Bytes()
			moov, mdat := bytes.Index(actual, []byte("moov")), bytes.Index(actual, []byte("mdat"))
			if moov < 0 || moov >= mdat {
				t.Fatal("index not before data")
			}
			if fast && len(store.objects) != 2 || !fast && len(store.objects) != 3 {
				t.Fatalf("redundant outputs: %d", len(store.objects))
			}
			if !bytes.Equal(request(t, h, "GET", path, "", "", 200).Body.Bytes(), original) {
				t.Fatal("source changed")
			}
			detail := request(t, h, "GET", "/posts/1", "", "", 200).Body.String()
			if !strings.Contains(detail, path+"/cover") || !strings.Contains(detail, target) {
				t.Fatalf("stale cached media: %s", detail)
			}
			profile := request(t, h, "GET", "/users/alice/posts", "", "", 200).Body.String()
			for _, want := range []string{`"cover_url":"` + path + `/cover"`, `"url":"` + target + `"`, fmt.Sprintf(`"size_bytes":%d`, len(actual))} {
				if !strings.Contains(profile, want) || strings.Contains(profile, "derived/") {
					t.Fatalf("profile: %s", profile)
				}
			}
		})
	}
}

func TestDeletePostAndMedia(t *testing.T) {
	ctx := t.Context()
	cfg := apitest.New(t, 1000)
	db := cfg.DB.WithContext(ctx)
	store := &testStorage{objects: map[string][]byte{"source.mp4": {1}, "cover.jpg": {2}, "play.mp4": {3}}}
	cfg.Storage = store
	h := cfg.Router(ctx)
	alice, bob := signup(t, h, "alice"), signup(t, h, "bob")
	cover, play, size := "cover.jpg", "play.mp4", int64(1)
	m := posts.PostMedia{UserID: 1, MediaType: posts.MediaVideo, SizeBytes: 1, ObjectKey: "source.mp4", CoverKey: &cover, PlaybackKey: &play, PlaybackSizeBytes: &size, Status: posts.MediaReady}
	if err := db.Create(&m).Error; err != nil {
		t.Fatal(err)
	}
	request(t, h, "DELETE", "/media/1", bob, "", 404)
	request(t, h, "POST", "/posts", alice, `{"media_ids":[1]}`, 201)
	request(t, h, "DELETE", "/media/1", alice, "", 404)
	request(t, h, "DELETE", "/posts/1", bob, "", 404)
	request(t, h, "DELETE", "/posts/bad", alice, "", 404)
	request(t, h, "POST", "/posts/1/like", bob, "", 204)
	if err := db.Exec("insert into notifications(user_id,kind,actor_id,post_id) values(1,'like',2,1)").Error; err != nil {
		t.Fatal(err)
	}
	// 制造回收入队冲突，验证整个删帖事务回滚，文件仍可访问。
	if err := db.Exec("insert into jobs(id,kind,payload) overriding system value values(3,'reserved','{}')").Error; err != nil {
		t.Fatal(err)
	}
	request(t, h, "DELETE", "/posts/1", alice, "", 500)
	for _, ext := range []string{"", "/cover", "/playback"} {
		request(t, h, "GET", "/media/1"+ext, "", "", 200)
	}
	request(t, h, "DELETE", "/posts/1", alice, "", 204)
	request(t, h, "DELETE", "/posts/1", alice, "", 404)
	for _, ext := range []string{"", "/cover", "/playback"} {
		request(t, h, "GET", "/media/1"+ext, "", "", 404)
	}
	for _, table := range []string{"posts", "post_media", "likes", "notifications", "like_deltas"} {
		var n int64
		if err := db.Table(table).Count(&n).Error; err != nil || n != 0 {
			t.Fatalf("%s: %d %v", table, n, err)
		}
	}
	if len(store.objects) != 3 {
		t.Fatal("files removed inside transaction")
	}
	if err := db.Exec("delete from jobs where kind<>?", media.RemoveObjects).Error; err != nil {
		t.Fatal(err)
	}
	worker := jobs.NewWorker(db)
	worker.Handle(media.RemoveObjects, media.RemovalHandler(store, time.Minute))
	store.failure = errors.New("offline")
	if ok, err := worker.RunOne(ctx); !ok || err == nil {
		t.Fatalf("expected retry: %t %v", ok, err)
	}
	store.failure = nil
	if err := db.Exec("update jobs set run_at=now()-interval '1 minute'").Error; err != nil {
		t.Fatal(err)
	}
	if ok, err := worker.RunOne(ctx); !ok || err != nil || len(store.objects) != 0 {
		t.Fatalf("cleanup: %t %v %v", ok, err, store.objects)
	}
}

func TestDiscardUpload(t *testing.T) {
	cfg := apitest.New(t, 1000)
	h := cfg.Router(t.Context())
	token := signup(t, h, "alice")
	m := posts.PostMedia{UserID: 1, MediaType: posts.MediaImage, ObjectKey: "image.jpg", SizeBytes: 123, Status: posts.MediaReady}
	if err := cfg.DB.Create(&m).Error; err != nil {
		t.Fatal(err)
	}
	request(t, h, "DELETE", "/media/1", token, "", 204)
	request(t, h, "DELETE", "/media/1", token, "", 404)
	request(t, h, "POST", "/posts", token, `{"media_ids":[1]}`, 400)
	var n int64
	if err := cfg.DB.Table("jobs").Where("kind=?", media.RemoveObjects).Count(&n).Error; err != nil || n != 1 {
		t.Fatalf("removals: %d %v", n, err)
	}
}
