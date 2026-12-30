package benchdb

import (
	"strings"
	"testing"

	"github.com/fwy-dev/WispFeed/internal/platform/testdb"
)

func TestValidate(t *testing.T) {
	marker := strings.Repeat("a", 64)
	dsn := "postgres://bench_owner:" + strings.Repeat("b", 64) + "@bench-postgres:5432/feed_bench?sslmode=disable&connect_timeout=5"
	if err := Validate(dsn, marker); err != nil {
		t.Fatal(err)
	}
	for _, invalid := range []string{"", dsn + "&host=localhost", dsn + "&dbname=feed",
		strings.Replace(dsn, "bench-postgres", "postgres", 1),
		strings.Replace(dsn, "bench_owner", "feed", 1),
		strings.Replace(dsn, "feed_bench", "feed", 1),
		strings.Replace(dsn, "5432", "15432", 1)} {
		if Validate(invalid, marker) == nil {
			t.Error("错误的连接通过了校验")
		}
	}
	for _, invalid := range []string{"", "feed_bench", strings.Repeat("x", 64)} {
		if Validate(dsn, invalid) == nil {
			t.Error("错误的环境标记通过了校验")
		}
	}
}

func TestValidateRedisAndMinIO(t *testing.T) {
	if err := ValidateRedis(""); err != nil {
		t.Fatal(err)
	}
	if err := ValidateRedis("redis://redis:6379/0"); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"redis://localhost:6379/0", "redis://127.0.0.1:6379/0", "redis://redis:6379/1"} {
		if ValidateRedis(bad) == nil {
			t.Errorf("非隔离 Redis %q 通过了校验", bad)
		}
	}

	if err := ValidateMinIO("", ""); err != nil {
		t.Fatal(err)
	}
	if err := ValidateMinIO("http://minio:9000", "feed-bench-media"); err != nil {
		t.Fatal(err)
	}
	for _, bad := range [][2]string{
		{"http://127.0.0.1:9000", "feed-bench-media"},
		{"http://localhost:9000", "feed-bench-media"},
		{"http://minio:9000", "feed-media"},
		{"http://minio:9000", ""},
	} {
		if ValidateMinIO(bad[0], bad[1]) == nil {
			t.Errorf("非隔离 MinIO (%q, %q) 通过了校验", bad[0], bad[1])
		}
	}
}

func TestUsersFileChangesOnReset(t *testing.T) {
	db := testdb.New(t)
	before, err := UsersFile(db)
	if err != nil {
		t.Fatal(err)
	}
	tx := db.Begin()
	defer tx.Rollback()
	if err := tx.Exec("truncate users cascade").Error; err != nil {
		t.Fatal(err)
	}
	after, err := UsersFile(tx)
	if err != nil || after == before {
		t.Fatalf("重置前后编号 %d %d: %v", before, after, err)
	}
}
