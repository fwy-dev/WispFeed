# 中文 Seed 数据生成与分级规模说明

`cmd/seed` 在保留隔离压测主库保护（[internal/platform/benchdb/guard.go](../internal/platform/benchdb/guard.go)）、固定随机种子（`math/rand/v2` PCG）和关注图分布机制（20% Zipf + 80% 均匀分布，每人关注 10–199 人）的基础上，升级为面向大学生与年轻用户社区的**可复现中文业务数据集**，支持小/中/大三级规模，并补充完整互动数据、Redis 已读/热榜数据、真实媒体上传与大 V 查询路径验证账号。

## 1. 安全保护与隔离边界

造数工具严格遵循[隔离压测环境](benchmark-environment.md)的保护规则：

- 必须通过隔离入口 `make bench-seed BENCH_RESET=feed_bench ...` 并在命令行显式确认 `BENCH_RESET=feed_bench`（旧 `make seed` 已停用）。
- 连接前校验 `DATABASE_URL` 与 `BENCH_MARKER`（`benchdb.Validate`），并在写事务内核验压测主库身份、隔离网段与随机标记（`benchdb.Verify`），固定单连接完成事务、媒体写入与 `VACUUM ANALYZE`。
- 造数工具不执行数据库迁移，也不认领或创建目标库。
- `--dry-run`（`make bench-dry-run`）只做纯本地估算，不连接数据库也不需要 `BENCH_RESET`。

## 2. 中文数据设计与兼容性

- **账号标识保持稳定**：`users.id` 连续分配为 `1..N`，`users.handle` 严格保持 `user1`、`user2` … `userN`，与 `cmd/loadtokens` 和 `make bench-tokens` 无缝兼容。
- **中文资料与社区内容**：
  - 用户昵称与个人简介写入 `users.bio`（严格 `<= 160` 字符），按大 V、活跃用户、普通用户和路径测试账号分层。
  - 帖子正文覆盖四大主题（日常动态、技术分享、校园生活、摄影内容）与短/中/长三档长度（`16–269` 字符，严格 `<= 280` 字符）。
  - 评论包含根评论、二级回复和 `@userX` 提及；私信覆盖互关多轮中文对话与非互关陌生人单条消息。
- **UTF-8 长度与实际字节分布**：
  - 生成过程通过 O(1) 频次桶精确统计全量帖子的 `char_length` 与 UTF-8 `octet_length`（min / avg / p50 / p90 / p95 / p99 / max）。
  - 在 `medium`（200,000 帖）实测中，正文字符数均值 **70.9 字**（p50=52, p95=193），实际 UTF-8 字节均值 **197.2 字节**（p50=156, p95=507，平均 **2.78 字节/字**），相比英文旧数据（约 42 字节/帖）约 **4.7 倍**存储与网络载荷；每次 `make bench-seed` 都会把完整 JSON 摘要写入 `.bench/seed/latest.json`，供压测前后公平对照。

## 3. 覆盖的真实业务数据

| 数据维度 | 实现方式 |
| --- | --- |
| 用户分层 | 大 V（`followers_count >= big-threshold`）、活跃用户（~15%）、普通用户（~84%）及末尾 6 个路径验证账号 |
| 新旧发布时间 | 固定基准时间 `2026-06-01T12:00:00Z` 向前跨度 90 天，四段密度分布且随 `post.id` 严格单调非递减 |
| 热门与普通帖子 | 头部热门帖 + 普通长尾帖，点赞（`3 * users`）与评论（`1 * users`）呈 Zipf 偏斜分布 |
| 评论与回复 | 70% 根评论 + 30% 二级回复，约 10% 含 `@userX` 提及，精确回填 `reply_count` 与 `comments_count` |
| 已读与未读通知 | 覆盖 `like`（折叠聚合 + `notification_like_actors`）、`comment`、`reply`、`mention`、`follow` 五类；约 60% 已读 / 40% 未读，保障 `user1` 拥有 `> 99` 条未读通知以测试 `99+` 封顶查询 |
| 私信会话与陌生人消息 | 互关用户生成多轮已读/未读对话；非互关用户严格遵守单方向最多 1 条消息（`mutual_follow_required`）规则 |
| 已读帖子与热榜（Redis） | 在隔离 Redis 重启后写入 `seen:user:<uid>`（7 天窗口）与最近 60 分钟 `hot:post:1m:*` 热榜桶 |
| 真实图片与视频上传 | 在隔离 `tools` 容器内复用真实 `media.Service.Upload` + `posts.Service.Create` + `media.VideoHandler` 流程生成并上传 JPEG/PNG 图片贴和 `ffmpeg` MP4 短视频到 `feed-bench-media`（含封面抽帧与 `faststart` 封装） |

## 4. 分级数据规模与隔离入口命令

| 级别 | 参数 | 用户数 | 基础帖子数 | 默认 `BIG_ACCOUNT` 阈值 | 用途 |
| --- | --- | ---: | ---: | ---: | --- |
| 小型 | `BENCH_SCALE=small` | 1,000 | 20,000 | 80 | 验证环境和业务正确性 |
| 中型 | `BENCH_SCALE=medium` | 10,000 | 200,000 | 200 | 日常基准和优化对比 |
| 大型 | `BENCH_SCALE=large` | 100,000 | 2,000,000 | 1,000 | 最终规模验证 |

