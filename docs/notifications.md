# 通知细化能力与更多通知类型

通知收件箱支持批量已读、点赞、评论、回复、**单条精确已读**、**关注提醒 (`follow`)** 与 **评论 `@mention` 提及提醒 (`mention`)** 。

## 数据库设计（`0019_notifications_v2`）

- `notifications.post_id` 改为可空：关注通知没有关联帖子。
- 新增 `notifications.read_at timestamptz`：按通知记录是否已读，替代单一水位线 `users.seen_notification`（迁移时自动回填旧数据中 `id <= seen_notification` 的记录为已读）。
- 新增部分索引：
  - `notifications_user_unread_idx (user_id, id DESC) WHERE read_at IS NULL`：支持未读数 `LIMIT 100`（99+ 封顶）高效统计。
  - `notifications_follow_once_idx (user_id, actor_id) WHERE kind = 'follow'`：同一关注关系幂等去重，重复关注/重试任务不会刷屏。
  - `notifications_mention_once_idx (user_id, comment_id) WHERE kind = 'mention' AND comment_id IS NOT NULL`：同一评论内多次 `@handle` 去重。

## 通知类型与异步投递

1. **点赞 (`like`)**：对帖子点赞时由 Worker 异步写入并推送 SSE。
2. **评论 (`comment`) / 回复 (`reply`)**：发表评论或回复时异步通知帖子作者与被回复者。
3. **关注 (`follow`)**：`users.Repository.Follow` 在事务内写入关注关系并入队 `follow` 任务，Worker 调用 `notify.Service.RunFollow` 落库并推送实时事件。
4. **评论提及 (`mention`)**：`StoreComment` 解析正文中的 `@([a-z0-9_]{3,20})`（跳过邮箱前缀、去重、单条评论最多 10 人，且跳过本人与已收到 `comment`/`reply` 通知的用户），为命中的真实用户写入 `mention` 通知并推送实时事件。

## 单条已读与批量已读接口

- `PUT /notifications/:id/read`：仅标记当前用户的一条通知为已读（`read_at = COALESCE(read_at, now())`），不清除更早的未读项；不存在或非本人返回 `404`。
- `POST /notifications/read`：
  - `{"up_to": <id>}`：兼容旧客户端，将 `id <= up_to` 的未读通知标记已读。
  - `{"all": true}`：一键清空当前账号全部未读通知。
- `GET /notifications/unread`：基于 `read_at IS NULL` 精确统计，保留 `99+` 封顶语义（`{unread, capped, display}`）。

## 同帖未读点赞的折叠（0020）

[通知仓库](../internal/notify/repository.go)在同一事务内按帖子加锁。`notification_like_actors` 的唯一键让同一人对同一帖只计一次通知。新点赞者遇到已有未读行时原地更新 `actor_count` 和最近三人的 `recent_actors`，旧行已读后再来的新点赞者会开启一行。

例如两人先后点赞同一帖，作者看到一条未读、两个点赞者。先前已经点过赞的人取消再点赞，不会为他单独再计一次。帖子的当前赞数、曾收到提醒的人数和未读行数有各自的含义。

## 前端交互

- 通知页不再在进入页面时自动清空全部未读，改为：
  - 点击顶部的 **全部标为已读** 可一次处理所有通知。
  - 每条未读通知提供 **标为已读** 按钮，局部更新该条状态并同步减少未读角标（当处于 `99+` 封顶态时自动重新校验准确未读数）。
- [实时事件处理](../web/src/features/live/useLive.ts)收到通知或重连成功时，将 250 毫秒内的刷新合并为一轮。角标以服务端未读行数为准，不能按 SSE 消息数累加。
