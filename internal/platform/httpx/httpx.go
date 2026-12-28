// httpx 包统一接口的 JSON 读写和错误处理
package httpx

import (
	"encoding/json"
	"log/slog"
	"net/http"

	"github.com/gin-gonic/gin"
)

// 保持 JSON 内容类型和末尾换行
func JSON(c *gin.Context, status int, v any) {
	c.Header("Content-Type", "application/json")
	c.Status(status)
	json.NewEncoder(c.Writer).Encode(v)
}

// 中止 Gin 处理链，调用者仍需显式返回
func Error(c *gin.Context, status int, msg string) {
	c.Abort()
	JSON(c, status, gin.H{"error": msg})
}

// 记录内部错误，向客户端返回通用错误
func ServerError(c *gin.Context, err error) {
	r := c.Request
	slog.ErrorContext(r.Context(), "request failed", "method", r.Method, "path", r.URL.Path, "error", err)
	Error(c, http.StatusInternalServerError, "internal error")
}

// 限制请求体为 1 MiB，允许省略 JSON 内容类型
func Decode(c *gin.Context, v any) error {
	return json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20)).Decode(v)
}
