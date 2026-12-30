// api 包组装公开路由，连接和后台任务由进程管理
package api

import (
	"context"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/fwy-dev/WispFeed/internal/admin"
	"github.com/fwy-dev/WispFeed/internal/auth"
	"github.com/fwy-dev/WispFeed/internal/comments"
	"github.com/fwy-dev/WispFeed/internal/feed"
	"github.com/fwy-dev/WispFeed/internal/hot"
	"github.com/fwy-dev/WispFeed/internal/likes"
	"github.com/fwy-dev/WispFeed/internal/live"
	"github.com/fwy-dev/WispFeed/internal/media"
	"github.com/fwy-dev/WispFeed/internal/messages"
	"github.com/fwy-dev/WispFeed/internal/notify"
	"github.com/fwy-dev/WispFeed/internal/platform/metrics"
	"github.com/fwy-dev/WispFeed/internal/platform/replica"
	"github.com/fwy-dev/WispFeed/internal/posts"
	"github.com/fwy-dev/WispFeed/internal/ratelimit"
	"github.com/fwy-dev/WispFeed/internal/timeline"
	"github.com/fwy-dev/WispFeed/internal/users"
	"github.com/gin-gonic/gin"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
)

// 公开接口依赖
type Config struct {
	Tokens                  *auth.Tokens
	DB                      *gorm.DB
	Storage                 media.Storage
	Redis                   *redis.Client
	Timelines               *timeline.Store
	EntityCache             *posts.EntityCache
	ProfileCache            *users.ProfileCache
	Reads                   *replica.Reads
	Hub                     *live.Hub
	PerIP, PerUser, PerAuth ratelimit.Allower
	PerGrafana              ratelimit.Allower
	Trusted                 ratelimit.Proxies
	Registry                *prometheus.Registry
	MinChunkSize            int
	PrometheusURL           string
	OpsURL                  string
	OpsToken                string
	GrafanaPath             string
}

