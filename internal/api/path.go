package api

import (
	"context"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
)

type redirectKey struct{}

// Gin 先匹配路由。按规范路径记录指标，但重定向时不执行业务处理
func normalizePath(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		if r.URL.RawPath != "" || strings.Contains(p, "//") || strings.Contains(p, "/.") {
			clean := r.URL.JoinPath()
			if clean.EscapedPath() != r.URL.EscapedPath() {
				r = r.WithContext(context.WithValue(r.Context(), redirectKey{}, clean.RequestURI()))
			}
			// 解码静态路由片段，保留片段内的编码斜杠
			if !strings.Contains(strings.ToLower(clean.RawPath), "%2f") {
				clean.RawPath = ""
			}
			r.URL = clean
		}
		next.ServeHTTP(w, r)
	})
}

// 在 IP 限流后、鉴权前规范路径
func redirectCleanPath(c *gin.Context) {
	if target, ok := c.Request.Context().Value(redirectKey{}).(string); ok {
		c.Writer.Header().Del("Allow")
		c.Abort()
		c.Redirect(http.StatusTemporaryRedirect, target)
		return
	}
	c.Next()
}
