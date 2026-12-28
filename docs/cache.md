# 两类缓存分别解决什么问题

时间线回答“应该展示哪些 ID”，实体缓存回答“这些 ID 对应的内容是什么”。时间线用 Redis 和 PostgreSQL。帖子、作者简表和公开主页在 Redis 前还有一层本地 LRU。下文提到的 L3 指数据库回源。

## 共享哪些字段

| 键 | 本地基础 TTL | Redis TTL | 何时失效 |
|---|---:|---:|---|
| `post:entity:<id>` | 5 秒 | 5 分钟加 0～60 秒 | 发布清掉预查的空值，删帖、增删评论、点赞折叠、视频派生文件保存后失效 |
| `user:brief:<uid>` | 10 秒 | 10 分钟加 0～120 秒 | 用户名或头像变化。帖子没有冗余作者资料 |
| `user:profile:<handle>` | 5 秒 | 2 分钟加 0～30 秒 | 注册、资料变更、发删帖、关注关系变化。改名时清理新旧键 |
| `timeline:<uid>` | 无 | 7 天加 0～12 小时 | 关注、取关、作者跌破阈值或读到已删帖时清理 |
| `author:posts:<uid>` | 无 | 6 小时加 0～2 小时 | 大号发帖增量更新，删帖移除，降档清理 |

共享实体未命中时用主库回填，减少副本延迟被缓存放大的机会。`liked` 和 `followed_by_me` 随访问者变化，列表读取时单独叠加。游客可跳过这部分查询。全站最新、视频流和作者帖子列表直接做分页 SQL，不能把帖子详情的命中率套到所有路由。

## 空值、并发和失效

[通用缓存](../internal/platform/cache/tiered.go)先过滤本地命中，剩余键批量 `MGET`。找不到的实体在 Redis 写入约 30 秒的空值，本地空值更短。单键按键名、批量按相同的排序后缺失键集合做进程内 `singleflight`。部分重叠的批次以及不同 API 实例仍可能各自查询数据库。

过期时间增加随机抖动，减少同一批数据同时到期的机会。写成功后删本机 L1 和共享 L2，并在 `cache:inv:post_entity`、`cache:inv:user_brief`、`cache:inv:user_profile` 对应频道广播。订阅建立或重连会清本地缓存。失效通知可能丢失，读旧值与写后清除也可能交错，不能据此保证强一致。

## 时间线专项

[读者缓存](../internal/timeline/timeline.go)和[作者缓存](../internal/timeline/celebrity.go)最多各保留 800 个真实 ID，另有一个标记。重建期间用短 TTL 的负数标记区分轮次，成功时用 Lua 核对标记，合并并发推送、截断并设置正式 TTL。取关后旧轮次不会恢复已删键。完成后的 0 标记不表示完整历史。

热门作者的首屏召回最多查看 64 位作者的缓存，单次最多重建一个。历史页、超出批量上限和缺失多位作者时使用集合查询。Redis 运行时不可用时，关注流 ID 可回退 PostgreSQL。这个能力不覆盖服务首次启动时的 Redis 连接，也无法保证数据库在集中回源时仍有足够容量。

关注或取关成功后，服务端给清理工作单独的一秒预算。即使客户端断开，也会尝试删读者时间线和检查作者降档。数据库提交成功后，缓存清理错误会记录到日志，接口仍返回成功。若 Redis 保留了旧数据且删除失败，恢复连接后可能读到旧关系，直到下一次失效、重建或键到期。当前没有持久化补偿队列。

## 怎样确认

- `TestCacheThreeGuardsAndCelebrityCache` 检查重复空值访问、并发主页读取、TTL 范围和不同访客视角。TTL 落在范围内只能证明设置了过期时间。
- `TestCreateEvictsCachedNotFound` 和 `TestVideoWorker` 检查先读旧详情、后提交写入的可见性。
- `TestTimelineSingleflightAndRedisFallback` 检查运行时 Redis 读失败后的返回内容。[召回实验](benchmarks.md)另测多作者同时冷启动。
- 指标可查 `feed_cache_events_total`、`feed_cache_l1_entries`、`feed_timeline_fallbacks_total`、`feed_timeline_singleflight_shared_total`、`feed_celebrity_cache_hits_total` 和 `feed_celebrity_cache_misses_total`。后两个统计实际尝试过的作者键，主动走 SQL 的历史页不会算作 Redis 故障。
