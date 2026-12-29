package users

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/fwy-dev/WispFeed/internal/auth"
	"github.com/fwy-dev/WispFeed/internal/platform/replica"
	"github.com/fwy-dev/WispFeed/internal/platform/testdb"
	"github.com/gin-gonic/gin"
)

// 故意不传仓库和缓存，确保中间件只依赖 JWT 和时钟。
func TestLocalAuth(t *testing.T) {
	tokens, err := auth.NewTokens("only-for-testing-the-local-jwt-verifier")
	if err != nil {
		t.Fatal(err)
	}
	signed, err := tokens.Issue(42)
	if err != nil {
		t.Fatal(err)
	}
	h := NewHandler(NewService(nil, nil, tokens))
	r := gin.New()
	r.GET("/protected", h.Auth, func(c *gin.Context) {
		ctx := c.Request.Context()
		if deadline, ok := ctx.Deadline(); !ok || !deadline.Equal(signed.ExpiresAt) || ID(ctx) != 42 {
			t.Fatal("请求身份或截止时间错误")
		}
		c.Status(http.StatusOK)
	})
	for token, want := range map[string]int{signed.Token: 200, "invalid": 401, "": 401} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("GET", "/protected", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		r.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Fatalf("got %d, want %d", rec.Code, want)
		}
	}
}

func TestSoftJWTAuth(t *testing.T) {
	tokens, err := auth.NewTokens("only-for-testing-the-soft-jwt-verifier")
	if err != nil {
		t.Fatal(err)
	}
	signed, err := tokens.Issue(42)
	if err != nil {
		t.Fatal(err)
	}
	h := NewHandler(NewService(nil, nil, tokens))
	r := gin.New()
	var gotID int64
	var gotDeadline bool
	r.GET("/public", h.SoftJWTAuth, func(c *gin.Context) {
		ctx := c.Request.Context()
		gotID = ID(ctx)
		_, gotDeadline = ctx.Deadline()
		c.Status(http.StatusOK)
	})

	// 游客访问：不带 Authorization 时放行且用户 ID 为 0
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest("GET", "/public", nil))
	if rec.Code != 200 || gotID != 0 || gotDeadline || rec.Header().Get("Vary") != "Authorization" {
		t.Fatalf("guest: code=%d id=%d deadline=%v vary=%q", rec.Code, gotID, gotDeadline, rec.Header().Get("Vary"))
	}

	// 已登录访问：携带有效 JWT 时写入身份和截止时间
	rec = httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/public", nil)
	req.Header.Set("Authorization", "Bearer "+signed.Token)
	r.ServeHTTP(rec, req)
	if rec.Code != 200 || gotID != 42 || !gotDeadline || rec.Header().Get("Vary") != "Authorization" {
		t.Fatalf("signed: code=%d id=%d deadline=%v vary=%q", rec.Code, gotID, gotDeadline, rec.Header().Get("Vary"))
	}

	// 携带非法或格式错误的令牌时必须返回 401，不可静默降级为游客
	for _, header := range []string{"Bearer invalid", "Bearer ", "Basic abc"} {
		rec = httptest.NewRecorder()
		req = httptest.NewRequest("GET", "/public", nil)
		req.Header.Set("Authorization", header)
		r.ServeHTTP(rec, req)
		if rec.Code != 401 {
			t.Fatalf("header %q: got %d, want 401", header, rec.Code)
		}
	}
}

