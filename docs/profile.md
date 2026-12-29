# 个人资料完善：头像上传到 MinIO、简介编辑与修改用户名

## 数据库与接口

[0017 迁移](../db/migrations/0017_user_profile.up.sql) 为 `users` 新增 `bio`（最长 160 字）与 `avatar_key`（私有 MinIO 对象键，不对外直接暴露）。

| 请求 | 鉴权 | 说明 |
| --- | --- | --- |
| `PATCH /me` | `Auth` | 编辑个人简介 `bio`（最多 160 字）和/或修改用户名 `handle`（3–20 位小写字母/数字/下划线，重名返回 409） |
| `POST /me/avatar` | `Auth` | 上传头像（`multipart/form-data`，字段 `file`，最大 5 MiB，魔数与图像解码校验 JPEG/PNG/GIF）到私有 MinIO |
| `DELETE /me/avatar` | `Auth` | 移除自定义头像并回落到默认几何头像，旧对象异步清理 |
| `GET /avatars/:user/:file` | 公开 | 读取当前绑定在账号上的头像对象，附带 `X-Content-Type-Options: nosniff` 与长效不可变缓存 |

## 一致性与清理细节

1. **改名即全站生效**：JWT 与所有业务表均以不可变的 `user_id` 关联，修改 `users.handle` 后，帖子、评论、个人主页、推荐和通知自动展示新用户名，现有 JWT 与刷新会话无需失效。
2. **旧头像清理**：上传新头像或移除头像时，在 PostgreSQL 事务内把旧的 `avatar_key` 入队到现有的 `media.remove` 任务由 Worker 删除，同时 `GET /avatars/:user/:file` 会校验当前绑定状态，旧链接立即返回 404。
3. **跨视图透传**：`avatar_url` 透传至 `GET /me`、个人主页、推荐关注、关注流、探索流和评论/回复列表。

## 推荐关注

[`GET /suggestions`](../internal/users/repository.go) 排除封禁账号、本人及已关注的用户后，按粉丝数从多到少返回最多 3 人。粉丝数相同时，用户 ID 较小的优先。游客只过滤封禁账号。

[迁移 0023](../db/migrations/0023_suggestion_order.up.sql) 将原粉丝数索引替换为与排序一致的联合索引。用 `make explain Q=suggest U=42` 检查查询计划，将 42 替换为本地测试用户 ID。验证补位时，让该用户关注前 50 名，确认仍能返回后续符合条件的账号。

## 运行测试

```bash
go test -race -p 1 ./internal/api -run '^Test(ProfileEditRenameAndAvatar|SuggestionsFilterBeforeLimit)$'
```
