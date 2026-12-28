package auth_test

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/fwy-dev/WispFeed/internal/auth"
	"github.com/fwy-dev/WispFeed/internal/platform/testdb"
	"github.com/fwy-dev/WispFeed/internal/users"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
)

func TestPasswordAccounts(t *testing.T) {
	db := testdb.New(t)
	raw, err := bcrypt.GenerateFromPassword([]byte("password"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	hash := string(raw)
	for _, handle := range []string{"alice", "bob"} {
		user := users.User{Handle: handle, PasswordHash: hash}
		if err := db.Create(&user).Error; err != nil {
			t.Fatal(err)
		}
		var got users.User
		if err := db.First(&got, user.ID).Error; err != nil {
			t.Fatal(err)
		}
		if got.Status != users.Active || !auth.CheckPassword(got.PasswordHash, "password") {
			t.Fatal("纯密码账号读取失败")
		}
	}
	plain := "plaintext"
	for _, invalid := range []users.User{
		{Handle: "missing"},
		{Handle: "plain", PasswordHash: plain},
		{Handle: "unknown", PasswordHash: hash, Status: "unknown"},
	} {
		if err := db.Create(&invalid).Error; !errors.Is(err, gorm.ErrCheckConstraintViolated) {
			t.Errorf("%s 预期违反账号约束，得到 %v", invalid.Handle, err)
		}
	}
}

func TestSession(t *testing.T) {
	db := testdb.New(t)
	user := users.User{Handle: "alice", PasswordHash: "!"}
	if err := db.Create(&user).Error; err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256([]byte("refresh"))
	s := auth.Session{UserID: user.ID, RefreshTokenHash: digest[:], ExpiresAt: time.Now().Add(7 * 24 * time.Hour)}
	if err := db.Create(&s).Error; err != nil {
		t.Fatal(err)
	}
	if s.ID == "" || s.CreatedAt.IsZero() {
		t.Fatal("数据库未生成会话 ID 或创建时间")
	}
	var got auth.Session
	if err := db.Where("id = ?", s.ID).Take(&got).Error; err != nil {
		t.Fatal(err)
	}
	if got.ActiveAt(got.CreatedAt.Add(-time.Second)) || !got.ActiveAt(got.CreatedAt) || got.ActiveAt(got.ExpiresAt) {
		t.Fatal("会话有效期应包含创建时刻，在到期时刻失效")
	}

	other := sha256.Sum256([]byte("other"))
	before := got.CreatedAt.Add(-time.Second)
	for _, tc := range []struct {
		name   string
		change func(*auth.Session)
		want   error
	}{
		{"重复摘要", func(s *auth.Session) { s.RefreshTokenHash = digest[:] }, gorm.ErrDuplicatedKey},
		{"未知用户", func(s *auth.Session) { s.UserID = -1 }, gorm.ErrForeignKeyViolated},
		{"错误摘要长度", func(s *auth.Session) { s.RefreshTokenHash = other[:31] }, gorm.ErrCheckConstraintViolated},
		{"无有效期", func(s *auth.Session) { s.ExpiresAt = s.CreatedAt }, gorm.ErrCheckConstraintViolated},
		{"提前撤销", func(s *auth.Session) { s.RevokedAt = &before }, gorm.ErrCheckConstraintViolated},
	} {
		invalid := auth.Session{UserID: user.ID, RefreshTokenHash: other[:], CreatedAt: got.CreatedAt, ExpiresAt: got.ExpiresAt}
		tc.change(&invalid)
		if err := db.Create(&invalid).Error; !errors.Is(err, tc.want) {
			t.Errorf("%s 预期 %v，得到 %v", tc.name, tc.want, err)
		}
	}
	now := got.CreatedAt.Add(time.Minute)
	if err := db.Model(&s).Update("revoked_at", now).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Where("id = ?", s.ID).Take(&got).Error; err != nil {
		t.Fatal(err)
	}
	if got.ActiveAt(now) {
		t.Fatal("已撤销的会话仍然有效")
	}
	if err := db.Delete(&user).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Where("id = ?", s.ID).Take(&auth.Session{}).Error; !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("删除用户后仍可查询会话: %v", err)
	}
}

func TestJSONHidesCredentials(t *testing.T) {
	hash := "secret"
	data, err := json.Marshal([]any{
		users.User{PasswordHash: hash},
		auth.Session{RefreshTokenHash: []byte(hash)},
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.ToLower(string(data)), "hash") || strings.Contains(string(data), hash) {
		t.Fatal("JSON 包含认证摘要")
	}
}

func TestRefreshTokenGeneration(t *testing.T) {
	raw1, hash1, err := auth.NewRefreshToken()
	if err != nil {
		t.Fatal(err)
	}
	raw2, hash2, err := auth.NewRefreshToken()
	if err != nil {
		t.Fatal(err)
	}
	if raw1 == "" || raw1 == raw2 || hash1 == hash2 {
		t.Fatal("刷新令牌未生成唯一随机值")
	}
	got, ok := auth.HashRefreshToken(raw1)
	if !ok || got != hash1 {
		t.Fatal("刷新令牌摘要校验失败")
	}
	for _, bad := range []string{"", " ", " " + raw1, raw1 + "\n"} {
		if _, ok := auth.HashRefreshToken(bad); ok {
			t.Errorf("非法刷新令牌 %q 不应通过摘要计算", bad)
		}
	}
}
