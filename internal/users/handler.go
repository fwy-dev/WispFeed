package users

import (
	"context"
	"errors"
	"log/slog"
	"mime/multipart"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/fwy-dev/WispFeed/internal/auth"
	"github.com/fwy-dev/WispFeed/internal/platform/httpx"
	"github.com/gin-gonic/gin"
)

type Handler struct{ service *Service }

func NewHandler(service *Service) *Handler { return &Handler{service: service} }

func respondError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, ErrInvalidHandle), errors.Is(err, ErrSelfFollow),
		errors.Is(err, ErrInvalidPassword), errors.Is(err, ErrInvalidBio), errors.Is(err, ErrEmptyUpdate):
		httpx.Error(c, http.StatusBadRequest, err.Error())
	case errors.Is(err, ErrInvalidCredentials), errors.Is(err, ErrInvalidRefreshToken), errors.Is(err, auth.ErrInvalidToken):
		httpx.Error(c, http.StatusUnauthorized, err.Error())
	case errors.Is(err, ErrAdminRequired):
		httpx.Error(c, http.StatusForbidden, err.Error())
	case errors.Is(err, ErrHandleTaken):
		httpx.Error(c, http.StatusConflict, ErrHandleTaken.Error())
	case errors.Is(err, ErrNotFound), errors.Is(err, ErrAvatarNotFound):
		httpx.Error(c, http.StatusNotFound, err.Error())
	case errors.Is(err, ErrInvalidAvatar):
		httpx.Error(c, http.StatusUnsupportedMediaType, err.Error())
	case errors.Is(err, ErrAvatarTooLarge):
		httpx.Error(c, http.StatusRequestEntityTooLarge, err.Error())
	case errors.Is(err, ErrStorageDown):
		slog.ErrorContext(c.Request.Context(), "avatar storage failed", "error", err)
		httpx.Error(c, http.StatusServiceUnavailable, ErrStorageDown.Error())
	default:
		httpx.ServerError(c, err)
	}
}

type credentials struct {
	Handle   string `json:"handle"`
	Password string `json:"password"`
}

type refreshRequest struct {
	RefreshToken string `json:"refresh_token"`
}

