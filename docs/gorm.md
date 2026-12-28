# 跟着一次发帖学 GORM

先看 [SaveWithFanOut](../internal/posts/repository.go)。假设 Alice 发帖成功，Bob 关注了 Alice，而且已经打开过自己的 Feed。哪些数据应该立刻写入，哪些可以交给 Worker？

## 先看一次写入

1. Gin 处理器从请求取出 `ctx`，通过 Service 传给 Repository。Repository 用 `db.WithContext(ctx).Transaction(...)` 开启事务。请求取消时，数据库操作也能感知取消。
2. `tx.Omit("Media").Create(post)` 写入帖子，附件会在[独立步骤](post-media.md)中关联。PostgreSQL 生成主键和创建时间，GORM 把结果填回 `post`。这里特意关闭了 GORM 对 `CreatedAt` 的自动赋值，继续使用数据库的 `now()`。
3. [jobs.Enqueue](../internal/jobs/jobs.go) 用同一个 `tx` 写入分发任务。两次写入都成功，回调返回 `nil`，事务提交后接口返回 201。任一步报错，事务回滚。
4. [Worker](../cmd/worker/main.go) 领取任务，调用 [timeline.Push](../internal/timeline/timeline.go)。普通账号的新帖子会进入已有的关注者时间线。大账号的帖子在读 Feed 时合并。

读完后试着回答一个问题。如果把第三步的 `tx` 换成外面的 `db`，当发帖事务回滚时，队列里会发生什么？对照 [TestEnqueueRollsBack](../internal/jobs/jobs_test.go) 看。反过来，[TestWritesRollBackOnEnqueueFailure](../internal/api/router_test.go) 用预先占用的任务主键制造冲突，验证入队失败后帖子和点赞都会回滚。

## 再看一次点赞

[writer.Add](../internal/likes/repository.go) 用 `OnConflict{DoNothing: true}` 处理重复请求。第二次点赞也可以成功返回 204，但 `RowsAffected` 为零，[Service.Like](../internal/likes/service.go) 会跳过通知和计数增量。取消点赞同样按实际删除的行数判断。

这里有一个容易踩的坑。GORM 会把 `LikeDelta` 推断成 `like_delta`，已有表叫 `like_deltas`。模型通过 `TableName()` 指向原表。表结构、索引和约束继续由 [版本化 SQL](../db/migrations) 管理，启动时不调用 `AutoMigrate`。

## 怎么选查询方式

| 场景 | 写法 | 要检查的结果 |
| --- | --- | --- |
| [按用户名查凭据](../internal/users/repository.go) | `Where(...).Take(&user)` | 未命中返回 `gorm.ErrRecordNotFound` |
| [查个人资料](../internal/users/repository.go) | `Raw(...).Scan(&profile)` | 先看 `Error`，再看 `RowsAffected` 是否为零 |
| [查 Feed 详情](../internal/feed/repository.go) | `Table`、`Joins`、`Where`、`Scan` | 空页仍返回空数组 |
| [并发领任务](../internal/jobs/jobs.go) | `Raw(...).Row().Scan(...)` | 保留 `FOR UPDATE SKIP LOCKED`，无任务时返回 `sql.ErrNoRows` |

[连接初始化](../internal/platform/postgres/postgres.go) 同时返回 GORM 句柄和它底层的 `*sql.DB`。后者用于健康检查、连接池指标和关闭连接。业务代码只使用 GORM。PostgreSQL 驱动和迁移工具仍会间接依赖 pgx，所以 `go.mod` 中仍能看到它。

[造数工具](../cmd/seed/main.go)只允许连接[隔离压测库](benchmark-environment.md)。测试无需造数。

## 动手验证

在独立开发环境中运行。测试会清空本机 PostgreSQL 的 `feed_test` 业务表和 Redis 的 1 号库。多个包共享这些数据，所以用 `-p 1` 串行测试。

```bash
make init
set -a; source .env; set +a
docker compose up -d --wait postgres redis
GIN_MODE=test go test -race -p 1 -count=1 -v ./internal/api ./internal/jobs ./internal/likes \
  -run 'TestWritesRollBackOnEnqueueFailure|TestEnqueueRollsBack|TestLikeTwice'
make test
```
