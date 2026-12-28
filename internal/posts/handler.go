package posts

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/fwy-dev/WispFeed/internal/platform/httpx"
	"github.com/fwy-dev/WispFeed/internal/users"
	"github.com/gin-gonic/gin"
	"github.com/prometheus/client_golang/prometheus"
)

type Handler struct {
	service     *Service
	postCreates *prometheus.CounterVec
}

func NewHandler(service *Service) *Handler {
	return &Handler{
		service: service,
		postCreates: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "feed_post_create_total",
			Help: "Post creation outcomes (created, replay, conflict, invalid, error).",
		}, []string{"result"}),
	}
}

func (h *Handler) RegisterMetrics(reg prometheus.Registerer) {
	if reg == nil || h.postCreates == nil {
		return
	}
	_ = reg.Register(h.postCreates)
}

func (h *Handler) countCreate(result string) {
	if h.postCreates != nil {
		h.postCreates.WithLabelValues(result).Inc()
	}
}

// 使用当前登录用户的身份发帖
func (h *Handler) Create(c *gin.Context) {
	ctx := c.Request.Context()
	var in struct {
		Body            string  `json:"body"`
		MediaIDs        []int64 `json:"media_ids"`
		ClientRequestID *string `json:"client_request_id"`
	}
	if err := httpx.Decode(c, &in); err != nil {
		h.countCreate("invalid")
		httpx.Error(c, http.StatusBadRequest, ErrInvalidBody.Error())
		return
	}
	post, created, err := h.service.CreateWithRequestID(ctx, users.ID(ctx), in.Body, in.ClientRequestID, in.MediaIDs...)
	switch {
	case errors.Is(err, ErrInvalidMedia), errors.Is(err, ErrInvalidBody), errors.Is(err, ErrInvalidRequestID):
		h.countCreate("invalid")
		httpx.Error(c, http.StatusBadRequest, err.Error())
		return
	case errors.Is(err, ErrRequestConflict):
		h.countCreate("conflict")
		httpx.Error(c, http.StatusConflict, ErrRequestConflict.Error())
		return
	}
	if err != nil {
		h.countCreate("error")
		httpx.ServerError(c, err)
		return
	}
	status := http.StatusCreated
	if !created {
		h.countCreate("replay")
		status = http.StatusOK
	} else {
		h.countCreate("created")
	}
	httpx.JSON(c, status, post.published())
}

func (h *Handler) List(c *gin.Context) {
	q, ok := httpx.Pagination(c, "a post")
	if !ok {
		return
	}
	ctx := c.Request.Context()
	page, err := h.service.List(ctx, users.ID(ctx), c.Param("handle"), q)
	if err != nil {
		httpx.ServerError(c, err)
		return
	}
	httpx.JSON(c, http.StatusOK, page)
}

func (h *Handler) Explore(c *gin.Context) {
	q, ok := httpx.Pagination(c, "a post")
	if !ok {
		return
	}
	ctx := c.Request.Context()
	page, err := h.service.Explore(ctx, users.ID(ctx), q)
	if err != nil {
		httpx.ServerError(c, err)
		return
	}
	httpx.JSON(c, http.StatusOK, page)
}

func (h *Handler) Videos(c *gin.Context) {
	q, ok := httpx.Pagination(c, "a post")
	if !ok {
		return
	}
	ctx := c.Request.Context()
	page, err := h.service.Videos(ctx, users.ID(ctx), q)
	if err != nil {
		httpx.ServerError(c, err)
		return
	}
	httpx.JSON(c, http.StatusOK, page)
}

func (h *Handler) Liked(c *gin.Context) {
	q, ok := httpx.Pagination(c, "a post")
	if !ok {
		return
	}
	ctx := c.Request.Context()
	page, err := h.service.Liked(ctx, users.ID(ctx), q)
	if err != nil {
		httpx.ServerError(c, err)
		return
	}
	httpx.JSON(c, http.StatusOK, page)
}

func (h *Handler) Likes(c *gin.Context) {
	limit := 20
	if raw := c.Query("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 {
			httpx.Error(c, http.StatusBadRequest, "limit must be a positive integer")
			return
		}
		limit = n
	}
	cursor, ok := ParseLikesCursor(c)
	if !ok {
		return
	}
	ctx := c.Request.Context()
	page, err := h.service.MostLiked(ctx, users.ID(ctx), cursor, limit)
	if err != nil {
		httpx.ServerError(c, err)
		return
	}
	httpx.JSON(c, http.StatusOK, page)
}

// ParseLikesCursor 解析双字段游标 cursor_likes 与 cursor_id，二者须同时提供或同时省略。
func ParseLikesCursor(c *gin.Context) (*LikesCursor, bool) {
	rawLikes := c.Query("cursor_likes")
	rawID := c.Query("cursor_id")
	if rawLikes == "" && rawID == "" {
		return nil, true
	}
	if rawLikes == "" || rawID == "" {
		httpx.Error(c, http.StatusBadRequest, "cursor_likes and cursor_id must be provided together")
		return nil, false
	}
	cl, err1 := strconv.Atoi(rawLikes)
	cid, err2 := strconv.ParseInt(rawID, 10, 64)
	if err1 != nil || cl < 0 || err2 != nil || cid < 1 {
		httpx.Error(c, http.StatusBadRequest, "invalid likes cursor")
		return nil, false
	}
	return &LikesCursor{Likes: cl, ID: cid}, true
}

func (h *Handler) Show(c *gin.Context) {
	ctx := c.Request.Context()
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id < 1 {
		httpx.Error(c, http.StatusNotFound, ErrNoPost.Error())
		return
	}
	post, err := h.service.Show(ctx, users.ID(ctx), id)
	if errors.Is(err, ErrNoPost) {
		httpx.Error(c, http.StatusNotFound, err.Error())
		return
	}
	if err != nil {
		httpx.ServerError(c, err)
		return
	}
	httpx.JSON(c, http.StatusOK, post)
}

func (h *Handler) Delete(c *gin.Context) {
	ctx := c.Request.Context()
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id < 1 {
		httpx.Error(c, http.StatusNotFound, ErrNoPost.Error())
		return
	}
	err = h.service.Delete(ctx, users.ID(ctx), id)
	if errors.Is(err, ErrNoPost) {
		httpx.Error(c, http.StatusNotFound, err.Error())
		return
	}
	if err != nil {
		httpx.ServerError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}
