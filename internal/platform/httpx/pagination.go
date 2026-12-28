package httpx

import (
	"net/http"
	"strconv"

	"github.com/fwy-dev/WispFeed/internal/pagination"
	"github.com/gin-gonic/gin"
)

// 统一解析列表的分页参数
func Pagination(c *gin.Context, resource string) (pagination.Query, bool) {
	var q pagination.Query
	q.Limit, _ = strconv.Atoi(c.Query("limit"))
	if raw := c.Query("cursor"); raw != "" {
		id, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || id < 1 {
			Error(c, http.StatusBadRequest, "cursor must be "+resource+" id")
			return q, false
		}
		q.Cursor = id
	}
	return q, true
}
