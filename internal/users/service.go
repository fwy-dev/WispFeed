// users 包处理注册、认证和用户关系
package users

import (
	"context"
	"errors"
	"log/slog"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/fwy-dev/WispFeed/internal/auth"
	"github.com/fwy-dev/WispFeed/internal/pagination"
)

var validHandle = regexp.MustCompile(`^[a-z0-9_]{3,20}$`)

var (
	ErrInvalidHandle       = errors.New("handle must be 3 to 20 of a-z, 0-9 and _")
	ErrHandleTaken         = errors.New("that handle is taken")
	ErrInvalidCredentials  = errors.New("invalid username or password")
	ErrInvalidPassword     = errors.New("password must not be blank and must be at most 72 bytes")
	ErrInvalidRefreshToken = errors.New("invalid refresh token")
	ErrAdminRequired       = errors.New("admin required")
	ErrNotFound            = errors.New("no such user")
	ErrSelfFollow          = errors.New("you can't follow yourself")
)

type Account struct {
	IsAdmin   bool   `json:"is_admin,omitempty"`
	Handle    string `json:"handle"`
	ID        int64  `json:"id"`
	Bio       string `json:"bio,omitempty"`
	AvatarURL string `json:"avatar_url,omitempty"`
}

type Login struct {
	Account
	auth.AccessToken
	RefreshToken     string    `json:"refresh_token"`
	RefreshExpiresAt time.Time `json:"refresh_expires_at"`
}

// 个人主页展示的账号数据
type Profile struct {
	ID           int64     `json:"id"`
	Handle       string    `json:"handle"`
	Bio          string    `json:"bio,omitempty"`
	AvatarURL    string    `json:"avatar_url,omitempty"`
	Joined       time.Time `json:"joined"`
	Followers    int       `json:"followers"`
	Following    int       `json:"following"`
	Posts        int       `json:"posts"`
	FollowedByMe bool      `json:"followed_by_me"`
}

// 推荐关注的账号
type Suggestion struct {
	Handle    string `json:"handle"`
	AvatarURL string `json:"avatar_url,omitempty"`
	Followers int    `json:"followers"`
}

// 关注/粉丝列表条目
type SocialUser struct {
	ID           int64  `json:"id"`
	Handle       string `json:"handle"`
	Bio          string `json:"bio,omitempty"`
	AvatarURL    string `json:"avatar_url,omitempty"`
	Followers    int    `json:"followers"`
	FollowedByMe bool   `json:"followed_by_me"`
}

type SocialPage struct {
	NextCursor *int64       `json:"next_cursor"`
	Users      []SocialUser `json:"users"`
}

type Repository interface {
	Register(ctx context.Context, handle string, hash string) (int64, error)
	Credentials(ctx context.Context, handle string) (User, error)
	CredentialsByID(ctx context.Context, id int64) (User, error)
	ChangePassword(ctx context.Context, userID int64, passwordHash string, refreshHash [32]byte, now, refreshExpires time.Time) (Account, error)
	CreateSession(ctx context.Context, userID int64, hash [32]byte, createdAt, expiresAt time.Time) error
	RotateSession(ctx context.Context, oldHash, newHash [32]byte, now, newExpiresAt time.Time) (Account, error)
	RevokeSession(ctx context.Context, hash [32]byte, now time.Time) error
	RevokeAllSessions(ctx context.Context, userID int64, now time.Time) error
	SetStatus(ctx context.Context, userID int64, status Status, now time.Time) error
	Account(ctx context.Context, id int64) (Account, error)
	UpdateProfile(ctx context.Context, id int64, handle, bio *string) (Account, error)
	SetAvatar(ctx context.Context, id int64, key *string) (Account, error)
	HasAvatar(ctx context.Context, id int64, key string) (bool, error)
	Profile(ctx context.Context, viewer int64, handle string) (Profile, error)
	IsFollowingHandle(ctx context.Context, viewer int64, handle string) (bool, error)
	Suggestions(ctx context.Context, viewer int64) ([]Suggestion, error)
	Following(ctx context.Context, viewer int64, handle string, before int64, count int) ([]SocialUser, error)
	Followers(ctx context.Context, viewer int64, handle string, before int64, count int) ([]SocialUser, error)
	ByHandle(ctx context.Context, handle string) (int64, error)
	Follow(ctx context.Context, follower, followee int64) (mutualChanged bool, err error)
	Unfollow(ctx context.Context, follower, followee int64) (remaining int, mutualChanged bool, err error)
}

type Timelines interface {
	Drop(ctx context.Context, user int64) error
	AfterUnfollow(ctx context.Context, author int64, remaining int) error
}

