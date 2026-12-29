package auth

import (
	"net/http"
	"strings"
)

// AdminCookieName 是保护 Nginx 反代 /grafana 路径的 HttpOnly 管理会话 Cookie。
const AdminCookieName = "wisp_admin_token"

// AdminCookiePath 限定管理 Cookie 仅发送到反代后的 Grafana 子路径。
const AdminCookiePath = "/grafana"

func isSecureRequest(r *http.Request) bool {
	return r != nil && (r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https"))
}

// SetAdminCookie 下发仅限 /grafana 路径的 HttpOnly 管理员鉴权 Cookie。
func SetAdminCookie(w http.ResponseWriter, r *http.Request, token string, maxAge int) {
	if maxAge < 1 {
		maxAge = 60
	}
	http.SetCookie(w, &http.Cookie{
		Name:     AdminCookieName,
		Value:    token,
		Path:     AdminCookiePath,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   isSecureRequest(r),
		MaxAge:   maxAge,
	})
}

// ClearAdminCookie 清除 /grafana 路径的管理员鉴权 Cookie。
func ClearAdminCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     AdminCookieName,
		Value:    "",
		Path:     AdminCookiePath,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   isSecureRequest(r),
		MaxAge:   -1,
	})
}
