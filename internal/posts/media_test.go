package posts

import (
	"errors"
	"strings"
	"testing"

	"github.com/fwy-dev/WispFeed/internal/platform/testdb"
	"gorm.io/gorm"
)

func mediaDB(t *testing.T) *gorm.DB {
	t.Helper()
	db := testdb.New(t).WithContext(t.Context())
	if err := db.Exec("insert into users(handle, password_hash) values ('alice','!'), ('bob','!')").Error; err != nil {
		t.Fatal(err)
	}
	return db
}

func upload(t *testing.T, db *gorm.DB, key string, kind MediaType, status MediaStatus) PostMedia {
	t.Helper()
	m := PostMedia{UserID: 1, MediaType: kind, ObjectKey: key, SizeBytes: 256, Status: status}
	if err := db.Create(&m).Error; err != nil {
		t.Fatal(err)
	}
	if m.ID == 0 || m.PostID != nil || m.CreatedAt.IsZero() {
		t.Fatalf("bad upload: %+v", m)
	}
	return m
}

func TestMediaOnlyAndMixedPosts(t *testing.T) {
	db := mediaDB(t)
	svc := NewService(NewRepository(db, nil))
	for _, tc := range []struct {
		name, body string
		kinds      []MediaType
	}{
		{"image only", "", []MediaType{MediaImage}},
		{"video only", "", []MediaType{MediaVideo}},
		{"mixed", "", []MediaType{MediaImage, MediaVideo}},
		{"caption", "配图", []MediaType{MediaImage, MediaImage}},
		{"text", "旧文字帖", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var ids []int64
			for i, kind := range tc.kinds {
				m := upload(t, db, tc.name+string(rune('a'+i)), kind, MediaReady)
				ids = append([]int64{m.ID}, ids...) // 反转上传顺序
			}
			p, err := svc.Create(t.Context(), 1, tc.body, ids...)
			if err != nil {
				t.Fatal(err)
			}
			var saved Post
			if err := db.Preload("Media", func(tx *gorm.DB) *gorm.DB { return tx.Order("position") }).First(&saved, p.ID).Error; err != nil {
				t.Fatal(err)
			}
			if saved.Body != tc.body || len(saved.Media) != len(ids) || len(p.Media) != len(ids) {
				t.Fatalf("unexpected post: %+v", saved)
			}
			for i, m := range saved.Media {
				if m.ID != ids[i] || p.Media[i].ID != m.ID || m.Position != i || m.PostID == nil || *m.PostID != saved.ID || m.MediaType != tc.kinds[len(ids)-1-i] {
					t.Fatalf("attachment %d: %+v", i, m)
				}
			}
		})
	}
}

func TestMediaBindingRollsBack(t *testing.T) {
	db := mediaDB(t)
	svc := NewService(NewRepository(db, nil))
	ready := upload(t, db, "photo", MediaImage, MediaReady)
	pending := upload(t, db, "video", MediaVideo, "")
	if pending.Status != MediaPending {
		t.Fatalf("default status %q", pending.Status)
	}
	for _, tc := range []struct {
		author int64
		ids    []int64
	}{
		{2, []int64{ready.ID}},
		{1, []int64{ready.ID, pending.ID}},
		{1, []int64{ready.ID, 999}},
		{1, []int64{ready.ID, ready.ID}},
	} {
		if _, err := svc.Create(t.Context(), tc.author, "", tc.ids...); !errors.Is(err, ErrInvalidMedia) {
			t.Fatalf("accepted invalid attachments %+v: %v", tc, err)
		}
	}
	if _, err := svc.Create(t.Context(), 1, strings.Repeat("字", 281), ready.ID); !errors.Is(err, ErrInvalidBody) {
		t.Fatalf("long caption: %v", err)
	}
	for _, table := range []string{"posts", "jobs"} {
		var n int64
		if err := db.Table(table).Count(&n).Error; err != nil || n != 0 {
			t.Fatalf("%s: count=%d err=%v", table, n, err)
		}
	}
	if _, err := svc.Create(t.Context(), 1, "", ready.ID); err != nil {
		t.Fatalf("upload lost on rollback: %v", err)
	}
}

