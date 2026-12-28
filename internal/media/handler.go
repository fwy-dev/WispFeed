package media

import (
	"context"
	"errors"
	"log/slog"
	"mime/multipart"
	"net/http"
	"strconv"
	"time"

	"github.com/fwy-dev/WispFeed/internal/platform/httpx"
	"github.com/fwy-dev/WispFeed/internal/users"
	"github.com/gin-gonic/gin"
)

type Handler struct{ service *Service }

func NewHandler(service *Service) *Handler { return &Handler{service: service} }

// 为表单头预留空间，仅延长上传请求的期限
const maxRequest = VideoLimit + (1 << 20)

func (h *Handler) Upload(c *gin.Context) {
	if c.ContentType() != "multipart/form-data" {
		httpx.Error(c, http.StatusBadRequest, "expected multipart/form-data with one file")
		return
	}
	r := c.Request
	deadline := time.Now().Add(5 * time.Minute)
	rc := http.NewResponseController(c.Writer)
	_ = rc.SetReadDeadline(deadline)
	_ = rc.SetWriteDeadline(deadline.Add(10 * time.Second))
	ctx, cancel := context.WithDeadline(r.Context(), deadline)
	defer cancel()

	r.Body = http.MaxBytesReader(c.Writer, r.Body, maxRequest)
	// 超过 1 MiB 的文件写入临时目录
	if err := r.ParseMultipartForm(1 << 20); err != nil {
		var large *http.MaxBytesError
		if errors.As(err, &large) || errors.Is(err, multipart.ErrMessageTooLarge) {
			httpx.Error(c, http.StatusRequestEntityTooLarge, ErrTooLarge.Error())
		} else {
			httpx.Error(c, http.StatusBadRequest, "expected multipart/form-data with one file")
		}
		return
	}
	defer r.MultipartForm.RemoveAll()
	files := r.MultipartForm.File["file"]
	if len(files) != 1 || len(r.MultipartForm.File) != 1 || len(r.MultipartForm.Value) != 0 {
		httpx.Error(c, http.StatusBadRequest, "send one file in the file field")
		return
	}
	file, err := files[0].Open()
	if err != nil {
		httpx.ServerError(c, err)
		return
	}
	defer file.Close()
	result, err := h.service.Upload(ctx, users.ID(ctx), file, files[0].Size)
	switch {
	case err == nil:
		httpx.JSON(c, http.StatusCreated, result)
	case errors.Is(err, ErrInvalid):
		httpx.Error(c, http.StatusUnsupportedMediaType, ErrInvalid.Error())
	case errors.Is(err, ErrTooLarge):
		httpx.Error(c, http.StatusRequestEntityTooLarge, ErrTooLarge.Error())
	case errors.Is(err, ErrUnavailable):
		slog.ErrorContext(ctx, "upload failed", "error", err)
		httpx.Error(c, http.StatusServiceUnavailable, ErrUnavailable.Error())
	default:
		httpx.ServerError(c, err)
	}
}

// 通过接口读取已发布的附件，桶保持私有
func (h *Handler) Show(variant Variant) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, err := strconv.ParseInt(c.Param("id"), 10, 64)
		if err != nil || id < 1 {
			httpx.Error(c, http.StatusNotFound, ErrNotFound.Error())
			return
		}
		ctx := c.Request.Context()
		file, ext, err := h.service.Open(ctx, id, variant)
		switch {
		case errors.Is(err, ErrNotFound):
			httpx.Error(c, http.StatusNotFound, ErrNotFound.Error())
			return
		case errors.Is(err, ErrUnavailable):
			slog.ErrorContext(ctx, "media read failed", "media_id", id, "error", err)
			httpx.Error(c, http.StatusServiceUnavailable, ErrUnavailable.Error())
			return
		case err != nil:
			httpx.ServerError(c, err)
			return
		}
		defer file.Close()
		// 大视频传输可能超过默认的十秒响应期限
		_ = http.NewResponseController(c.Writer).SetWriteDeadline(time.Now().Add(5 * time.Minute))
		c.Header("X-Content-Type-Options", "nosniff")
		http.ServeContent(c.Writer, c.Request, "media"+ext, time.Time{}, file)
	}
}

// 只允许上传者撤销未绑定到帖子的附件。
func (h *Handler) Discard(c *gin.Context) {
	ctx := c.Request.Context()
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id < 1 {
		httpx.Error(c, http.StatusNotFound, ErrNotFound.Error())
		return
	}
	err = h.service.Discard(ctx, users.ID(ctx), id)
	if errors.Is(err, ErrNotFound) {
		httpx.Error(c, http.StatusNotFound, err.Error())
		return
	}
	if err != nil {
		httpx.ServerError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}
