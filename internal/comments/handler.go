package comments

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

func respondError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, ErrInvalidBody):
		httpx.Error(c, http.StatusBadRequest, err.Error())
	case errors.Is(err, ErrNoPost), errors.Is(err, ErrNoComment):
		httpx.Error(c, http.StatusNotFound, err.Error())
	case errors.Is(err, ErrForbidden):
		httpx.Error(c, http.StatusForbidden, err.Error())
	default:
		httpx.ServerError(c, err)
	}
}

func (h *Handler) Create(c *gin.Context) {
	postID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || postID < 1 {
		httpx.Error(c, http.StatusNotFound, ErrNoPost.Error())
		return
	}
	var in struct {
		Body     string `json:"body"`
		ParentID *int64 `json:"parent_id"`
	}
	if err := httpx.Decode(c, &in); err != nil {
		httpx.Error(c, http.StatusBadRequest, ErrInvalidBody.Error())
		return
	}
	ctx := c.Request.Context()
	item, err := h.service.Create(ctx, users.ID(ctx), postID, in.Body, in.ParentID)
	if err != nil {
		respondError(c, err)
		return
	}
	httpx.JSON(c, http.StatusCreated, item)
}

func (h *Handler) List(c *gin.Context) {
	postID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || postID < 1 {
		httpx.Error(c, http.StatusNotFound, ErrNoPost.Error())
		return
	}
	q, ok := httpx.Pagination(c, "a comment")
	if !ok {
		return
	}
	ctx := c.Request.Context()
	page, err := h.service.List(ctx, users.ID(ctx), postID, q)
	if err != nil {
		respondError(c, err)
		return
	}
	httpx.JSON(c, http.StatusOK, page)
}

func (h *Handler) Replies(c *gin.Context) {
	rootID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || rootID < 1 {
		httpx.Error(c, http.StatusNotFound, ErrNoComment.Error())
		return
	}
	q, ok := httpx.Pagination(c, "a comment")
	if !ok {
		return
	}
	ctx := c.Request.Context()
	page, err := h.service.Replies(ctx, users.ID(ctx), rootID, q)
	if err != nil {
		respondError(c, err)
		return
	}
	httpx.JSON(c, http.StatusOK, page)
}

func (h *Handler) Delete(c *gin.Context) {
	commentID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || commentID < 1 {
		httpx.Error(c, http.StatusNotFound, ErrNoComment.Error())
		return
	}
	ctx := c.Request.Context()
	if err := h.service.Delete(ctx, users.ID(ctx), commentID); err != nil {
		respondError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}
