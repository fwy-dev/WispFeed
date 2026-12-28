package media

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/fwy-dev/WispFeed/internal/platform/httpx"
	"github.com/fwy-dev/WispFeed/internal/users"
	"github.com/gin-gonic/gin"
)

func respondChunkError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, ErrInvalidUploadReq), errors.Is(err, ErrInvalidChunkSize),
		errors.Is(err, ErrChecksumMismatch), errors.Is(err, ErrFileChecksumMismatch),
		errors.Is(err, ErrMissingChunks):
		httpx.Error(c, http.StatusBadRequest, err.Error())
	case errors.Is(err, ErrInvalid):
		httpx.Error(c, http.StatusUnsupportedMediaType, err.Error())
	case errors.Is(err, ErrTooLarge):
		httpx.Error(c, http.StatusRequestEntityTooLarge, err.Error())
	case errors.Is(err, ErrUploadNotFound):
		httpx.Error(c, http.StatusNotFound, err.Error())
	case errors.Is(err, ErrUploadExpired):
		httpx.Error(c, http.StatusGone, err.Error())
	case errors.Is(err, ErrUnavailable):
		slog.ErrorContext(c.Request.Context(), "chunk upload unavailable", "error", err)
		httpx.Error(c, http.StatusServiceUnavailable, ErrUnavailable.Error())
	default:
		httpx.ServerError(c, err)
	}
}

func (h *Handler) InitChunkUpload(c *gin.Context) {
	var in InitChunkRequest
	if err := httpx.Decode(c, &in); err != nil {
		httpx.Error(c, http.StatusBadRequest, ErrInvalidUploadReq.Error())
		return
	}
	ctx := c.Request.Context()
	session, err := h.service.InitChunkUpload(ctx, users.ID(ctx), in)
	if err != nil {
		respondChunkError(c, err)
		return
	}
	status := http.StatusCreated
	if session.Resumed {
		status = http.StatusOK
	}
	httpx.JSON(c, status, session)
}

func (h *Handler) ChunkUploadStatus(c *gin.Context) {
	ctx := c.Request.Context()
	session, err := h.service.ChunkUploadStatus(ctx, users.ID(ctx), c.Param("id"))
	if err != nil {
		respondChunkError(c, err)
		return
	}
	httpx.JSON(c, http.StatusOK, session)
}

func (h *Handler) UploadChunk(c *gin.Context) {
	partNum, err := strconv.Atoi(c.Param("part"))
	if err != nil || partNum < 1 {
		httpx.Error(c, http.StatusBadRequest, ErrInvalidUploadReq.Error())
		return
	}
	r := c.Request
	deadline := time.Now().Add(2 * time.Minute)
	rc := http.NewResponseController(c.Writer)
	_ = rc.SetReadDeadline(deadline)
	_ = rc.SetWriteDeadline(deadline.Add(10 * time.Second))
	ctx, cancel := context.WithDeadline(r.Context(), deadline)
	defer cancel()

	r.Body = http.MaxBytesReader(c.Writer, r.Body, MaxChunkSize+1024)
	result, err := h.service.UploadChunk(ctx, users.ID(ctx), c.Param("id"), partNum, c.GetHeader("X-Chunk-SHA256"), r.Body)
	if err != nil {
		var large *http.MaxBytesError
		if errors.As(err, &large) {
			httpx.Error(c, http.StatusRequestEntityTooLarge, ErrTooLarge.Error())
			return
		}
		respondChunkError(c, err)
		return
	}
	httpx.JSON(c, http.StatusOK, result)
}

func (h *Handler) CompleteChunkUpload(c *gin.Context) {
	deadline := time.Now().Add(3 * time.Minute)
	rc := http.NewResponseController(c.Writer)
	_ = rc.SetWriteDeadline(deadline)
	ctx, cancel := context.WithDeadline(c.Request.Context(), deadline)
	defer cancel()

	result, err := h.service.CompleteChunkUpload(ctx, users.ID(ctx), c.Param("id"))
	if err != nil {
		respondChunkError(c, err)
		return
	}
	httpx.JSON(c, http.StatusCreated, result)
}

func (h *Handler) AbortChunkUpload(c *gin.Context) {
	ctx := c.Request.Context()
	if err := h.service.AbortChunkUpload(ctx, users.ID(ctx), c.Param("id")); err != nil {
		respondChunkError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}