常用隔离压测命令（需先执行 `make bench-up`）：

```bash
# 大规模造数前先做无副作用资源预估（不连接数据库）
make bench-dry-run BENCH_SCALE=large

# 按分级规模在隔离环境造数（摘要自动写入 .bench/seed/latest.json）
make bench-seed BENCH_RESET=feed_bench BENCH_SCALE=small
make bench-seed BENCH_RESET=feed_bench BENCH_SCALE=medium
make bench-seed BENCH_RESET=feed_bench BENCH_SCALE=large

# 也完全兼容原有按用户数指定方式与附加参数
make bench-seed BENCH_RESET=feed_bench BENCH_USERS=1000 BENCH_SEED=1
make bench-seed BENCH_RESET=feed_bench BENCH_SCALE=medium BENCH_BIG_THRESHOLD=1000 BENCH_MEDIA_IMAGES=6 BENCH_MEDIA_VIDEOS=2
```

## 5. 大 V 查询路径测试账号（0 / 1 / 4 / 16 / 64 / 65）

每次造数都会将末尾 6 个账号（`user(N-5)` 到 `userN`）精确构造为不同大 V 关注数的路径测试用户，同时每位都固定关注 10 位粉丝数严格低于阈值的普通活跃作者（确保推扩散和读扩散均命中真实帖子）：

| 关注大 V 数 | `small` (N=1,000, 阈值 80) | `medium` (N=10,000, 阈值 200) | `large` (N=100,000, 阈值 1000) | 对应查询路径 |
| ---: | --- | --- | --- | --- |
| 0 | `user995` | `user9995` | `user99995` | 纯推扩散（无大 V 拉取） |
| 1 | `user996` | `user9996` | `user99996` | 单键作者缓存 |
| 4 | `user997` | `user9997` | `user99997` | 小批量 Pipeline 合并 |
| 16 | `user998` | `user9998` | `user99998` | 中批量 Pipeline 合并 |
| 64 | `user999` | `user9999` | `user99999` | `maxCachedAuthors = 64` 边界 |
| 65 | `user1000` | `user10000` | `user100000` | 越界回退数据库 `fromFollows` |

> `make bench-seed` 成功后会自动将实际阈值写入压测配置并启动 API 和 Worker。`make bench-run` 会在执行前核对两个 API 和 Worker 的运行值。旧数据集若有差异，按 `.bench/seed/latest.json` 中的 `big_threshold` 设置 `.bench/bench.env` 的 `BENCH_BIG_ACCOUNT`，再运行 `make bench-up`，无需清表。

## 6. 资源实测与大规模造数评估（WSL2 环境）

在 WSL 2 Ubuntu 22.04（可用内存 6.1 GiB / 7.6 GiB）、PostgreSQL 17 Alpine、Redis 8 Alpine、MinIO 本地容器上的实测与推演数据如下：

| 规模 | 用户 / 帖子 / 关注 | 实测 / 预估耗时 | PostgreSQL 磁盘（含索引） | Go 进程峰值内存 | 说明 |
| --- | --- | ---: | ---: | ---: | --- |
| `small`（实测） | 1,000 / 20,008 / 48,894 | 3.53s | 25.72 MiB | 19.3 MiB | 含 6 图 + 2 视频真实上传与 Redis 写入 |
| `medium`（实测） | 10,000 / 200,008 / 464,462 | 7.80–9.78s | 164.35 MiB | 23.3–31.3 MiB | 互关私信 1,723 条 / 陌生人 750 条，含 Redis 与真实媒体 |
| `large`（按实测推演） | 100,000 / 2,000,008 / ~4.7M | ~90–110s | ~1.54–1.70 GiB | ~158 MiB | 建议保留 >= 4 GiB 磁盘余量与 >= 3 GiB 可用内存（供 PG 共享缓冲与 VACUUM） |

`medium`（10,000 用户）各核心表实测占用（含索引与 TOAST）：

- `posts`（200,008 行）：82.39 MiB
- `follows`（463,823 行）：58.01 MiB
- `users`（10,000 行）：5.73 MiB
- `likes`（30,000 行）：2.91 MiB
- `comments`（10,000 行）：2.80 MiB
- `notifications` + `notification_like_actors`：3.02 MiB
- `direct_messages`：0.48 MiB

### 重置后的缓存与摘要校验

- 造数会重用用户和帖子 ID。配置了隔离 Redis 时，生成器先清理旧数据集的时间线、作者、实体、已读和热榜缓存，再通过 Pub/Sub 通知 API 副本清空本地缓存。`--skip-redis` 仅跳过已读和热榜预热。造数期间仍应停止其他读写并排空队列。
- 生成器在同目录写入临时文件，完成后原子替换 `latest.json`。命令行与网页各自保存摘要，共用同一隔离数据库。签发压测令牌前会核对有效账号数和新摘要的 `users_filenode`。PostgreSQL 的 TRUNCATE 或表重写会改变该编号，遇到不匹配请检查是否切换过造数入口或执行过表重写。该编号仅用于检测旧摘要，隔离身份仍由原主库校验决定。
- 旧摘要没有该字段，兼容读取时会打印警告，仅凭用户数无法识别同等规模的重复造数。不要为了工具升级直接重置已有数据。