type Service struct {
	repo           Repository
	timelines      Timelines
	tokens         *auth.Tokens
	storage        AvatarStorage
	invalidate     func(context.Context, ...int64)
	onMutualChange func(context.Context, int64, int64)
	profileCache   *ProfileCache
	now            func() time.Time
	refreshTTL     time.Duration
}

func NewService(repo Repository, timelines Timelines, tokens *auth.Tokens) *Service {
	return &Service{
		repo:       repo,
		timelines:  timelines,
		tokens:     tokens,
		now:        time.Now,
		refreshTTL: auth.RefreshTTL,
	}
}

func (s *Service) WithStorage(storage AvatarStorage) *Service {
	s.storage = storage
	return s
}

func (s *Service) WithInvalidator(fn func(context.Context, ...int64)) *Service {
	s.invalidate = fn
	return s
}

func (s *Service) WithOnMutualChange(fn func(context.Context, int64, int64)) *Service {
	s.onMutualChange = fn
	return s
}

func (s *Service) WithProfileCache(pc *ProfileCache) *Service {
	s.profileCache = pc
	return s
}

func (s *Service) Register(ctx context.Context, handle, password string) (Login, error) {
	if !validHandle.MatchString(handle) {
		return Login{}, ErrInvalidHandle
	}
	hash, err := auth.HashPassword(password)
	if err != nil {
		if errors.Is(err, auth.ErrEmptyPassword) || errors.Is(err, auth.ErrPasswordTooLong) {
			return Login{}, ErrInvalidPassword
		}
		return Login{}, err
	}
	id, err := s.repo.Register(ctx, handle, hash)
	if err != nil {
		return Login{}, err
	}
	// 新用户注册后立即清除可能存在的空值防穿透缓存
	s.profileCache.Invalidate(ctx, handle)
	return s.issue(ctx, id, handle, false)
}

func (s *Service) authenticateCredentials(ctx context.Context, handle, password string) (User, error) {
	if !validHandle.MatchString(handle) {
		return User{}, ErrInvalidCredentials
	}
	user, err := s.repo.Credentials(ctx, handle)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return User{}, err
	}
	if !auth.CheckPassword(user.PasswordHash, password) || user.Status != Active || err != nil {
		return User{}, ErrInvalidCredentials
	}
	return user, nil
}

// 登录只从主库查询凭据。账号不存在、已封禁或密码不匹配统一返回认证失败。
func (s *Service) Login(ctx context.Context, handle, password string) (Login, error) {
	user, err := s.authenticateCredentials(ctx, handle, password)
	if err != nil {
		return Login{}, err
	}
	return s.issue(ctx, user.ID, user.Handle, user.IsAdmin)
}

// LoginAdmin 仅允许状态正常的管理员账号登录管理后台，普通账号不会创建会话或签发令牌。
func (s *Service) LoginAdmin(ctx context.Context, handle, password string) (Login, error) {
	user, err := s.authenticateCredentials(ctx, handle, password)
	if err != nil {
		return Login{}, err
	}
	if !user.IsAdmin {
		return Login{}, ErrAdminRequired
	}
	return s.issue(ctx, user.ID, user.Handle, true)
}

func (s *Service) issue(ctx context.Context, id int64, handle string, isAdmin bool) (Login, error) {
	rawRefresh, refreshHash, err := auth.NewRefreshToken()
	if err != nil {
		return Login{}, err
	}
	now := s.now().UTC().Truncate(time.Microsecond)
	refreshExpires := now.Add(s.refreshTTL)
	if err := s.repo.CreateSession(ctx, id, refreshHash, now, refreshExpires); err != nil {
		return Login{}, err
	}
	access, err := s.tokens.Issue(id)
	if err != nil {
		return Login{}, err
	}
	return Login{
		Account:          Account{ID: id, Handle: handle, IsAdmin: isAdmin},
		AccessToken:      access,
		RefreshToken:     rawRefresh,
		RefreshExpiresAt: refreshExpires,
	}, nil
}

// Refresh 校验旧刷新令牌与账号状态，轮换为新会话并自动续期，再签发新的短期 JWT。
func (s *Service) Refresh(ctx context.Context, rawRefresh string) (Login, error) {
	oldHash, ok := auth.HashRefreshToken(rawRefresh)
	if !ok {
		return Login{}, ErrInvalidRefreshToken
	}
	newRaw, newHash, err := auth.NewRefreshToken()
	if err != nil {
		return Login{}, err
	}
	now := s.now().UTC().Truncate(time.Microsecond)
	newExpires := now.Add(s.refreshTTL)
	account, err := s.repo.RotateSession(ctx, oldHash, newHash, now, newExpires)
	if err != nil {
		return Login{}, err
	}
	access, err := s.tokens.Issue(account.ID)
	if err != nil {
		return Login{}, err
	}
	return Login{
		Account:          account,
		AccessToken:      access,
		RefreshToken:     newRaw,
		RefreshExpiresAt: newExpires,
	}, nil
}

