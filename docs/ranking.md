# 同分游标与滚动热榜

`GET /explore/likes` 返回累计点赞榜，`GET /explore/hot` 优先返回最近一小时的互动榜。两者都允许游客访问，登录后追加当前访问者的 `liked` 状态。

首页推荐请求 `GET /explore/hot?limit=20&window_only=1`，只使用近期热度。窗口为空或 Redis 不可用时返回 `source=window` 和空列表，避免查询和传输首页不会使用的累计点赞榜。该模式不能同时传入点赞榜游标。发现页省略此参数，保留下表中的降级行为。

## 为什么点赞榜要传两个值

只按赞数向后翻，条件取小于会跳过同分帖，取小于等于又会重复。用帖子 ID 打破平局，再借助 [0016 的索引](../db/migrations/0016_ranking_indexes.up.sql)做有序查询。

```sql
WHERE (p.likes_count, p.id) < ($1, $2)
ORDER BY p.likes_count DESC, p.id DESC
```

下一页将 `next_cursor` 的两个字段成对放进 `cursor_likes` 和 `cursor_id`。这个方案解决同赞数排序。翻页期间有人点赞或取消，行仍可能跨过游标边界。

## 热榜为什么需要快照

[记录器](../internal/hot/store.go)在业务提交后尽力写入 UTC 分钟桶 `hot:post:1m:<YYYYMMDDHHMM>`，保留两小时。点赞加 1，取消减 1，评论或回复加 2，删除按实际删除评论数每条减 2。窗口统计最近 60 个分钟桶内的净增量。

[分页服务](../internal/hot/service.go)按第一页决定后续使用的排名。

| 场景 | 返回行为 |
|---|---|
| 首屏有近期互动 | Lua 检查快照是否存在，仅缺失时合并 60 个桶、移除非正分、设置两分钟 TTL。成功后返回 `source=window`、`as_of` 和 `next_offset` |
| 同一榜继续翻 | 原样传入 `as_of` 和 `offset=next_offset`。读既有快照，不按新分数重建。已删帖在装配时跳过，空页仍可能带有下一页入口 |
| 续页时快照过期或 Redis 不可读 | 当前分页结束，返回空页和 `has_more=false`。刷新首屏可重新获取排名 |
| 首屏 Redis 不可读或无正分 | 返回 `source=fallback`，按累计赞数排列，后续传点赞榜双字段游标 |

快照只固定帖子 ID 和热度分数。详情、已删除状态和个人点赞状态仍按装配时可见的数据返回。Lua 构建期间会占用 Redis 执行时间，若分钟桶变大，先测构建耗时再考虑预计算。

## 验证

在专用测试库运行 `go test -race -p 1 ./internal/hot ./internal/api`。[热榜测试](../internal/hot/hot_test.go)覆盖同分游标、第二页前热度变化、快照消失和首次读取降级。
