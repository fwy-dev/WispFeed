package media

import (
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/fwy-dev/WispFeed/internal/platform/objectstore"
	"github.com/fwy-dev/WispFeed/internal/platform/testdb"
	"github.com/fwy-dev/WispFeed/internal/posts"
	"gorm.io/gorm"
)

func TestVideoJobTransaction(t *testing.T) {
	ctx := t.Context()
	db := testdb.New(t).WithContext(ctx)
	if err := db.Exec("insert into users(handle,password_hash) values ('alice','!')").Error; err != nil {
		t.Fatal(err)
	}
	repo := NewRepository(db)
	m := posts.PostMedia{UserID: 1, MediaType: posts.MediaVideo, ObjectKey: "source.mp4", SizeBytes: 100}
	if err := repo.Reserve(ctx, &m); err != nil {
		t.Fatal(err)
	}
	// 预占任务 ID 制造首次入队冲突，保留序列位置
	if err := db.Exec("insert into jobs(id,kind,payload) overriding system value values(1,'reserved','{}')").Error; err != nil {
		t.Fatal(err)
	}
	if err := repo.Finish(ctx, m.ID, posts.MediaReady); !errors.Is(err, gorm.ErrDuplicatedKey) {
		t.Fatalf("expected job conflict: %v", err)
	}
	if err := repo.Finish(ctx, m.ID, posts.MediaReady); err != nil {
		t.Fatalf("pending upload could not retry: %v", err)
	}
	for i, key := range []string{"first.mp4", "second.mp4"} {
		if err := repo.Stage(ctx, key); err != nil {
			t.Fatal(err)
		}
		saved, err := repo.SaveVariant(ctx, &m, Playback, key, 87)
		if err != nil || saved != (i == 0) {
			t.Fatalf("save %s: %t %v", key, saved, err)
		}
	}
	if _, err := repo.PublishedKey(ctx, m.ID, Playback); !errors.Is(err, ErrNotFound) {
		t.Fatalf("draft playback: %v", err)
	}
	row, err := repo.Video(ctx, m.ID)
	if err != nil || row == nil || row.PlaybackKey == nil || *row.PlaybackKey != "first.mp4" || row.ObjectKey != m.ObjectKey {
		t.Fatalf("unexpected video: %+v %v", row, err)
	}
}

func TestExpireDrafts(t *testing.T) {
	ctx := t.Context()
	db := testdb.New(t).WithContext(ctx)
	repo := NewRepository(db)
	for _, q := range []string{
		"insert into users(handle,password_hash) values ('alice','!')",
		"insert into posts(user_id,body) values(1,'keep')",
		`insert into post_media(user_id,media_type,object_key,status,size_bytes,created_at,post_id) values
 (1,'image','attached','ready',1,now()-interval '48 hours',1),
 (1,'image','fresh','ready',1,now(),null),
 (1,'video','orphan','pending',1,now()-interval '48 hours',null),
 (1,'image','failed','failed',1,now()-interval '48 hours',null),
 (1,'image','draft','ready',1,now()-interval '48 hours',null)`,
		"insert into media_staging(object_key,created_at) values ('leftover.jpg',now()-interval '2 days')",
	} {
		if err := db.Exec(q).Error; err != nil {
			t.Fatal(err)
		}
	}
	// 另一个事务正在使用草稿，清理器只能处理未锁定的记录。
	tx := db.Begin()
	defer tx.Rollback()
	if err := tx.Exec("select id from post_media where object_key='draft' for update").Error; err != nil {
		t.Fatal(err)
	}
	sweep := func(want int64) {
		t.Helper()
		if err := repo.Expire(ctx, time.Now().Add(-24*time.Hour)); err != nil {
			t.Fatal(err)
		}
		var n int64
		if err := db.Table("jobs").Where("kind=?", RemoveObjects).Count(&n).Error; err != nil || n != want {
			t.Fatalf("cleanup jobs: %d %v", n, err)
		}
	}
	sweep(3)
	tx.Rollback()
	sweep(4)
	sweep(4)
	var keys []string
	if err := db.Model(&posts.PostMedia{}).Order("id").Pluck("object_key", &keys).Error; err != nil || !slices.Equal(keys, []string{"attached", "fresh"}) {
		t.Fatalf("kept: %v %v", keys, err)
	}
}

type abortSpyStorage struct {
	aborted []string
}

func (s *abortSpyStorage) Open(context.Context, string) (io.ReadSeekCloser, error) {
	return nil, errors.New("unused")
}
func (s *abortSpyStorage) Put(context.Context, string, io.Reader, int64, string) error { return nil }
func (s *abortSpyStorage) Remove(context.Context, string) error                        { return nil }
func (s *abortSpyStorage) NewMultipart(context.Context, string, string) (string, error) {
	return "", nil
}
func (s *abortSpyStorage) PutPart(context.Context, string, string, int, io.Reader, int64) (string, error) {
	return "", nil
}
func (s *abortSpyStorage) CompleteMultipart(context.Context, string, string, []objectstore.CompletedPart) error {
	return nil
}
func (s *abortSpyStorage) AbortMultipart(_ context.Context, _ string, uploadID string) error {
	s.aborted = append(s.aborted, uploadID)
	return nil
}

func TestExpireChunkUploads(t *testing.T) {
	ctx := t.Context()
	db := testdb.New(t).WithContext(ctx)
	repo := NewRepository(db)
	if err := db.Exec("insert into users(handle,password_hash) values ('alice','!')").Error; err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	expired := UploadSession{
		UserID: 1, ObjectKey: "videos/1/old.mp4", S3UploadID: "mp-old",
		Filename: "old.mp4", ContentType: "video/mp4", FileSize: 100, ChunkSize: 100, TotalChunks: 1,
		FileSHA256: strings.Repeat("a", 64), Status: "uploading", ExpiresAt: now.Add(-time.Minute),
	}
	active := UploadSession{
		UserID: 1, ObjectKey: "videos/1/live.mp4", S3UploadID: "mp-live",
		Filename: "live.mp4", ContentType: "video/mp4", FileSize: 100, ChunkSize: 100, TotalChunks: 1,
		FileSHA256: strings.Repeat("b", 64), Status: "uploading", ExpiresAt: now.Add(time.Hour),
	}
	if err := repo.CreateUploadSession(ctx, &expired); err != nil {
		t.Fatal(err)
	}
	if err := repo.CreateUploadSession(ctx, &active); err != nil {
		t.Fatal(err)
	}

	spy := &abortSpyStorage{}
	if err := repo.ExpireUploads(ctx, spy, now); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(spy.aborted, []string{"mp-old"}) {
		t.Fatalf("aborted=%v, want [mp-old]", spy.aborted)
	}
	var statusOld, statusLive string
	db.Table("media_uploads").Select("status").Where("id = ?", expired.ID).Row().Scan(&statusOld)
	db.Table("media_uploads").Select("status").Where("id = ?", active.ID).Row().Scan(&statusLive)
	if statusOld != "aborted" || statusLive != "uploading" {
		t.Fatalf("statuses: old=%q live=%q", statusOld, statusLive)
	}
}