// 为单个实例创建路由，取消上下文会关闭事件流
func (cfg Config) Router(ctx context.Context) http.Handler {
	entityCache := cfg.EntityCache
	if entityCache == nil {
		entityCache = posts.NewEntityCache(cfg.Redis)
	}
	entityCache.Subscribe(ctx)
	entityCache.RegisterMetrics(cfg.Registry)

	profileCache := cfg.ProfileCache
	if profileCache == nil {
		profileCache = users.NewProfileCache(cfg.Redis)
	}
	profileCache.Subscribe(ctx)
	profileCache.RegisterMetrics(cfg.Registry)

	if cfg.Timelines != nil {
		cfg.Timelines.RegisterMetrics(cfg.Registry)
	}

	dm := messages.NewHandler(cfg.DB, cfg.Redis)
	dm.RegisterMetrics(cfg.Registry)
	userService := users.NewService(users.NewRepository(cfg.DB, cfg.Reads), cfg.Timelines, cfg.Tokens).
		WithOnMutualChange(dm.PermissionChanged).
		WithStorage(cfg.Storage).
		WithInvalidator(entityCache.InvalidateUser).
		WithProfileCache(profileCache)
	mediaService := media.NewService(media.NewRepository(cfg.DB), cfg.Storage)
	if cfg.MinChunkSize > 0 {
		mediaService.WithMinChunkSize(cfg.MinChunkSize)
	}
	attachments := media.NewHandler(mediaService)
	hotStore := hot.NewStore(cfg.Redis)
	postService := posts.NewService(posts.NewCachedRepository(cfg.DB, cfg.Reads, entityCache)).
		WithOnChange(func(c context.Context, author, postID int64, deleted bool) {
			if deleted && cfg.Timelines != nil {
				cfg.Timelines.RemoveAuthorPost(c, author, postID)
			}
			if acc, err := userService.Me(c, author); err == nil && acc.Handle != "" {
				profileCache.Invalidate(c, acc.Handle)
			}
		})
	hotService := hot.NewService(hotStore, postService)
	commentService := comments.NewService(comments.NewRepository(cfg.DB, cfg.Reads)).
		WithHot(hotStore).
		WithInvalidator(entityCache.InvalidatePost)
	likeService := likes.NewService(likes.NewRepository(cfg.DB)).WithHot(hotStore)
	notificationService := notify.NewService(notify.NewRepository(cfg.DB, cfg.Redis))
	feedService := feed.NewService(feed.NewCachedRepository(cfg.Reads, cfg.Timelines, postService))

	u := users.NewHandler(userService)
	p := posts.NewHandler(postService)
	p.RegisterMetrics(cfg.Registry)
	ht := hot.NewHandler(hotService)
	cm := comments.NewHandler(commentService)
	l := likes.NewHandler(likeService)
	n := notify.NewHandler(notificationService)
	f := feed.NewHandler(feedService)
	lv := &live.Handler{Done: ctx.Done(), Hub: cfg.Hub, User: users.ID, Missed: notificationService.Since}

	r := gin.New()
	r.ForwardedByClientIP = false // 只有可信代理逻辑能解释转发地址
	r.RedirectTrailingSlash = false
	r.UseEscapedPath = true // 编码的斜杠属于用户名
	r.HandleMethodNotAllowed = true
	// metrics.Route 必须在 IP 限流之前执行，确保 429 限流请求归属到真实路由模板而非 other。
	// 大屏并发加载分片会触发大量鉴权子请求。独立限流，避免耗尽业务配额，仍逐次复核权限。
	ipLimit := ratelimit.Limit(cfg.PerIP, cfg.Trusted.ByIP)
	grafanaLimit := ipLimit
	if cfg.PerGrafana != nil {
		grafanaLimit = ratelimit.Limit(cfg.PerGrafana, cfg.Trusted.ByIP)
	}
	r.Use(metrics.NewHTTP(cfg.Registry).Measure, metrics.Route, func(c *gin.Context) {
		if c.FullPath() == "/admin/auth-check" {
			grafanaLimit(c)
			return
		}
		ipLimit(c)
	}, redirectCleanPath)
	r.NoRoute(func(c *gin.Context) { http.NotFound(c.Writer, c.Request) })
	r.NoMethod(methodNotAllowed)

	// 凭据和会话端点按来源 IP 单独限流。
	accounts := r.Group("", ratelimit.Limit(cfg.PerAuth, cfg.Trusted.ByIP))
	accounts.POST("/users", u.Create)
	accounts.POST("/login", u.Login)
	accounts.POST("/admin/login", u.AdminLogin)
	accounts.POST("/refresh", u.Refresh)
	accounts.POST("/logout", u.Logout)
	get(r, "/avatars/:user/:file", u.ShowAvatar)
	get(r, "/media/:id", attachments.Show(media.Original))
	get(r, "/media/:id/cover", attachments.Show(media.Cover))
	get(r, "/media/:id/playback", attachments.Show(media.Playback))
	// 支持游客浏览；携带有效 JWT 时返回个性化字段（点赞、关注状态与推荐过滤）。
	soft := r.Group("", u.SoftJWTAuth)
	get(soft, "/explore", p.Explore)
	get(soft, "/explore/likes", p.Likes)
	get(soft, "/explore/hot", ht.List)
	get(soft, "/explore/videos", p.Videos)
	get(soft, "/posts/:id", p.Show)
	get(soft, "/posts/:id/comments", cm.List)
	get(soft, "/comments/:id/replies", cm.Replies)
	get(soft, "/suggestions", u.Suggest)
	get(soft, "/users/:handle", u.Show)
	get(soft, "/users/:handle/posts", p.List)
	get(soft, "/users/:handle/following", u.Following)
	get(soft, "/users/:handle/followers", u.Followers)

	byUser := func(r *http.Request) string { return strconv.FormatInt(users.ID(r.Context()), 10) }
	signed := r.Group("", u.Auth, ratelimit.Limit(cfg.PerUser, byUser))
	signed.POST("/logout/all", u.LogoutAll)
	moderation := admin.New(cfg.DB, userService, postService, commentService).WithOps(admin.OpsConfig{
		Tokens:        cfg.Tokens,
		PrometheusURL: cfg.PrometheusURL,
		OpsURL:        cfg.OpsURL,
		OpsToken:      cfg.OpsToken,
		GrafanaPath:   cfg.GrafanaPath,
	})
	// Nginx auth_request 内部鉴权端点与登出清 Cookie 端点（内部自行核验令牌与主库管理员身份）。
	get(r, "/admin/auth-check", moderation.AuthCheck)
	r.DELETE("/admin/session-cookie", moderation.ClearSessionCookie)
	management := signed.Group("/admin", moderation.RequireAdmin)
	management.POST("/session-cookie", moderation.SetSessionCookie)
	get(management, "/ops/monitoring", moderation.Monitoring)
	get(management, "/ops/status", moderation.ProxyOps)
	get(management, "/ops/bench/scenarios", moderation.ProxyOps)
	get(management, "/ops/bench/reports", moderation.ProxyOps)
	get(management, "/ops/bench/reports/:id", moderation.ProxyOps)
	management.POST("/ops/seed/estimate", moderation.ProxyOps)
	management.POST("/ops/seed/run", moderation.ProxyOps)
	management.POST("/ops/bench/run", moderation.ProxyOps)
	management.POST("/ops/tasks/cancel", moderation.ProxyOps)
	get(management, "/posts", p.Explore)
	get(management, "/comments", moderation.Comments)
	get(management, "/users", moderation.Users)
	management.DELETE("/posts/:id", moderation.DeletePost)
	management.DELETE("/comments/:id", moderation.DeleteComment)
	management.PUT("/users/:id/ban", moderation.Ban)
	management.DELETE("/users/:id/ban", moderation.Unban)

	// 普通读取继续本地验签。封禁提交后，旧令牌不能继续写入或发送私信。
	signed.Use(moderation.CheckWrites)
	get(signed, "/me", u.Me)
	get(signed, "/me/likes", p.Liked)
	// 浏览记录写入 Redis，账号状态检查不会触发主库读写粘滞。
	seen := &feed.Seen{DB: cfg.DB, Redis: cfg.Redis}
	get(signed, "/me/seen", seen.List)
	signed.POST("/me/seen", seen.Record)
	get(signed, "/uploads/:id", attachments.ChunkUploadStatus)
	get(signed, "/feed", f.List)
	get(signed, "/notifications", n.List)
	get(signed, "/notifications/unread", n.Unread)
	get(signed, "/live", lv.Stream)
	inbox := signed.Group("/messages", func(c *gin.Context) {
		c.Header("Cache-Control", "private, no-store")
		c.Next()
	})
	get(inbox, "", dm.Inbox)
	get(inbox, "/unread", dm.Unread)
	get(inbox, "/:peer", dm.Thread)
	inbox.POST("/:peer", dm.Send)
	inbox.PUT("/:peer/read", dm.Read)

	// 写入前做标记，确保后续读取走主库
	writes := signed.Group("", func(c *gin.Context) {
		ctx := c.Request.Context()
		cfg.Reads.Wrote(ctx, users.ID(ctx))
		c.Next()
	})
	writes.PATCH("/me", u.UpdateMe)
	writes.POST("/me/password", u.ChangePassword)
	writes.POST("/me/avatar", u.UploadAvatar)
	writes.DELETE("/me/avatar", u.RemoveAvatar)
	writes.POST("/users/:handle/follow", u.Follow)
	writes.DELETE("/users/:handle/follow", u.Unfollow)
	writes.POST("/media/upload", attachments.Upload)
	writes.POST("/uploads/init", attachments.InitChunkUpload)
	writes.PUT("/uploads/:id/parts/:part", attachments.UploadChunk)
	writes.POST("/uploads/:id/complete", attachments.CompleteChunkUpload)
	writes.DELETE("/uploads/:id", attachments.AbortChunkUpload)
	writes.POST("/posts", p.Create)
	writes.DELETE("/posts/:id", p.Delete)
	writes.POST("/posts/:id/comments", cm.Create)
	writes.DELETE("/comments/:id", cm.Delete)
	writes.DELETE("/media/:id", attachments.Discard)
	writes.POST("/posts/:id/like", l.Like)
	writes.DELETE("/posts/:id/like", l.Unlike)
	writes.POST("/notifications/read", n.Read)
	writes.PUT("/notifications/:id/read", n.ReadOne)
	return normalizePath(r)
}

// 为每个 GET 路由同时注册 HEAD
func get(group gin.IRoutes, path string, handlers ...gin.HandlerFunc) {
	group.GET(path, handlers...)
	group.HEAD(path, handlers...)
}

func methodNotAllowed(c *gin.Context) {
	// 按字母顺序返回允许的方法
	methods := strings.Split(c.Writer.Header().Get("Allow"), ", ")
	slices.Sort(methods)
	c.Header("Allow", strings.Join(methods, ", "))
	http.Error(c.Writer, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
}