func TestRefreshRenewalLogoutAndBan(t *testing.T) {
	db, rdb := testdb.New(t), testdb.Redis(t)
	tokens, err := auth.NewTokens("only-for-testing-session-rotation-key")
	if err != nil {
		t.Fatal(err)
	}
	svc := NewService(NewRepository(db, replica.New(db, nil, rdb)), nil, tokens)
	clock := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	svc.now = func() time.Time { return clock }

	ctx := t.Context()
	phone, err := svc.Register(ctx, "alice", "secret pass")
	if err != nil {
		t.Fatal(err)
	}
	if phone.RefreshToken == "" || !phone.RefreshExpiresAt.Equal(clock.Add(auth.RefreshTTL)) {
		t.Fatalf("注册未返回预期刷新令牌: %+v", phone)
	}
	desktop, err := svc.Login(ctx, "alice", "secret pass")
	if err != nil {
		t.Fatal(err)
	}
	if desktop.RefreshToken == phone.RefreshToken {
		t.Fatal("两次登录返回了相同的刷新令牌")
	}

	// 推进时间并刷新，旧令牌立即失效，新令牌过期时间自动顺延。
	clock = clock.Add(24 * time.Hour)
	renewed, err := svc.Refresh(ctx, phone.RefreshToken)
	if err != nil {
		t.Fatal(err)
	}
	if renewed.RefreshToken == phone.RefreshToken || !renewed.RefreshExpiresAt.Equal(clock.Add(auth.RefreshTTL)) {
		t.Fatalf("刷新未轮换或未续期: %+v", renewed)
	}
	if _, err := svc.Refresh(ctx, phone.RefreshToken); !errors.Is(err, ErrInvalidRefreshToken) {
		t.Fatalf("旧刷新令牌应失效，得到 %v", err)
	}

	// 仅退出手机会话，电脑会话仍可刷新。
	if err := svc.Logout(ctx, renewed.RefreshToken); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Refresh(ctx, renewed.RefreshToken); !errors.Is(err, ErrInvalidRefreshToken) {
		t.Fatalf("已退出会话仍可刷新: %v", err)
	}
	desktop2, err := svc.Refresh(ctx, desktop.RefreshToken)
	if err != nil {
		t.Fatalf("其他设备会话不应受单端退出影响: %v", err)
	}

	// 到达刷新令牌到期时刻后不可续期。
	clock = desktop2.RefreshExpiresAt
	if _, err := svc.Refresh(ctx, desktop2.RefreshToken); !errors.Is(err, ErrInvalidRefreshToken) {
		t.Fatalf("到期会话应被拒绝，得到 %v", err)
	}

	// 重新登录两个设备，再测试全端退出。
	s1, err := svc.Login(ctx, "alice", "secret pass")
	if err != nil {
		t.Fatal(err)
	}
	s2, err := svc.Login(ctx, "alice", "secret pass")
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.LogoutAll(ctx, phone.ID); err != nil {
		t.Fatal(err)
	}
	for _, tok := range []string{s1.RefreshToken, s2.RefreshToken} {
		if _, err := svc.Refresh(ctx, tok); !errors.Is(err, ErrInvalidRefreshToken) {
			t.Fatalf("全端退出后会话仍有效: %v", err)
		}
	}

	// 封禁会同时撤销所有活跃会话，阻止登录与刷新；解封后旧会话仍不可恢复。
	s3, err := svc.Login(ctx, "alice", "secret pass")
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.Ban(ctx, phone.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Login(ctx, "alice", "secret pass"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("封禁用户登录应返回 ErrInvalidCredentials，得到 %v", err)
	}
	if _, err := svc.Refresh(ctx, s3.RefreshToken); !errors.Is(err, ErrInvalidRefreshToken) {
		t.Fatalf("封禁用户刷新应返回 ErrInvalidRefreshToken，得到 %v", err)
	}
	if err := svc.Unban(ctx, phone.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Refresh(ctx, s3.RefreshToken); !errors.Is(err, ErrInvalidRefreshToken) {
		t.Fatalf("解封后旧会话应保持已撤销，得到 %v", err)
	}
	// 即使仅在数据库中把用户改成 banned，未动会话表，刷新也必须拒绝。
	s4, err := svc.Login(ctx, "alice", "secret pass")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&User{}).Where("id = ?", phone.ID).Update("status", Banned).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Refresh(ctx, s4.RefreshToken); !errors.Is(err, ErrInvalidRefreshToken) {
		t.Fatalf("数据库状态为 banned 时刷新必须拒绝，得到 %v", err)
	}
	if err := svc.Ban(ctx, 999999); !errors.Is(err, ErrNotFound) {
		t.Fatalf("封禁不存在用户应返回 ErrNotFound，得到 %v", err)
	}
}

type adminLoginRepo struct {
	Repository
	users           map[string]User
	sessionsCreated int
}

func (r *adminLoginRepo) Credentials(_ context.Context, handle string) (User, error) {
	u, ok := r.users[handle]
	if !ok {
		return User{}, ErrNotFound
	}
	return u, nil
}

func (r *adminLoginRepo) CreateSession(_ context.Context, _ int64, _ [32]byte, _, _ time.Time) error {
	r.sessionsCreated++
	return nil
}

func TestAdminLoginHandlerAndService(t *testing.T) {
	tokens, err := auth.NewTokens("only-for-testing-admin-login-endpoint")
	if err != nil {
		t.Fatal(err)
	}
	hash, err := auth.HashPassword("secret pass")
	if err != nil {
		t.Fatal(err)
	}
	repo := &adminLoginRepo{
		users: map[string]User{
			"alice":  {ID: 1, Handle: "alice", PasswordHash: hash, Status: Active, IsAdmin: false},
			"boss":   {ID: 2, Handle: "boss", PasswordHash: hash, Status: Active, IsAdmin: true},
			"banned": {ID: 3, Handle: "banned", PasswordHash: hash, Status: Banned, IsAdmin: true},
		},
	}
	h := NewHandler(NewService(repo, nil, tokens))
	r := gin.New()
	r.POST("/admin/login", h.AdminLogin)

	post := func(body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/admin/login", strings.NewReader(body))
		r.ServeHTTP(rec, req)
		return rec
	}

	// 普通用户密码错误、不存在、或已封禁统一返回 401，避免泄露管理员身份。
	for _, body := range []string{
		`{"handle":"alice","password":"wrong"}`,
		`{"handle":"nobody","password":"secret pass"}`,
		`{"handle":"banned","password":"secret pass"}`,
	} {
		if rec := post(body); rec.Code != http.StatusUnauthorized {
			t.Fatalf("body %s: got %d, want 401", body, rec.Code)
		}
	}

	// 普通用户密码正确也禁止登录管理后台，且不创建任何会话。
	if rec := post(`{"handle":"alice","password":"secret pass"}`); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), `"admin required"`) {
		t.Fatalf("normal user admin login: code=%d body=%s", rec.Code, rec.Body.String())
	}
	if repo.sessionsCreated != 0 {
		t.Fatalf("普通用户尝试登录管理后台不应创建会话，got %d", repo.sessionsCreated)
	}

	// 管理员正常登录成功。
	ok := post(`{"handle":"boss","password":"secret pass"}`)
	if ok.Code != http.StatusOK || ok.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("admin login failed: code=%d cache=%q body=%s", ok.Code, ok.Header().Get("Cache-Control"), ok.Body.String())
	}
	var out Login
	if err := json.Unmarshal(ok.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if !out.IsAdmin || out.Handle != "boss" || out.Token == "" || out.RefreshToken == "" || repo.sessionsCreated != 1 {
		t.Fatalf("unexpected admin login result: %+v sessions=%d", out, repo.sessionsCreated)
	}
}
