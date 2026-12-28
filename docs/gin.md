# 跟着一个请求学 Gin

先打开 [路由表](../internal/api/router.go)，找出 `GET /me` 和 `POST /posts` 各自所属的分组。两个分组的前缀都是空字符串，所以浏览器和压测脚本继续使用原来的 URL。区别在于请求要通过哪些中间件。

## 用 GET /me 看一次完整请求

1. [cmd/api/main.go](../cmd/api/main.go) 创建连接池、Redis 客户端、限流器和通知 Hub。它把这些依赖传给 `api.Config.Router`，把返回值交给 `http.Server`。Gin 负责公开 API 的路由与中间件，标准库继续管理连接超时和优雅关闭。健康检查、指标和 pprof 留在独立端口。
2. [metrics.Measure](../internal/platform/metrics/http.go) 开始计时，执行 `c.Next()`。在下游返回后，它读取状态码和路由模板。不同用户访问个人页共享同一个指标标签 `GET /users/{handle}`。
3. [IP 限流器](../internal/ratelimit/middleware.go) 先扣一次 IP 配额。超限直接返回 429。只有受信代理的转发地址参与 IP 判定。
4. [users.Auth](../internal/users/handler.go) 读取 Bearer token。验证成功后，把用户 ID 放入请求的标准 `context.Context`。缺少凭证返回 401，此时仍未消耗用户配额。
5. 用户限流器从请求上下文中读取 ID。放行后，[Handler.Me](../internal/users/handler.go) 通过 Service 和 Repository 用同一个上下文查询 PostgreSQL 主库，返回 id 和 handle。

试着比较 `GET /users/alice`。这条路由使用 `Maybe`，允许匿名访问。主动携带了无效凭证会得到 401。携带有效凭证则能看到自己是否关注 Alice。

## 用 POST /posts 检查写入边界

写入分组继承了登录分组。通过两层限流和鉴权后，`Reads.Wrote` 先标记近期写入者，再进入 [posts.Create](../internal/posts/handler.go)。帖子和分发任务保存在同一个事务里。[第二阶段](gorm.md)改用 GORM 管理这段事务。只有 Worker 处理任务后，已缓存的关注流才会收到这次推送。

[httpx.Error](../internal/platform/httpx/httpx.go) 调用 `c.Abort()` 来阻止后续处理器执行。调用方还需要 `return` 退出当前函数。可以在 [TestWriteGuards](../internal/api/router_test.go) 中观察这两个动作的意义。Alice 的配额用完后，她的发帖请求返回 429，数据库中只应出现 Bob 的帖子，Redis 也只应记录 Bob 的写入标记。

## 动手验证

测试需要本机端口 5432 和 6379 上的独立开发服务。[测试辅助代码](../internal/platform/testdb/testdb.go) 会清空 PostgreSQL 的 feed_test 表和 Redis 的 1 号库。先确认端口没有其他项目在用。无需导入大规模 seed 数据。

```bash
make init
set -a; source .env; set +a
docker compose up -d --wait postgres redis
GIN_MODE=test go test -race -p 1 -count=1 -v ./internal/api
make test
```

各包共享测试库，`-p 1` 让包按顺序运行。重点看下面几组测试。

| 测试 | 观察点 |
|---|---|
| TestPublicAPI | 受保护接口、可选鉴权、1 MiB 请求体限制、HEAD、405 与私有端口隔离 |
| TestIPLimitBeforeAuth | 一个 IP 只有一次配额时，连续两次匿名访问 /me 依次得到 401 和 429 |
| TestWriteGuards | 用户超限后写入和 Redis 标记都被拦住 |
| TestLiveThroughRouter | 使用真实 HTTP 连接验证 SSE 首帧、历史补发、实时事件和关闭 |
| TestPathCompatibility | 重复斜杠和点路径重定向，转义路径按原规则匹配 |

分层调用示例见[点赞请求](layers.md)。
