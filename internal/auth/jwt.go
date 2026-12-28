package auth

import (
	"errors"
	"strconv"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

const (
	accessTTL    = 15 * time.Minute
	issuedAtSkew = 2 * time.Second
	issuer       = "feed"
	audience     = "feed-api"
)

var ErrInvalidToken = errors.New("invalid token")

// Tokens 只依赖签名密钥和本机时钟，多个 API 实例共享同一密钥。
type Tokens struct {
	key []byte
	now func() time.Time
}

func NewTokens(secret string) (*Tokens, error) {
	if len(secret) < 32 {
		return nil, errors.New("JWT_SECRET must contain at least 32 bytes")
	}
	return &Tokens{key: []byte(secret), now: time.Now}, nil
}

type AccessToken struct {
	Token     string    `json:"token"`
	ExpiresAt time.Time `json:"expires_at"`
}

func (t *Tokens) Issue(userID int64) (AccessToken, error) {
	if userID <= 0 {
		return AccessToken{}, ErrInvalidToken
	}
	now := t.now().UTC().Truncate(time.Second)
	claims := jwt.RegisteredClaims{
		Issuer:    issuer,
		Audience:  jwt.ClaimStrings{audience},
		Subject:   strconv.FormatInt(userID, 10),
		IssuedAt:  jwt.NewNumericDate(now),
		ExpiresAt: jwt.NewNumericDate(now.Add(accessTTL)),
	}
	raw, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString(t.key)
	if err != nil {
		return AccessToken{}, err
	}
	return AccessToken{Token: raw, ExpiresAt: claims.ExpiresAt.Time}, nil
}

// Verify 固定签名算法和签发方，只有通过验签及时间校验后才读取用户 ID。
func (t *Tokens) Verify(raw string) (int64, time.Time, error) {
	now := t.now()
	var claims jwt.RegisteredClaims
	token, err := jwt.ParseWithClaims(raw, &claims, func(*jwt.Token) (any, error) { return t.key, nil },
		jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}),
		jwt.WithIssuer(issuer), jwt.WithAudience(audience), jwt.WithExpirationRequired(),
		jwt.WithTimeFunc(func() time.Time { return now }), jwt.WithStrictDecoding())
	if err != nil || !token.Valid || claims.IssuedAt == nil || claims.ExpiresAt == nil {
		return 0, time.Time{}, ErrInvalidToken
	}
	// 只允许签发时钟略快。exp 和 nbf 仍按库的严格边界校验。
	ttl := claims.ExpiresAt.Sub(claims.IssuedAt.Time)
	if claims.IssuedAt.After(now.Add(issuedAtSkew)) || ttl <= 0 || ttl > accessTTL {
		return 0, time.Time{}, ErrInvalidToken
	}
	id, err := strconv.ParseInt(claims.Subject, 10, 64)
	if err != nil || id <= 0 {
		return 0, time.Time{}, ErrInvalidToken
	}
	return id, claims.ExpiresAt.Time, nil
}
