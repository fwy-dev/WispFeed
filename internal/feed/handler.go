package feed

import (
	"net/http"

	"github.com/fwy-dev/WispFeed/internal/platform/httpx"
	"github.com/fwy-dev/WispFeed/internal/users"
	"github.com/gin-gonic/gin"
)

type Handler struct{ service *Service }

func NewHandler(service *Service) *Handler { return &Handler{service: service} }

func (h *Handler) List(c *gin.Context) {
	q, ok := httpx.Pagination(c, "a post")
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
