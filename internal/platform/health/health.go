// health 包分别检查进程存活和服务就绪状态
package health

import (
	"context"
	"fmt"
	"net/http"
	"sync/atomic"
	"time"
)

// 检查一项必要依赖
type Check func(ctx context.Context) error

// 维护本进程的健康状态
type Health struct {
	checks  []Check
	leaving atomic.Bool
}

func New(checks ...Check) *Health {
	return &Health{checks: checks}
}

// 注册存活和就绪检查
func (h *Health) Routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /healthz", h.Live)
	mux.HandleFunc("GET /readyz", h.Ready)
}

// 存活检查不访问外部依赖
func (h *Health) Live(w http.ResponseWriter, r *http.Request) {
	fmt.Fprintln(w, "ok")
}

// 判断当前能否处理业务请求
func (h *Health) Ready(w http.ResponseWriter, r *http.Request) {
	if h.leaving.Load() {
		http.Error(w, "shutting down", http.StatusServiceUnavailable)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Second)
	defer cancel()
	for _, check := range h.checks {
		if err := check(ctx); err != nil {
			http.Error(w, err.Error(), http.StatusServiceUnavailable)
			return
		}
	}
	fmt.Fprintln(w, "ready")
}

// 开始关闭时立即停止报告就绪
func (h *Health) Leave() {
	h.leaving.Store(true)
}

// 向本机管理端口发送就绪探测
func Probe(addr string) error {
	client := http.Client{Timeout: 2 * time.Second}
	res, err := client.Get("http://localhost" + addr + "/readyz")
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("not ready: %s", res.Status)
	}
	return nil
}
