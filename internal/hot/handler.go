package hot

import (
	"net/http"
	"strconv"

	"github.com/fwy-dev/WispFeed/internal/platform/httpx"
	"github.com/fwy-dev/WispFeed/internal/posts"
	"github.com/fwy-dev/WispFeed/internal/users"
	"github.com/gin-gonic/gin"
)

type Handler struct{ service *Service }

func NewHandler(service *Service) *Handler { return &Handler{service: service} }

func (h *Handler) List(c *gin.Context) {
	limit := 20
	if raw := c.Query("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 {
			httpx.Error(c, http.StatusBadRequest, "limit must be a positive integer")
			return
		}
		limit = n
	}
	var asOf int64
	if raw := c.Query("as_of"); raw != "" {
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || n < 0 {
			httpx.Error(c, http.StatusBadRequest, "as_of must be a non-negative unix timestamp")
			return
		}
		asOf = n
	}
	var offset int
	if raw := c.Query("offset"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 0 {
			httpx.Error(c, http.StatusBadRequest, "offset must be a non-negative integer")
			return
		}
		offset = n
	}
	fallbackCursor, ok := posts.ParseLikesCursor(c)
	if !ok {
		return
	}
	windowOnly := c.Query("window_only")
	if windowOnly != "" && windowOnly != "0" && windowOnly != "1" {
		httpx.Error(c, http.StatusBadRequest, "window_only must be 0 or 1")
		return
	}
	if windowOnly == "1" && fallbackCursor != nil {
		httpx.Error(c, http.StatusBadRequest, "window_only cannot be used with a likes cursor")
		return
	}
	ctx := c.Request.Context()
	page, err := h.service.List(ctx, users.ID(ctx), Query{
		AsOf: asOf, Offset: offset, Limit: limit,
		FallbackCursor: fallbackCursor, WindowOnly: windowOnly == "1",
	})
	if err != nil {
		httpx.ServerError(c, err)
		return
	}
	httpx.JSON(c, http.StatusOK, page)
}
