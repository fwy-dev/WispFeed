package auth

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

func TestAccessToken(t *testing.T) {
	if _, err := NewTokens("short"); err == nil {
		t.Fatal("接受了过短密钥")
	}
	secret := strings.Repeat("a", 32)
	first, _ := NewTokens(secret)
	second, _ := NewTokens(secret)
	other, _ := NewTokens(strings.Repeat("b", 32))
	now := time.Now().UTC().Truncate(time.Second)
	first.now = func() time.Time { return now }
	second.now = first.now
	if _, err := first.Issue(0); err == nil {
		t.Fatal("为游客签发了令牌")
	}
	signed, err := first.Issue(42)
	if err != nil {
		t.Fatal(err)
	}
	if !signed.ExpiresAt.Equal(now.Add(15 * time.Minute)) {
		t.Fatal("有效期错误")
	}
	if _, _, err := other.Verify(signed.Token); !errors.Is(err, ErrInvalidToken) {
		t.Fatal("错误密钥通过验签")
	}
	now = signed.ExpiresAt.Add(-time.Second)
	id, expires, err := second.Verify(signed.Token)
	if err != nil || id != 42 || !expires.Equal(signed.ExpiresAt) {
		t.Fatalf("跨实例验签失败: %v", err)
	}
	now = signed.ExpiresAt
	if _, _, err := second.Verify(signed.Token); !errors.Is(err, ErrInvalidToken) {
		t.Fatal("到期时仍可使用")
	}
}

func TestInvalidClaims(t *testing.T) {
	tokens, _ := NewTokens(strings.Repeat("k", 32))
	now := time.Now().UTC().Truncate(time.Second)
	tokens.now = func() time.Time { return now }
	for _, tc := range []struct {
		name   string
		change func(*jwt.Token, *jwt.RegisteredClaims)
	}{
		{"错误算法", func(tok *jwt.Token, c *jwt.RegisteredClaims) {
			tok.Method = jwt.SigningMethodHS512
			tok.Header["alg"] = "HS512"
		}},
		{"签发方错误", func(_ *jwt.Token, c *jwt.RegisteredClaims) { c.Issuer = "other" }},
		{"接收方错误", func(_ *jwt.Token, c *jwt.RegisteredClaims) { c.Audience = nil }},
		{"缺少到期时间", func(_ *jwt.Token, c *jwt.RegisteredClaims) { c.ExpiresAt = nil }},
		{"缺少签发时间", func(_ *jwt.Token, c *jwt.RegisteredClaims) { c.IssuedAt = nil }},
		{"未来令牌", func(_ *jwt.Token, c *jwt.RegisteredClaims) {
			c.IssuedAt = jwt.NewNumericDate(now.Add(time.Hour))
			c.ExpiresAt = jwt.NewNumericDate(now.Add(time.Hour + accessTTL))
		}},
		{"尚未生效", func(_ *jwt.Token, c *jwt.RegisteredClaims) { c.NotBefore = jwt.NewNumericDate(now.Add(time.Second)) }},
		{"有效期过长", func(_ *jwt.Token, c *jwt.RegisteredClaims) {
			c.ExpiresAt = jwt.NewNumericDate(now.Add(accessTTL + time.Second))
		}},
		{"零有效期", func(_ *jwt.Token, c *jwt.RegisteredClaims) {
			c.IssuedAt = jwt.NewNumericDate(now.Add(time.Second))
			c.ExpiresAt = c.IssuedAt
		}},
		{"错误用户", func(_ *jwt.Token, c *jwt.RegisteredClaims) { c.Subject = "0" }},
	} {
		c := jwt.RegisteredClaims{Issuer: issuer, Audience: jwt.ClaimStrings{audience}, Subject: "42", IssuedAt: jwt.NewNumericDate(now), ExpiresAt: jwt.NewNumericDate(now.Add(accessTTL))}
		tok := jwt.NewWithClaims(jwt.SigningMethodHS256, &c)
		tc.change(tok, &c)
		raw, err := tok.SignedString(tokens.key)
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := tokens.Verify(raw); !errors.Is(err, ErrInvalidToken) {
			t.Errorf("%s 仍通过验证", tc.name)
		}
	}
}

func TestIssuedAtSkew(t *testing.T) {
	tokens, _ := NewTokens(strings.Repeat("k", 32))
	issued := time.Unix(1750000000, 0)
	now := issued
	tokens.now = func() time.Time { return now }
	signed, err := tokens.Issue(42)
	if err != nil {
		t.Fatal(err)
	}
	now = issued.Add(-2 * time.Second)
	if id, _, err := tokens.Verify(signed.Token); err != nil || id != 42 {
		t.Fatalf("签发端快两秒时验签失败: id=%d err=%v", id, err)
	}
	now = now.Add(-time.Nanosecond)
	if _, _, err := tokens.Verify(signed.Token); !errors.Is(err, ErrInvalidToken) {
		t.Fatal("超出签发时钟容差仍通过验证")
	}
}
