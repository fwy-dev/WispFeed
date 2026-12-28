package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"strings"
	"time"
)

const RefreshTTL = 7 * 24 * time.Hour

// Session 对应一次登录。服务端保留令牌摘要，原始刷新令牌只交给客户端。
type Session struct {
	ID               string `gorm:"type:uuid;default:gen_random_uuid()"`
	UserID           int64
	RefreshTokenHash []byte    `json:"-"`
	CreatedAt        time.Time `gorm:"default:now();autoCreateTime:false"`
	ExpiresAt        time.Time
	RevokedAt        *time.Time
}

func (Session) TableName() string { return "user_sessions" }

// ActiveAt 只检查会话本身。刷新时还要校验令牌摘要和用户状态。
func (s Session) ActiveAt(now time.Time) bool {
	return s.RevokedAt == nil && !now.Before(s.CreatedAt) && now.Before(s.ExpiresAt)
}

// NewRefreshToken 生成 32 字节随机刷新令牌及其 SHA-256 摘要。
func NewRefreshToken() (string, [32]byte, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", [32]byte{}, err
	}
	raw := base64.RawURLEncoding.EncodeToString(b)
	return raw, sha256.Sum256([]byte(raw)), nil
}

// HashRefreshToken 计算客户端提交刷新令牌的 SHA-256 摘要，拒绝空值和含首尾空白的输入。
func HashRefreshToken(raw string) ([32]byte, bool) {
	if raw == "" || strings.TrimSpace(raw) != raw {
		return [32]byte{}, false
	}
	return sha256.Sum256([]byte(raw)), true
}