func TestConcurrentMediaClaim(t *testing.T) {
	db := mediaDB(t)
	svc := NewService(NewRepository(db, nil))
	m := upload(t, db, "video", MediaVideo, MediaReady)
	start := make(chan struct{})
	results := make(chan error, 2)
	for range 2 {
		go func() {
			<-start
			_, err := svc.Create(t.Context(), 1, "", m.ID)
			results <- err
		}()
	}
	close(start)
	a, b := <-results, <-results
	if a != nil {
		a, b = b, a
	}
	if a != nil || !errors.Is(b, ErrInvalidMedia) {
		t.Fatalf("concurrent claims: %v, %v", a, b)
	}
	for _, table := range []string{"posts", "jobs"} {
		var n int64
		if err := db.Table(table).Count(&n).Error; err != nil || n != 1 {
			t.Fatalf("%s: count=%d err=%v", table, n, err)
		}
	}
}

// 绕过业务层验证数据库约束
func TestMediaDatabaseConstraints(t *testing.T) {
	db := mediaDB(t)
	for _, body := range []string{"", " \t\n", strings.Repeat("字", 281)} {
		if err := db.Create(&Post{UserID: 1, Body: body}).Error; !errors.Is(err, gorm.ErrCheckConstraintViolated) {
			t.Fatalf("body of length %d: expected a check violation, got %v", len(body), err)
		}
	}
	cover := "covers/clip.jpg"
	post := Post{UserID: 1, Media: []PostMedia{
		{UserID: 1, MediaType: MediaVideo, Status: MediaReady, ObjectKey: "clip", CoverKey: &cover, SizeBytes: 200},
	}}
	// 同一事务中先写帖子，再写附件
	if err := db.Create(&post).Error; err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, sql string
		want      error
	}{
		{"change owner", "update post_media set user_id=2 where post_id=?", gorm.ErrForeignKeyViolated},
		{"pending attachment", "update post_media set status='pending' where post_id=?", gorm.ErrCheckConstraintViolated},
		{"unsupported type", "update post_media set media_type='audio' where post_id=?", gorm.ErrCheckConstraintViolated},
		{"missing playback size", "update post_media set playback_key='out.mp4' where post_id=?", gorm.ErrCheckConstraintViolated},
		{"missing playback key", "update post_media set playback_size_bytes=50 where post_id=?", gorm.ErrCheckConstraintViolated},
		{"overwrite source", "update post_media set playback_key=object_key,playback_size_bytes=50 where post_id=?", gorm.ErrCheckConstraintViolated},
		{"negative position", "update post_media set position=-1 where post_id=?", gorm.ErrCheckConstraintViolated},
		{"detach last", "update post_media set post_id=null where post_id=?", gorm.ErrCheckConstraintViolated},
		{"delete last", "delete from post_media where post_id=?", gorm.ErrCheckConstraintViolated},
		{"position conflict", `insert into post_media (user_id,post_id,media_type,object_key,status,size_bytes)
       values (1,?,'image','photo','ready',15)`, gorm.ErrDuplicatedKey},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := db.Exec(tc.sql, post.ID).Error; !errors.Is(err, tc.want) {
				t.Errorf("got %v, want %v", err, tc.want)
			}
		})
	}
	if err := db.Delete(&post).Error; err != nil {
		t.Fatal(err)
	}
	var n int64
	if err := db.Model(&PostMedia{}).Count(&n).Error; err != nil || n != 0 {
		t.Fatalf("cascade: %d attachments, %v", n, err)
	}
}

func TestMediaJobFailureReleasesUpload(t *testing.T) {
	db := mediaDB(t)
	svc := NewService(NewRepository(db, nil))
	m := upload(t, db, "photo", MediaImage, MediaReady)
	if err := db.Exec(`insert into jobs(id,kind,payload) overriding system value values(1,'reserved','{}')`).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Create(t.Context(), 1, "", m.ID); !errors.Is(err, gorm.ErrDuplicatedKey) {
		t.Fatalf("expected job conflict: %v", err)
	}
	if _, err := svc.Create(t.Context(), 1, "", m.ID); err != nil {
		t.Fatalf("retry: %v", err)
	}
}
