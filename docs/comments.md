# 评论、回复、删除与未读数 99+ 封顶

## 评论与二级回复

评论表由 [0015 迁移](../db/migrations/0015_comments.up.sql) 引入，采用「根评论 + 扁平二级回复」模型：

- **根评论**：`root_id`、`parent_id`、`reply_to_user_id` 均为 `NULL`，通过 `(post_id, id desc)` 索引支持倒序游标分页。
- **回复**：回复根评论或回复另一条回复时，均归属到同一个 `root_id` 下，并记录精确的 `parent_id` 与被回复用户 `reply_to_user_id`；通过 `(root_id, id asc)` 索引按对话时间正序分页。
- **删除权限**：评论作者与所属帖子作者均可删除评论（其他用户返回 403）。删除单条回复扣减 `posts.comments_count` 与根评论的 `reply_count`；删除根评论在同一事务中清理全部子回复并扣减总评论数。

| 请求 | 鉴权 | 说明 |
| --- | --- | --- |
| `GET /posts/:id/comments` | `SoftJWTAuth` | 分页查看根评论（游客可用，登录态返回个性化 `can_delete`） |
| `GET /comments/:id/replies` | `SoftJWTAuth` | 正序分页查看某条根评论下的全部回复 |
| `POST /posts/:id/comments` | `Auth` | 发表评论，传入 `parent_id` 时创建回复；同事务更新计数并入队通知任务 |
| `DELETE /comments/:id` | `Auth` | 删除自己的评论，或帖子作者删除帖子下的评论；通知随之级联清理 |

## 互动通知与未读数 99+ 封顶

- 评论与回复由 Worker 的 `notify.RunComment` 异步落库并推送 SSE：回复通知被回复者（`kind = "reply"`），若帖子作者既不是评论者也不是被回复者，同时通知帖子作者（`kind = "comment"`）。
- `GET /notifications/unread` 在数据库侧以 `LIMIT 100`（`UnreadCap + 1`）提前截断扫描，返回 `{ "unread": 100, "capped": true, "display": "99+" }`；未读数在 `0..99` 时返回精确值与 `capped: false`。前端角标与实时事件累加同步在 99+ 封顶展示。

## 运行测试

```bash
go test -race -p 1 ./internal/comments ./internal/notify ./internal/likes ./internal/api
```
