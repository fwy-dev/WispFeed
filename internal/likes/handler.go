package likes

import (
	"context"
	"errors"
	"net/http"
	"strconv"

	"github.com/fwy-dev/WispFeed/internal/platform/httpx"
	"github.com/fwy-dev/WispFeed/internal/users"
	"github.com/gin-gonic/gin"
)

type Handler struct{ service *Service }

func NewHandler(service *Service) *Handler { return &Handler{service: service} }

// 从路径解析帖子 ID，失败时返回 404
func postID(c *gin.Context) (int64, bool) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		httpx.Error(c, http.StatusNotFound, ErrNoPost.Error())
		return 0, false
	}
	return id, true
}

func (h *Handler) Like(c *gin.Context) {
	h.write(c, h.service.Like)
}

func (h *Handler) Unlike(c *gin.Context) {
	h.write(c, h.service.Unlike)
}

func (h *Handler) write(c *gin.Context, change func(context.Context, int64, int64) error) {
	post, ok := postID(c)
	if !ok {
		return
	}
	ctx := c.Request.Context()
	err := change(ctx, users.ID(ctx), post)
	if errors.Is(err, ErrNoPost) {
		httpx.Error(c, http.StatusNotFound, ErrNoPost.Error())
		return
	}
	if err != nil {
		httpx.ServerError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}