// Logout 仅撤销提交的刷新令牌对应的单条会话，不要求访问令牌未过期。
func (s *Service) Logout(ctx context.Context, rawRefresh string) error {
	hash, ok := auth.HashRefreshToken(rawRefresh)
	if !ok {
		return ErrInvalidRefreshToken
	}
	return s.repo.RevokeSession(ctx, hash, s.now().UTC().Truncate(time.Microsecond))
}

// LogoutAll 撤销当前账号的全部活跃会话。
func (s *Service) LogoutAll(ctx context.Context, userID int64) error {
	return s.repo.RevokeAllSessions(ctx, userID, s.now().UTC().Truncate(time.Microsecond))
}

// ChangePassword 校验旧密码后更新密码哈希，在同事务撤销全部旧会话并为当前设备签发新会话。
func (s *Service) ChangePassword(ctx context.Context, userID int64, oldPassword, newPassword string) (Login, error) {
	newHash, err := auth.HashPassword(newPassword)
	if err != nil {
		if errors.Is(err, auth.ErrEmptyPassword) || errors.Is(err, auth.ErrPasswordTooLong) {
			return Login{}, ErrInvalidPassword
		}
		return Login{}, err
	}
	user, err := s.repo.CredentialsByID(ctx, userID)
	if errors.Is(err, ErrNotFound) {
		return Login{}, ErrInvalidCredentials
	}
	if err != nil {
		return Login{}, err
	}
	if user.Status != Active || !auth.CheckPassword(user.PasswordHash, oldPassword) {
		return Login{}, ErrInvalidCredentials
	}
	rawRefresh, refreshHash, err := auth.NewRefreshToken()
	if err != nil {
		return Login{}, err
	}
	now := s.now().UTC().Truncate(time.Microsecond)
	refreshExpires := now.Add(s.refreshTTL)
	account, err := s.repo.ChangePassword(ctx, userID, newHash, refreshHash, now, refreshExpires)
	if err != nil {
		return Login{}, err
	}
	access, err := s.tokens.Issue(account.ID)
	if err != nil {
		return Login{}, err
	}
	return Login{
		Account:          account,
		AccessToken:      access,
		RefreshToken:     rawRefresh,
		RefreshExpiresAt: refreshExpires,
	}, nil
}

// Ban 将账号置为封禁并在同一事务内撤销其所有会话，阻止后续登录与续期。
func (s *Service) Ban(ctx context.Context, userID int64) error {
	return s.repo.SetStatus(ctx, userID, Banned, s.now().UTC().Truncate(time.Microsecond))
}

// Unban 恢复账号为正常状态，原已撤销的会话保持失效，用户需重新登录。
func (s *Service) Unban(ctx context.Context, userID int64) error {
	return s.repo.SetStatus(ctx, userID, Active, s.now().UTC().Truncate(time.Microsecond))
}

// Authenticate 不依赖账号仓库，普通请求只需本地验签。
func (s *Service) Authenticate(token string) (int64, time.Time, error) {
	return s.tokens.Verify(token)
}

func (s *Service) Me(ctx context.Context, id int64) (Account, error) {
	return s.repo.Account(ctx, id)
}

// UpdateProfile 允许修改用户名（需满足格式和唯一性）和个人简介（最多 160 字）。
func (s *Service) UpdateProfile(ctx context.Context, id int64, handle, bio *string) (Account, error) {
	if handle == nil && bio == nil {
		return Account{}, ErrEmptyUpdate
	}
	var nextHandle *string
	if handle != nil {
		h := strings.TrimSpace(*handle)
		if !validHandle.MatchString(h) {
			return Account{}, ErrInvalidHandle
		}
		nextHandle = &h
	}
	var nextBio *string
	if bio != nil {
		b := strings.TrimSpace(*bio)
		if utf8.RuneCountInString(b) > 160 {
			return Account{}, ErrInvalidBio
		}
		nextBio = &b
	}
	var oldHandle string
	if s.profileCache != nil {
		if prev, err := s.repo.Account(ctx, id); err == nil {
			oldHandle = prev.Handle
		}
	}
	account, err := s.repo.UpdateProfile(ctx, id, nextHandle, nextBio)
	if err == nil {
		if s.invalidate != nil {
			s.invalidate(ctx, id)
		}
		if oldHandle != "" && oldHandle != account.Handle {
			s.profileCache.Invalidate(ctx, oldHandle, account.Handle)
		} else {
			s.profileCache.Invalidate(ctx, account.Handle)
		}
	}
	return account, err
}

