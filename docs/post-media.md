# 4.1 帖子与附件

**允许只发图片、只发视频，也允许图片和视频混排。** 有附件时正文可以为空，纯文字帖仍支持 1 至 280 个字符。两者都没有或只有空白字符时不能提交。

下面的 ID 示例指数据库里已经上传完成的记录。文件上传见 [4.2](media-upload.md)，HTTP 发帖和 Feed 查询见 [4.3](media-posts.md)。

## 先看关联

```text
posts.id       1 ───── 0..N post_media.post_id
posts.user_id              post_media.user_id
posts.created_at           post_media.created_at
发帖时间                   上传记录创建时间
```

[迁移 0010](../db/migrations/0010_post_media.up.sql) 将图片和视频放在同一张表。一个附件最多属于一条帖子。数据库用 `(post_id, user_id)` 联合外键保证作者和上传者一致。两个时间字段各自独立。

| 字段 | 用途 |
| --- | --- |
| `post_id` | 上传时为 NULL，发布时填写帖子 ID |
| `media_type` | `image` 或 `video` |
| `object_key`、`cover_key` | 唯一的文件标识和可选的视频封面标识，数据库不存文件本身 |
| `size_bytes` | 文件字节数，必须大于零 |
| `status` | 默认 `pending`，支持 `processing`、`ready`、`failed`。只有 `ready` 可以挂到帖子 |
| `position` | 从 0 开始，按作者提交的顺序排列。同一帖内不能重复 |

## 为什么空正文能先插入

假设 Alice 先上传了图片 12，又上传了视频 18。她想先展示视频，不写文字。内部调用是 `svc.Create(ctx, aliceID, "", 18, 12)`。

1. [Service](../internal/posts/service.go) 检查字数与附件 ID 列表。有 ID 时允许空正文。
2. [Repository](../internal/posts/repository.go) 开始事务，插入帖子拿到 ID。此时附件还未关联，所以数据库把正文为空时的内容检查推迟到事务提交。
3. 一条更新语句按 ID 顺序绑定本人已就绪、未使用的附件。视频排在第 0 位，图片排在第 1 位。如果传入重复 ID、已使用或无权使用的附件，更新行数就会少于请求数量，整个事务回滚。
4. 写入分发任务，提交时数据库再检查是否有内容。若任务入队失败，附件仍可用于下次发布。删除或移走纯媒体帖的最后一个附件也会触发检查。

[模型](../internal/posts/model.go) 里用 `*int64` 表示可空的帖子 ID，用 `[]PostMedia` 表示一对多关系。查询时通过 `Preload("Media", ...)` 指定按 `position` 排序。存储标识不会出现在公开 JSON 中。

## 验证与回退

在独立开发环境中运行。测试会清空本机 PostgreSQL 的 `feed_test` 业务表。

```bash
make init
set -a; source .env; set +a
docker compose up -d --wait postgres
go test -race -count=1 -v ./internal/posts
```

[集成测试](../internal/posts/media_test.go) 覆盖无正文发帖、排序、越权、并发占用、事务回滚和数据库约束。测试写入的是媒体元数据，不上传文件。

回退前先查询 `select count(*) from post_media`。[回退脚本](../db/migrations/0010_post_media.down.sql) 在有附件记录时会拒绝执行，避免丢失数据。需先备份并处理附件和纯媒体帖，再恢复旧版的非空正文限制。
