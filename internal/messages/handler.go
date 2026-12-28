package messages

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/fwy-dev/WispFeed/internal/live"
	"github.com/fwy-dev/WispFeed/internal/platform/httpx"
	"github.com/fwy-dev/WispFeed/internal/users"
	"github.com/gin-gonic/gin"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
)

type Handler struct {
	repo    Repository
	redis   *redis.Client
	dmSends *prometheus.CounterVec
}

func NewHandler(db *gorm.DB, rdb *redis.Client) *Handler {
	return &Handler{
		repo:  Repository{db},
		redis: rdb,
		dmSends: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "feed_dm_send_total",
			Help: "Direct message send outcomes (created, replay, restricted, conflict, invalid, error).",
		}, []string{"result"}),
	}
}

func (h *Handler) RegisterMetrics(reg prometheus.Registerer) {
	if reg == nil || h.dmSends == nil {
		return
	}
	_ = reg.Register(h.dmSends)
}

func (h *Handler) countDM(result string) {
	if h.dmSends != nil {
		h.dmSends.WithLabelValues(result).Inc()
	}
}

func (h *Handler) Inbox(c *gin.Context) {
	q, ok := httpx.Pagination(c, "a message")
	if !ok {
		return
	}
	ctx := c.Request.Context()
	rows, next, err := h.repo.conversations(ctx, users.ID(ctx), q)
	if err != nil {
		httpx.ServerError(c, err)
		return
	}
	httpx.JSON(c, 200, gin.H{"conversations": rows, "next_cursor": next})
}

func (h *Handler) Unread(c *gin.Context) {
	ctx := c.Request.Context()
	n, err := h.repo.unread(ctx, users.ID(ctx))
	if err != nil {
		httpx.ServerError(c, err)
		return
	}
	httpx.JSON(c, 200, gin.H{"unread": n})
}

func (h *Handler) target(c *gin.Context) (Peer, bool) {
	ctx := c.Request.Context()
	id, err := strconv.ParseInt(c.Param("peer"), 10, 64)
	if err != nil || id <= 0 || id == users.ID(ctx) {
		httpx.Error(c, 400, "invalid message recipient")
		return Peer{}, false
	}
	p, err := h.repo.peer(ctx, id)
	if err != nil {
		httpx.ServerError(c, err)
		return Peer{}, false
	}
	if p.ID == 0 {
		httpx.Error(c, 404, "no such user")
		return Peer{}, false
	}
	return p, true
}

func (h *Handler) Thread(c *gin.Context) {
	q, ok := httpx.Pagination(c, "a message")
	if !ok {
		return
	}
	peer, ok := h.target(c)
	if !ok {
		return
	}
	ctx := c.Request.Context()
	page, err := h.repo.thread(ctx, users.ID(ctx), peer, q)
	if err != nil {
		httpx.ServerError(c, err)
		return
	}
	httpx.JSON(c, 200, page)
}

var keyPattern = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)

func (h *Handler) Send(c *gin.Context) {
	var in struct {
		Body     string `json:"body"`
		ClientID string `json:"client_id"`
	}
	if httpx.Decode(c, &in) != nil || !keyPattern.MatchString(in.ClientID) || strings.TrimSpace(in.Body) == "" || strings.ContainsRune(in.Body, 0) || utf8.RuneCountInString(in.Body) > 1000 {
		h.countDM("invalid")
		httpx.Error(c, 400, "invalid direct message")
		return
	}
	peer, ok := h.target(c)
	if !ok {
		h.countDM("invalid")
		return
	}
	ctx := c.Request.Context()
	me := users.ID(ctx)
	msg, created, err := h.repo.send(ctx, me, peer.ID, strings.TrimSpace(in.Body), in.ClientID)
	if errors.Is(err, errRestricted) {
		h.countDM("restricted")
		httpx.Error(c, http.StatusForbidden, err.Error())
		return
	}
	if errors.Is(err, errConflict) {
		h.countDM("conflict")
		httpx.Error(c, 409, err.Error())
		return
	}
	if err != nil {
		h.countDM("error")
		httpx.ServerError(c, err)
		return
	}
	if created {
		h.countDM("created")
		h.signal(ctx, peer.ID, me, "dm")
		h.signal(ctx, me, peer.ID, "dm")
		httpx.JSON(c, http.StatusCreated, msg)
		return
	}
	h.countDM("replay")
	httpx.JSON(c, http.StatusOK, msg)
}

func (h *Handler) Read(c *gin.Context) {
	var in struct {
		UpTo int64 `json:"up_to"`
	}
	if httpx.Decode(c, &in) != nil || in.UpTo <= 0 {
		httpx.Error(c, 400, "invalid message marker")
		return
	}
	peer, ok := h.target(c)
	if !ok {
		return
	}
	ctx := c.Request.Context()
	me := users.ID(ctx)
	changed, err := h.repo.read(ctx, me, peer.ID, in.UpTo)
	if err != nil {
		httpx.ServerError(c, err)
		return
	}
	if changed {
		h.signal(ctx, me, peer.ID, "dm")
	}
	c.Status(http.StatusNoContent)
}

// PermissionChanged 在互关建立或解除后刷新双方会话，不产生新消息或未读通知。
func (h *Handler) PermissionChanged(ctx context.Context, a, b int64) {
	h.signal(ctx, a, b, "dm_permission")
	h.signal(ctx, b, a, "dm_permission")
}

// 事务已提交。实时通道仅发变更提示，既不广播正文，也不占用通知的 Last-Event-ID。
func (h *Handler) signal(parent context.Context, to, peer int64, kind string) {
	if h.redis == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), 100*time.Millisecond)
	defer cancel()
	data, _ := json.Marshal(gin.H{"peer_id": peer})
	_ = live.Publish(ctx, h.redis, to, live.Event{Kind: kind, Data: data})
}