func (h *Handler) Create(c *gin.Context) {
	var in credentials
	if err := httpx.Decode(c, &in); err != nil {
		httpx.Error(c, http.StatusBadRequest, "invalid credentials format")
		return
	}
	result, err := h.service.Register(c.Request.Context(), in.Handle, in.Password)
	if err != nil {
		respondError(c, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	httpx.JSON(c, http.StatusCreated, result)
}

func (h *Handler) Login(c *gin.Context) {
	var in credentials
	if err := httpx.Decode(c, &in); err != nil {
		httpx.Error(c, http.StatusBadRequest, "invalid credentials format")
		return
	}
	result, err := h.service.Login(c.Request.Context(), in.Handle, in.Password)
	if err != nil {
		respondError(c, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	httpx.JSON(c, http.StatusOK, result)
}

func (h *Handler) AdminLogin(c *gin.Context) {
	var in credentials
	if err := httpx.Decode(c, &in); err != nil {
		httpx.Error(c, http.StatusBadRequest, "invalid credentials format")
		return
	}
	result, err := h.service.LoginAdmin(c.Request.Context(), in.Handle, in.Password)
	if err != nil {
		respondError(c, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	httpx.JSON(c, http.StatusOK, result)
}

func (h *Handler) Refresh(c *gin.Context) {
	var in refreshRequest
	if err := httpx.Decode(c, &in); err != nil {
		httpx.Error(c, http.StatusBadRequest, "invalid refresh request")
		return
	}
	result, err := h.service.Refresh(c.Request.Context(), in.RefreshToken)
	if err != nil {
		respondError(c, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	httpx.JSON(c, http.StatusOK, result)
}

func (h *Handler) Logout(c *gin.Context) {
	var in refreshRequest
	if err := httpx.Decode(c, &in); err != nil || in.RefreshToken == "" || strings.TrimSpace(in.RefreshToken) != in.RefreshToken {
		httpx.Error(c, http.StatusBadRequest, "invalid logout request")
		return
	}
	if err := h.service.Logout(c.Request.Context(), in.RefreshToken); err != nil {
		respondError(c, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	auth.ClearAdminCookie(c.Writer, c.Request)
	c.Status(http.StatusNoContent)
}

func (h *Handler) LogoutAll(c *gin.Context) {
	ctx := c.Request.Context()
	if err := h.service.LogoutAll(ctx, ID(ctx)); err != nil {
		respondError(c, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	auth.ClearAdminCookie(c.Writer, c.Request)
	c.Status(http.StatusNoContent)
}

func (h *Handler) ChangePassword(c *gin.Context) {
	var in struct {
		OldPassword string `json:"old_password"`
		NewPassword string `json:"new_password"`
	}
	if err := httpx.Decode(c, &in); err != nil {
		httpx.Error(c, http.StatusBadRequest, "invalid password update")
		return
	}
	ctx := c.Request.Context()
	result, err := h.service.ChangePassword(ctx, ID(ctx), in.OldPassword, in.NewPassword)
	if err != nil {
		respondError(c, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	httpx.JSON(c, http.StatusOK, result)
}

type ctxKey struct{}

// 仅放行持有有效令牌的请求
func (h *Handler) Auth(c *gin.Context) {
	r := c.Request
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok {
		httpx.Error(c, http.StatusUnauthorized, "missing bearer token")
		return
	}
	id, expires, err := h.service.Authenticate(token)
	if err != nil {
		respondError(c, err)
		return
	}
	// 实时事件流也必须在令牌到期时断开。
	ctx, cancel := context.WithDeadline(r.Context(), expires)
	defer cancel()
	c.Request = r.WithContext(context.WithValue(ctx, ctxKey{}, id))
	c.Next()
}

// SoftJWTAuth 允许游客浏览；传入 Authorization 时必须通过本地验签，避免把过期令牌静默降级为匿名。
func (h *Handler) SoftJWTAuth(c *gin.Context) {
	c.Writer.Header().Add("Vary", "Authorization")
	if c.GetHeader("Authorization") == "" {
		c.Next()
		return
	}
	h.Auth(c)
}

// 从请求上下文获取已认证的用户 ID
func ID(ctx context.Context) int64 {
	id, _ := ctx.Value(ctxKey{}).(int64)
	return id
}

func (h *Handler) Me(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	ctx := c.Request.Context()
	account, err := h.service.Me(ctx, ID(ctx))
	if err != nil {
		respondError(c, err)
		return
	}
	httpx.JSON(c, http.StatusOK, account)
}

func (h *Handler) UpdateMe(c *gin.Context) {
	var in struct {
		Handle *string `json:"handle"`
		Bio    *string `json:"bio"`
	}
	if err := httpx.Decode(c, &in); err != nil {
		httpx.Error(c, http.StatusBadRequest, "invalid profile update")
		return
	}
	ctx := c.Request.Context()
	account, err := h.service.UpdateProfile(ctx, ID(ctx), in.Handle, in.Bio)
	if err != nil {
		respondError(c, err)
		return
	}
	httpx.JSON(c, http.StatusOK, account)
}

const maxAvatarRequest = AvatarLimit + (512 << 10)

func (h *Handler) UploadAvatar(c *gin.Context) {
	if c.ContentType() != "multipart/form-data" {
		httpx.Error(c, http.StatusBadRequest, "expected multipart/form-data with one file")
		return
	}
	r := c.Request
	r.Body = http.MaxBytesReader(c.Writer, r.Body, maxAvatarRequest)
	if err := r.ParseMultipartForm(1 << 20); err != nil {
		var large *http.MaxBytesError
		if errors.As(err, &large) || errors.Is(err, multipart.ErrMessageTooLarge) {
			httpx.Error(c, http.StatusRequestEntityTooLarge, ErrAvatarTooLarge.Error())
		} else {
			httpx.Error(c, http.StatusBadRequest, "expected multipart/form-data with one file")
		}
		return
	}
	defer r.MultipartForm.RemoveAll()
	files := r.MultipartForm.File["file"]
	if len(files) != 1 || len(r.MultipartForm.File) != 1 || len(r.MultipartForm.Value) != 0 {
		httpx.Error(c, http.StatusBadRequest, "send one file in the file field")
		return
	}
	file, err := files[0].Open()
	if err != nil {
		httpx.ServerError(c, err)
		return
	}
	defer file.Close()
	ctx := r.Context()
	account, err := h.service.UploadAvatar(ctx, ID(ctx), file, files[0].Size)
	if err != nil {
		respondError(c, err)
		return
	}
	httpx.JSON(c, http.StatusOK, account)
}

func (h *Handler) RemoveAvatar(c *gin.Context) {
	ctx := c.Request.Context()
	account, err := h.service.RemoveAvatar(ctx, ID(ctx))
	if err != nil {
		respondError(c, err)
		return
	}
	httpx.JSON(c, http.StatusOK, account)
}

func (h *Handler) ShowAvatar(c *gin.Context) {
	userID, err := strconv.ParseInt(c.Param("user"), 10, 64)
	if err != nil || userID < 1 {
		httpx.Error(c, http.StatusNotFound, ErrAvatarNotFound.Error())
		return
	}
	ctx := c.Request.Context()
	file, ext, err := h.service.OpenAvatar(ctx, userID, c.Param("file"))
	if err != nil {
		respondError(c, err)
		return
	}
	defer file.Close()
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Cache-Control", "public, max-age=31536000, immutable")
	http.ServeContent(c.Writer, c.Request, "avatar"+ext, time.Time{}, file)
}

func (h *Handler) Show(c *gin.Context) {
	ctx := c.Request.Context()
	profile, err := h.service.Profile(ctx, ID(ctx), c.Param("handle"))
	if err != nil {
		respondError(c, err)
		return
	}
	httpx.JSON(c, http.StatusOK, profile)
}

func (h *Handler) Suggest(c *gin.Context) {
	ctx := c.Request.Context()
	list, err := h.service.Suggestions(ctx, ID(ctx))
	if err != nil {
		respondError(c, err)
		return
	}
	httpx.JSON(c, http.StatusOK, gin.H{"users": list})
}

func (h *Handler) Following(c *gin.Context) {
	q, ok := httpx.Pagination(c, "a user")
	if !ok {
		return
	}
	ctx := c.Request.Context()
	page, err := h.service.Following(ctx, ID(ctx), c.Param("handle"), q)
	if err != nil {
		respondError(c, err)
		return
	}
	httpx.JSON(c, http.StatusOK, page)
}

func (h *Handler) Followers(c *gin.Context) {
	q, ok := httpx.Pagination(c, "a user")
	if !ok {
		return
	}
	ctx := c.Request.Context()
	page, err := h.service.Followers(ctx, ID(ctx), c.Param("handle"), q)
	if err != nil {
		respondError(c, err)
		return
	}
	httpx.JSON(c, http.StatusOK, page)
}

func (h *Handler) Follow(c *gin.Context) {
	ctx := c.Request.Context()
	if err := h.service.Follow(ctx, ID(ctx), c.Param("handle")); err != nil {
		respondError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *Handler) Unfollow(c *gin.Context) {
	ctx := c.Request.Context()
	if err := h.service.Unfollow(ctx, ID(ctx), c.Param("handle")); err != nil {
		respondError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}
