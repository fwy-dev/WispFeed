# WispFeed

WispFeed 是一个支持图文、短视频和实时互动的社交信息流应用。你可以浏览推荐、关注作者、分片上传视频，也可以通过用户名找到好友并发起私信。

后端使用 Go、Gin、GORM、PostgreSQL 和 Redis。API 负责请求和事务，Worker 负责内容分发、通知、视频处理与清理。前端采用 React、TypeScript、TanStack Query 和 Tailwind CSS，Nginx 提供静态页面和同源 API 代理。

## 快速开始

推荐在 [Ubuntu 24.04 LTS](docs/ubuntu-24.04.md) 上运行。需要 Go 1.26.5 或更高版本、Node.js 22.12+、npm、Docker Engine 与 Compose 插件、GNU Make、Bash、flock、curl 和 OpenSSL。

```bash
git clone https://github.com/fwy-dev/WispFeed.git
cd WispFeed
make demo
make ps
```

打开 [WispFeed](http://127.0.0.1:8088)。首次启动会构建前端、后端和 MinIO 镜像。新库默认没有内容。注册一个账号发布动态，换一个浏览器会话关注它，即可比较「首页」和「关注」。[三账号演示](docs/demo.md)可以验证作者跨过粉丝阈值时的分发切换。

| 命令 | 用途 |
|---|---|
| `make init` | 准备本地凭据。启动命令会自动执行，已有值保留 |
| `make demo` | 启动单 API、Worker、主从数据库、Redis、MinIO 和 Nginx。Worker 直接消费数据库任务，粉丝阈值为 2 |
| `make up` | 启动两个 API 实例，另启 RabbitMQ、Prometheus 和 Grafana。默认粉丝阈值为 1000 |
| `make down` | 停止服务并保留命名卷。切换模式前先执行 |
| `make web-dev` | 在已安装前端依赖的环境中启动 Vite 开发服务器 |

所有宿主机端口仅绑定回环地址。本地环境允许注册和上传，请勿直接暴露到公网。数据库、复制账号、消息队列和 Grafana 的密码保存在 `.env`，JWT 和对象存储凭据分别保存在 `.env.jwt`、`.env.minio`。不要将这些文件上传或打包。更换机器时请一起备份凭据与数据卷。

## 设计与实现

| 场景 | 处理方式 |
|---|---|
| 作者粉丝数跨过阈值 | [普通账号写时分发，热门作者读时合并](docs/architecture.md)，降回普通作者时使相关时间线失效 |
| 热门作者缓存同时过期 | [批量读取、限制每次重建量和 SQL 回退](docs/cache.md)，可运行[召回对照实验](docs/benchmarks.md) |
| 视频上传中断 | [分片校验与断点续传](docs/chunk-upload.md)，MinIO 私有桶保存文件，Worker 用 [FFmpeg 提取封面](docs/video.md) |
| 发布响应丢失 | [请求编号与数据库唯一约束](docs/demo.md)保证同一请求重试不会重复发帖 |
| 消息队列暂时不可用 | [事务任务表与本地消费](docs/mq-reliability.md)，结合幂等处理、重试和死信队列 |
| 同一内容反复出现 | [混合推荐、已读去重、作者打散](docs/recommendation.md)，支持[点赞榜和热榜](docs/ranking.md) |
| 陌生人私信 | [未互关注时每个方向限发一条](docs/messages.md)，互关后实时更新权限 |

## 代码导览

- [GitHub Actions 自动测试与 ECS 发布](docs/deployment.md)
- [管理员授权、删帖与封禁、访客日志和端口](docs/admin.md)
- 请求与数据层　[路由](internal/api/router.go) · [Gin](docs/gin.md) · [GORM](docs/gorm.md) · [业务分层](docs/layers.md) · [数据库迁移](db/migrations)
- 账号与会话　[密码](docs/auth.md) · [JWT](docs/jwt.md) · [刷新与撤销](docs/sessions.md) · [游客访问](docs/soft-auth.md) · [前端鉴权](docs/web-auth.md) · [个人资料](docs/profile.md)
- 媒体与互动　[附件模型](docs/post-media.md) · [上传](docs/media-upload.md) · [发布](docs/media-posts.md) · [生命周期](docs/media-lifecycle.md) · [前端展示](docs/media-web.md) · [视频流](docs/shorts.md) · [评论](docs/comments.md) · [通知](docs/notifications.md)
- 接口验证　[请求示例](requests/feed.http) · [三账号演示请求](requests/demo.http)

## 测试

提交前可在仓库根目录检查代码格式和静态错误。前端需先在 `web` 目录执行 `npm ci`。若 `gofmt -l` 列出文件，对这些文件运行 `gofmt -w`。前端可用 `npm run format` 统一格式。

```bash
gofmt -l cmd db internal
go vet ./...
npm --prefix web run format:check
npm --prefix web run lint
```

先运行 `make demo`。后端测试会清空专用数据库 `feed_test` 和 Redis 1 号库，请使用独立开发实例。视频集成测试需要宿主机安装 FFmpeg。真实消息投递测试见[临时队列验证](docs/mq-reliability.md)。

```bash
make test
make test-minio
cd web
npm test -- --run
npm run build
```

## 隔离压测

[管理与运维台](docs/admin.md)提供系统监控、Seed 造数和 k6 压测三个独立页面。执行操作需要单独接入隔离环境，默认禁用。

```bash
make bench-up
make bench-check
make bench-smoke
make bench-report
make bench-down
```

以上命令使用独立的 `feed_bench` 环境，无需重置数据库。生成数据前请阅读[隔离与重置保护](docs/benchmark-environment.md)、[中文数据集](docs/seed.md)、[k6 业务场景](docs/k6-scenarios.md)和[指标与监控](docs/monitoring.md)。

## 许可

[MIT](LICENSE)
