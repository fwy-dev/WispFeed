package notify

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/fwy-dev/WispFeed/internal/platform/httpx"
	"github.com/fwy-dev/WispFeed/internal/users"
	"github.com/gin-gonic/gin"
)

type Handler struct{ service *Service }

func NewHandler(service *Service) *Handler { return &Handler{service: service} }

func (h *Handler) List(c *gin.Context) {
	q, ok := httpx.Pagination(c, "a notification")
	if !ok {
		return
	}
	ctx := c.Request.Context()
	page, err := h.service.List(ctx, users.ID(ctx), q)
	if err != nil {
		httpx.ServerError(c, err)
		return
	}
	httpx.JSON(c, http.StatusOK, page)
}

func (h *Handler) Unread(c *gin.Context) {
	ctx := c.Request.Context()
	summary, err := h.service.UnreadSummary(ctx, users.ID(ctx))
	if err != nil {
		httpx.ServerError(c, err)
		return
	}
	httpx.JSON(c, http.StatusOK, summary)
}

func (h *Handler) Read(c *gin.Context) {
	ctx := c.Request.Context()
	var in struct {
		UpTo int64 `json:"up_to"`
		All  bool  `json:"all"`
	}
	if err := httpx.Decode(c, &in); err != nil {
		httpx.Error(c, http.StatusBadRequest, ErrInvalidMarker.Error())
		return
	}
	var err error
	if in.All {
		err = h.service.ReadAll(ctx, users.ID(ctx))
	} else {
		err = h.service.Read(ctx, users.ID(ctx), in.UpTo)
	}
	if errors.Is(err, ErrInvalidMarker) {
		httpx.Error(c, http.StatusBadRequest, ErrInvalidMarker.Error())
		return
	}
	if err != nil {
		httpx.ServerError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// ReadOne 单独标记一条通知为已读，不影响其余未读通知。
func (h *Handler) ReadOne(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id < 1 {
		httpx.Error(c, http.StatusNotFound, ErrNotFound.Error())
		return
	}
	ctx := c.Request.Context()
	err = h.service.ReadOne(ctx, users.ID(ctx), id)
	if errors.Is(err, ErrNotFound) {
		httpx.Error(c, http.StatusNotFound, ErrNotFound.Error())
		return
	}
	if err != nil {
		httpx.ServerError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}