func (s *Service) Profile(ctx context.Context, viewer int64, handle string) (Profile, error) {
	if s.profileCache == nil {
		return s.repo.Profile(ctx, viewer, handle)
	}
	// 共享主页主体走三级缓存（防穿透空值 + singleflight 防击穿 + 随机 TTL 防雪崩）
	profile, found, err := s.profileCache.profiles.Get(ctx, handle, func(c context.Context, h string) (Profile, bool, error) {
		p, err := s.repo.Profile(c, 0, h)
		if errors.Is(err, ErrNotFound) {
			return Profile{}, false, nil
		}
		if err != nil {
			return Profile{}, false, err
		}
		p.FollowedByMe = false
		return p, true, nil
	})
	if err != nil {
		return Profile{}, err
	}
	if !found {
		return Profile{}, ErrNotFound
	}
	if viewer > 0 {
		followed, err := s.repo.IsFollowingHandle(ctx, viewer, handle)
		if err != nil {
			return Profile{}, err
		}
		profile.FollowedByMe = followed
	}
	return profile, nil
}

func (s *Service) Suggestions(ctx context.Context, viewer int64) ([]Suggestion, error) {
	return s.repo.Suggestions(ctx, viewer)
}

func (s *Service) Following(ctx context.Context, viewer int64, handle string, q pagination.Query) (SocialPage, error) {
	before, count := q.Bounds()
	rows, err := s.repo.Following(ctx, viewer, handle, before, count)
	if err != nil {
		return SocialPage{}, err
	}
	items, next := pagination.Split(q, rows, func(u SocialUser) int64 { return u.ID })
	return SocialPage{Users: items, NextCursor: next}, nil
}

func (s *Service) Followers(ctx context.Context, viewer int64, handle string, q pagination.Query) (SocialPage, error) {
	before, count := q.Bounds()
	rows, err := s.repo.Followers(ctx, viewer, handle, before, count)
	if err != nil {
		return SocialPage{}, err
	}
	items, next := pagination.Split(q, rows, func(u SocialUser) int64 { return u.ID })
	return SocialPage{Users: items, NextCursor: next}, nil
}

func (s *Service) Follow(ctx context.Context, user int64, handle string) error {
	target, err := s.repo.ByHandle(ctx, handle)
	if err != nil {
		return err
	}
	if user == target {
		return ErrSelfFollow
	}
	changed, err := s.repo.Follow(ctx, user, target)
	if err != nil {
		return err
	}
	if changed && s.onMutualChange != nil {
		s.onMutualChange(ctx, user, target)
	}
	s.invalidateRelation(ctx, user, target, handle, -1)
	return nil
}

func (s *Service) Unfollow(ctx context.Context, user int64, handle string) error {
	target, err := s.repo.ByHandle(ctx, handle)
	if err != nil {
		return err
	}
	remaining, changed, err := s.repo.Unfollow(ctx, user, target)
	if err != nil {
		return err
	}
	if changed && s.onMutualChange != nil {
		s.onMutualChange(ctx, user, target)
	}
	s.invalidateRelation(ctx, user, target, handle, remaining)
	return nil
}

// 关系已提交。客户端断开后仍短暂尝试清理，缓存错误不能把成功写入变成 500。
// remaining 为 -1 表示没有删除关系，不需要检查作者是否跌破阈值。
func (s *Service) invalidateRelation(ctx context.Context, user, target int64, handle string, remaining int) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
	defer cancel()
	err := s.timelines.Drop(ctx, user)
	if remaining >= 0 {
		err = errors.Join(err, s.timelines.AfterUnfollow(ctx, target, remaining))
	}
	if err != nil {
		slog.Warn("follow committed but timeline invalidation failed", "reader", user, "author", target, "error", err)
	}
	s.invalidateFollowProfiles(ctx, user, handle)
}

func (s *Service) invalidateFollowProfiles(ctx context.Context, followerID int64, targetHandle string) {
	if s.profileCache == nil {
		return
	}
	handles := []string{targetHandle}
	if follower, err := s.repo.Account(ctx, followerID); err == nil && follower.Handle != "" {
		handles = append(handles, follower.Handle)
	}
	s.profileCache.Invalidate(ctx, handles...)
}
