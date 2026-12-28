# 4.3 发布媒体帖与查询 Feed

先通过 [4.2 上传接口](media-upload.md) 拿到自己的 `media_id`，再向 `POST /posts` 提交有序的 `media_ids` 数组。一次发布只生成一条帖子和一条分发任务，点赞和通知仍然关联帖子。

| 要发布的内容 | JSON 请求体 |
| --- | --- |
| 纯文字 | `{"body":"海边散步"}` |
| 只有一张图或一段视频 | `{"media_ids":[12]}` |
| 先视频后图片，无文字 | `{"media_ids":[18,12]}` |
| 带正文的多媒体帖 | `{"body":"今天的海边","media_ids":[18,12]}` |

ID 是示例，每份附件只能发布一次。没有附件时必须有非空白正文，正文最多 280 个字符。新建时，重复、非正数、未知、他人所有、尚未就绪或已被使用的附件都返回 400。整组绑定失败时，未使用的有效附件还可以重新提交。

## 发布重试

纯文字、纯媒体和混合帖都可以带 `client_request_id`。同一账号每份草稿使用一个编号，1～64 位 ASCII 字母、数字、下划线或短横线。未提供或为 `null` 时兼容旧客户端，每次尝试独立发布。空字符串或格式错误返回 400。编号只在帖子存在期间有效，删帖会释放编号。

```json
{"body":"社团演出","media_ids":[18,12],"client_request_id":"draft-20261228-a"}
```

| 同一账号重复提交有效请求 | HTTP 结果 |
|---|---|
| 首次成功 | 201，返回新帖子 |
| 同一编号、原样正文和相同顺序的附件 ID | 200，返回同一帖子 ID、创建时间及当前附件信息。异步生成封面或播放版后，媒体地址可能更新 |
| 同一编号改正文、替换附件或调整顺序 | 409，保留原帖且不会绑定其他附件 |
| 前一次事务回滚后使用原编号重试 | 可以重新创建，成功返回 201 |

[迁移 0022](../db/migrations/0022_post_idempotency.up.sql) 只为非空编号建立 `(user_id, client_request_id)` 唯一索引。作者从登录身份取得。两个并发请求在插入时由数据库判定谁新建。冲突方在同一事务内用新语句读取原帖并按 `position` 核对附件，跳过新发帖的副作用。这个保证只覆盖帖子、附件绑定和分发任务创建，Worker 重投仍需独立去重。

[集成测试](../internal/api/post_idempotency_test.go) 向真实路由并发提交 20 次，断言一次 201、十九次 200，整组只有一条帖子、一组附件和一条分发任务。另测跨账号、无编号、冲突、删帖后复用，以及任务入队失败后的回滚与重试。

## 从发布到读取

假设 Alice 已上传一张图片和一个视频，Bob 已经关注 Alice。用两个账号的 Bearer token 分别设置 `ALICE_TOKEN` 和 `BOB_TOKEN`。下面使用完整 Compose 环境，Worker 会更新已有的关注时间线。将示例 ID 换成自己的上传结果。

```bash
base=http://127.0.0.1:8080
curl -fsS "$base/posts" -H "Authorization: Bearer $ALICE_TOKEN" \
  -H 'Content-Type: application/json' -d '{"media_ids":[18,12]}'
curl -fsS "$base/feed?limit=2" -H "Authorization: Bearer $BOB_TOKEN"
curl -fsS "$base/users/alice/posts?limit=2"
```

发帖响应、关注 Feed 和个人主页使用相同的 `media` 数组，纯文字帖返回 `[]`。下面是发帖响应中的部分字段。

```json
{
  "id": 101,
  "body": "",
  "media": [
    {"media_id": 18, "media_type": "video", "position": 0, "size_bytes": 1276913, "url": "/media/18"},
    {"media_id": 12, "media_type": "image", "position": 1, "size_bytes": 286, "url": "/media/12"}
  ]
}
```

`url` 是相对于站点根目录的路径。已发布帖子的附件与个人主页一样可公开读取。未绑定的上传和不存在的 ID 均返回 404。MinIO 桶保持私有，响应不含存储凭据或对象键。

```bash
curl -fsSI "$base/media/18"
curl -fsS -H 'Range: bytes=0-1023' "$base/media/18" -o /tmp/feed-video-start.bin
```

## 为什么分页不会把多图帖拆开

1. [发帖处理器](../internal/posts/handler.go) 把正文和 ID 列表交给 [Service](../internal/posts/service.go)。[Repository](../internal/posts/repository.go) 在事务中绑定附件并入队。绑定顺序由请求决定，与上传时间无关。
2. [Feed](../internal/feed/repository.go) 和 [个人主页](../internal/posts/repository.go) 首先获取帖子。每页多取一条判断是否还有下一页，游标仍是本页最后一条可见帖子的 ID。
3. [LoadAttachments](../internal/posts/attachments.go) 使用同一读库，按帖子 ID 批量查询已就绪的附件，再按 `post_id, position` 组装。整页只需一次附件查询。查询列表时不读取 MinIO 文件。
4. 客户端实际请求 `GET /media/:id` 或 `HEAD /media/:id` 时，[媒体服务](../internal/media/service.go) 先在主库确认附件已发布，再读取 MinIO。[Handler](../internal/media/handler.go) 用 Go 的 `http.ServeContent` 响应文件和 Range 请求。视频封面和起播优化见 [4.4](video.md)。前端发布组件和播放器见 [4.5](media-web.md)。

## 回归测试

独立开发环境中运行。集成测试会清空本机 PostgreSQL 的 `feed_test` 业务表和 Redis 1 号库。

```bash
make init
set -a; source .env; set +a
docker compose up -d --wait postgres redis
GIN_MODE=test go test -race -p 1 -count=1 -v ./internal/api ./internal/feed ./internal/posts \
  -run 'TestUploadRoute|TestMediaPages|TestMediaOnlyAndMixedPosts|TestConcurrentMediaClaim'
```
