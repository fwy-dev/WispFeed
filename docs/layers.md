# 跟着一次点赞读懂三层调用

假设 Bob 连点两次同一条帖子上的赞。两次请求都返回 204，Alice 只收到一次通知，帖子也只加一赞。要理解这个结果，先看 [API 组装入口](../internal/api/router.go) 的三行代码。

```go
likeService := likes.NewService(likes.NewRepository(cfg.DB))
l := likes.NewHandler(likeService)
writes.POST("/posts/:id/like", l.Like)
```

启动时先创建 Repository，再把它交给 Service，最后创建 Handler。请求到来时按相反的顺序调用。每个模块把三层放在同一个目录里，方便从一项功能追到一条 SQL。

## 两个请求从哪里开始不同

1. [Handler.Like](../internal/likes/handler.go) 解析路径里的帖子 ID，从上下文取出当前用户 ID，把这两个数字和标准 `context.Context` 交给 Service。路径解析失败直接返回 404。
2. [Service.Like](../internal/likes/service.go) 要求 Repository 开一个事务，回调拿到的 `Writer` 只能做这个用例需要的几项写入。这里没有 Gin 上下文和 GORM 连接。
3. [writer.Add](../internal/likes/repository.go) 执行插入。帖子不存在会触发外键错误，Repository 将它映射成 `ErrNoPost`，最后由 Handler 返回 404。重复点赞会命中唯一约束，`ON CONFLICT DO NOTHING` 让第二次插入影响零行。
4. 回到 Service。第一次调用得到 `added=true`，继续写通知任务和 `+1` 增量。第二次得到 `added=false`，直接返回成功。任意一步报错，Repository 回滚整个事务。
5. [Worker](../cmd/worker/main.go) 独立消费任务，调用 [notify.Service.RunLike](../internal/notify/service.go) 保存通知，再尝试实时推送。另一个定时任务合并点赞增量。所以接口返回后，点赞状态和点赞总数可能短暂不同。

可以先读 [TestServiceLikeSideEffects](../internal/likes/service_test.go)，观察重复请求触发了哪些写操作。再读 [TestWritesRollBackOnEnqueueFailure](../internal/api/router_test.go)，看真实 PostgreSQL 在入队失败时能否回滚。

## 换一条调用链自己读

| 功能 | Handler 负责 | Service 负责 | Repository 负责 |
| --- | --- | --- | --- |
| 用户 | [令牌头和 HTTP 错误](../internal/users/handler.go) | [密码登录、JWT 验签、禁止自己关注自己、关注后清理时间线](../internal/users/service.go) | [账号查询、关注关系和粉丝计数](../internal/users/repository.go) |
| 帖子 | [解析 JSON](../internal/posts/handler.go) | [按 Unicode 字符数校验正文](../internal/posts/service.go) | [帖子与分发任务一起提交](../internal/posts/repository.go) |
| Feed | [解析游标](../internal/feed/handler.go) | [生成下一页游标](../internal/feed/service.go) | [选择读库、读取时间线和帖子详情](../internal/feed/repository.go) |
| 通知 | [已读请求与列表响应](../internal/notify/handler.go) | [未读上限、补发事件与推送失败处理](../internal/notify/service.go) | [保存通知、发布事件、更新已读位置](../internal/notify/repository.go) |

分页可以用一个例子验证。请求 `GET /feed?limit=2&cursor=9`，Repository 最多取 3 条。假设返回的 ID 是 8、6、1，[分页代码](../internal/pagination/pagination.go) 会返回 8 和 6，把 6 放到 `next_cursor`。下一页取小于 6 的记录，ID 为 1 的帖子仍然可见。

## 两种测试各能发现什么

先运行五个 Service 单测。它们用小型测试对象实现 Repository 接口，可以离线运行。

```bash
go test -count=1 -run '^TestService' ./internal/users ./internal/posts ./internal/feed ./internal/likes ./internal/notify
```

再用独立的开发库跑全量测试。集成测试会清空本机 PostgreSQL 的 `feed_test` 业务表和 Redis 的 1 号库。共享这些数据的包要串行执行。

```bash
make init
set -a; source .env; set +a
docker compose up -d --wait postgres redis
GIN_MODE=test GOFLAGS=-count=1 make test
```

建议动手做一次小实验。把 [帖子 Service](../internal/posts/service.go) 里的长度检查临时换成 `len(body)`，单独运行 `go test ./internal/posts -run TestServicePostLength`。观察为什么 280 个汉字会失败，再恢复原来的字符计数。这个实验只涉及业务规则，不用启动 HTTP 服务或连接数据库。
