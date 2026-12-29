// Package admin 提供站内内容管理。管理员权限由主库决定，不写入 JWT。
package admin

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/fwy-dev/WispFeed/internal/auth"
	"github.com/fwy-dev/WispFeed/internal/comments"
	"github.com/fwy-dev/WispFeed/internal/pagination"
	"github.com/fwy-dev/WispFeed/internal/platform/httpx"
	"github.com/fwy-dev/WispFeed/internal/posts"
	"github.com/fwy-dev/WispFeed/internal/users"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

type Handler struct {
	db          *gorm.DB
	accounts    *users.Service
	posts       *posts.Service
	comments    *comments.Service
	tokens      *auth.Tokens
	promURL     string
	opsURL      string
	opsToken    string
	grafanaPath string
	promClient  *http.Client
	opsClient   *http.Client
}

func New(db *gorm.DB, accounts *users.Service, p *posts.Service, cm *comments.Service) *Handler {
	return &Handler{db: db, accounts: accounts, posts: p, comments: cm}
}

// CheckWrites 仅对写请求检查封禁状态，查询失败时不继续处理。
func (h *Handler) CheckWrites(c *gin.Context) {
	if c.Request.Method != http.MethodGet && c.Request.Method != http.MethodHead {
		h.checkAccess(c, false)
	}
}

func (h *Handler) RequireAdmin(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	h.checkAccess(c, true)
}

func (h *Handler) checkAccess(c *gin.Context, adminOnly bool) {
	ctx := c.Request.Context()
	var admin bool
	err := h.db.WithContext(ctx).Raw("select is_admin from users where id = ? and status = 'active'", users.ID(ctx)).Row().Scan(&admin)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		httpx.Error(c, http.StatusUnauthorized, "inactive account")
	case err != nil:
		httpx.ServerError(c, err)
	case adminOnly && !admin:
		httpx.Error(c, http.StatusForbidden, "admin required")
	}
}

type account struct {
	ID        int64        `json:"id"`
	Handle    string       `json:"handle"`
	Status    users.Status `json:"status"`
	IsAdmin   bool         `json:"is_admin"`
	CreatedAt time.Time    `json:"created_at"`
}

func (h *Handler) Users(c *gin.Context) {
	q, ok := httpx.Pagination(c, "a user")
	if !ok {
		return
	}
	before, count := q.Bounds()
	query := h.db.WithContext(c.Request.Context()).Table("users").Select("id, handle, status, is_admin, created_at").Where("id < ?", before)
	if handle := strings.TrimSpace(c.Query("handle")); handle != "" {
		query = query.Where("handle = ?", handle)
	}
	var rows []account
	if err := query.Order("id desc").Limit(count).Scan(&rows).Error; err != nil {
		httpx.ServerError(c, err)
		return
	}
	items, next := pagination.Split(q, rows, func(u account) int64 { return u.ID })
	httpx.JSON(c, http.StatusOK, gin.H{"users": items, "next_cursor": next})
}

type comment struct {
	ID        int64     `json:"id"`
	PostID    int64     `json:"post_id"`
	RootID    *int64    `json:"root_id,omitempty"`
	Handle    string    `json:"handle"`
	Body      string    `json:"body"`
	CreatedAt time.Time `json:"created_at"`
}

func (h *Handler) Comments(c *gin.Context) {
	q, ok := httpx.Pagination(c, "a comment")
	if !ok {
		return
	}
	before, count := q.Bounds()
	var rows []comment
	err := h.db.WithContext(c.Request.Context()).Raw(`
  select c.id, c.post_id, c.root_id, u.handle, c.body, c.created_at
  from comments c join users u on u.id = c.user_id
  where c.id < ? order by c.id desc limit ?`, before, count).Scan(&rows).Error
	if err != nil {
		httpx.ServerError(c, err)
		return
	}
	items, next := pagination.Split(q, rows, func(item comment) int64 { return item.ID })
	httpx.JSON(c, http.StatusOK, gin.H{"comments": items, "next_cursor": next})
}

func (h *Handler) DeletePost(c *gin.Context) {
	h.deleteContent(c, "delete_post", "select user_id from posts where id = ?", h.posts.Delete)
}

func (h *Handler) DeleteComment(c *gin.Context) {
	h.deleteContent(c, "delete_comment", "select user_id from comments where id = ?", h.comments.Delete)
}

// 作者 ID 只从主库读取。沿用原删除事务、计数和缓存失效，审计记录保留实际操作人。
func (h *Handler) deleteContent(c *gin.Context, action, lookup string, remove func(context.Context, int64, int64) error) {
	id, ok := targetID(c)
	if !ok {
		return
	}
	ctx := c.Request.Context()
	var owner int64
	err := h.db.WithContext(ctx).Raw(lookup, id).Row().Scan(&owner)
	if err == nil {
		err = remove(ctx, owner, id)
	}
	finish(c, action, id, err)
}

func (h *Handler) Ban(c *gin.Context) {
	id, ok := targetID(c)
	if ok {
		finish(c, "ban", id, h.accounts.Ban(c.Request.Context(), id))
	}
}

func (h *Handler) Unban(c *gin.Context) {
	id, ok := targetID(c)
	if ok {
		finish(c, "unban", id, h.accounts.Unban(c.Request.Context(), id))
	}
}

func targetID(c *gin.Context) (int64, bool) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id < 1 {
		httpx.Error(c, http.StatusBadRequest, "invalid id")
		return 0, false
	}
	return id, true
}

func finish(c *gin.Context, action string, target int64, err error) {
	switch {
	case errors.Is(err, sql.ErrNoRows), errors.Is(err, posts.ErrNoPost), errors.Is(err, comments.ErrNoComment), errors.Is(err, users.ErrNotFound):
		httpx.Error(c, http.StatusNotFound, "target missing or protected")
	case err != nil:
		httpx.ServerError(c, err)
	default:
		ctx := c.Request.Context()
		slog.InfoContext(ctx, "moderation", "actor_id", users.ID(ctx), "action", action, "target_id", target)
		c.Status(http.StatusNoContent)
	}
}
