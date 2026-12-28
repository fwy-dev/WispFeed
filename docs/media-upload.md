# 4.2 通过 MinIO 上传图片和视频

调用 `POST /media/upload` 上传文件。上传成功会拿到一个可以绑定到帖子的 `media_id`。即使没有文字，也能先上传图片或视频。拿到 ID 后，按 [4.3](media-posts.md) 的方法发布帖子，在 Feed 和个人主页接口查询附件。

## 在 Linux 启动

[MinIO 社区版仓库](https://github.com/minio/minio)已经归档。这个本地学习环境使用[固定的官方源码版本](https://github.com/minio/minio/tree/7aac2a2c5b7c882e68c1ce017d8256be2feea27f)，通过 Go 编译并构建 Docker 镜像。首次构建要下载依赖，可能需要几分钟。运行环境需要 Go、Make、OpenSSL、Docker Compose 和 curl。

```bash
# 在 WispFeed 仓库根目录执行
make minio
docker compose up -d --wait postgres redis
make run
```

也可以用 `make up` 启动完整 Compose 环境。单独启动 MinIO 用 `make minio`，停用它用 `docker compose stop minio`。容器重启或执行 `make down` 都保留命名卷 `miniodata`。请勿用 `docker compose down -v` 停止需要保留数据的环境。

| 位置 | 用途 |
| --- | --- |
| http://127.0.0.1:9000 | MinIO 对象存储 API，容器间使用 `http://minio:9000` |
| http://127.0.0.1:9001 | MinIO 管理控制台 |
| `.env.minio` | 首次构建生成的本机账号与随机密码，已加入 Git 忽略列表 |
| `feed-media` | 默认私有桶，第一次上传时自动创建 |

本地 API 和 MinIO 共用本机凭据，端口仅绑定回环地址。这个配置用于本机开发。凭据不要发送到浏览器客户端。手动启动 API 二进制时需要设置 `MINIO_ENDPOINT`、`MINIO_ROOT_USER`、`MINIO_ROOT_PASSWORD`，可用 `MINIO_BUCKET` 覆盖桶名。未配置存储时，文字功能仍可用，有效的上传请求返回 503。

## 验证一次上传

在另一个终端操作。下面使用 `make run` 监听的 8081 端口。完整 Compose 环境可换成 8080，Web 代理走 8088 的 `/api/media/upload`。

```bash
base=http://127.0.0.1:8081
token=$(curl -fsS "$base/users" -H 'Content-Type: application/json' \
  -d "{\"handle\":\"demo$(date +%s)\",\"password\":\"$(openssl rand -hex 16)\"}" | python3 -c 'import json,sys; print(json.load(sys.stdin)["token"])')
curl -fsS "$base/media/upload" -H "Authorization: Bearer $token" -F 'file=@/path/to/photo.jpg'
curl -fsS "$base/media/upload" -H "Authorization: Bearer $token" -F 'file=@/path/to/clip.mp4'
```

用真实路径替换示例文件名。一次请求只传一个 `file`，成功返回 HTTP 201。客户端保存 `media_id`，对象路径不会出现在响应中。

```json
{"media_id":1,"media_type":"image","size_bytes":195,"status":"ready"}
```

| 文件 | 上限 | 校验方式 |
| --- | --- | --- |
| JPEG、PNG、GIF | 10 MiB | 检查文件头和图片尺寸信息 |
| MP4 | 100 MiB | 检查容器、视频轨道和媒体数据区 |

[Handler](../internal/media/handler.go) 检查登录后的 multipart 请求，超过 1 MiB 的文件暂存到临时目录。Nginx 和 API 将整个请求限制在 101 MiB。[格式检查](../internal/media/inspect.go) 读取实际内容，忽略客户端文件名和声明的类型。这些检查不进行逐帧解码、转码、病毒扫描或封面生成。格式错误返回 415，文件过大返回 413，表单错误返回 400，未登录返回 401。

## 数据库和对象存储如何配合

1. [Service](../internal/media/service.go) 生成随机对象键，在 PostgreSQL 建立 `pending` 记录，上传者来自登录上下文，`post_id` 为 NULL。
2. [存储客户端](../internal/platform/objectstore/minio.go) 将内容写入私有桶，网络传输期间不占用数据库事务。
3. [Repository](../internal/media/repository.go) 只允许未绑定的 `pending` 记录变为 `ready` 或 `failed`。只有 `ready` 才能参与[帖子发布](post-media.md)。视频就绪时会同时写入[封面和起播优化任务](video.md)。
4. 失败时，服务先确认记录已标为 `failed` 再尝试删除对象。如果数据库写入结果不确定，会保留对象并记录日志，避免误删有效文件。进程崩溃留下的记录和长期未发布的附件由[后台清理](media-lifecycle.md)。

```bash
make test-minio
GIN_MODE=test GOFLAGS=-count=1 make test
```

第一条命令在独立的临时桶中验证真实文件读写和私有策略，然后清理测试桶。第二条命令运行全量回归，需独立的 PostgreSQL 和 Redis 测试环境，会清空 `feed_test` 业务表和 Redis 1 号库。真实 MinIO 测试默认单独运行。
