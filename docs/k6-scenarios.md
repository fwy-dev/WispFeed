# k6 中文压测与真实业务场景指南

隔离压测环境 `feed_bench` 提供中文 k6 压测套件，覆盖核心场景 **S01～S10**，统一支持中文场景名称、中文业务内容、中文断言、中文终端摘要、中文 Markdown 报告、JSON 原始数据保存以及压测后的数据库/队列业务一致性自动核对。

## 1. 脚本与报告结构

- 公共库：[deploy/bench/lib/common.js](../deploy/bench/lib/common.js)（加载 `/load/tokens.json` 与 `/seed-out/latest.json`，封装中文发帖/评论/私信语料、Feed 顺序/去重/翻页校验、稳态与预热指标分离）。
- 中文报告：[deploy/bench/lib/summary.js](../deploy/bench/lib/summary.js)（通过 `handleSummary()` 同步输出中文终端报告、`.bench/results/<protected 或 capacity>/<run_id>.md` 与 `.bench/results/<protected 或 capacity>/<run_id>.json`）。
- 业务核对与汇总：[scripts/bench-verify.py](../scripts/bench-verify.py)（压测后校验点赞总数、评论/回复数、发帖幂等去重、Worker/MQ 积压消化、私信权限并发一致性，并汇总 `docker stats` 容器资源采样）。

每轮运行均输出三份结果：

1. **中文终端摘要**：包含测试场景、数据规模、测试时长、请求总数、成功吞吐量、业务成功率、P50/P95/P99、限流请求（429）、服务端错误（5xx）、业务校验失败、超时请求与未执行迭代（`dropped_iterations`）。
2. **中文 Markdown 性能报告**：`.bench/results/<protected 或 capacity>/<run_id>.md`（含核心指标、错误分解、中文业务断言明细、分组延迟对照、后置业务核对结果与容器资源采样）。
3. **JSON 原始数据**：`.bench/results/<protected 或 capacity>/<run_id>.json`（供 `make bench-report` 与后续优化前后自动化对比）。

## 2. 已实现核心场景（S01～S10）

| 编号 | 场景 | 脚本 | 核心验证目标与业务校验 |
| --- | --- | --- | --- |
| S01 | 普通用户浏览关注流 | [s01_feed_browse.js](../deploy/bench/scenarios/s01_feed_browse.js) | 基础读取性能；校验关注流非空、ID 严格降序无重复、20% 游标翻页衔接无重叠 |
| S02 | Feed 冷缓存访问 | [s02_feed_cold.js](../deploy/bench/scenarios/s02_feed_cold.js) | 缓存重建与数据库回源；启动前自动重启 Redis 并顺序访问不重复普通读者 |
| S03 | Feed 热缓存访问 | [s03_feed_hot.js](../deploy/bench/scenarios/s03_feed_hot.js) | 多级缓存收益；`setup()` 预先打热固定活跃读者池，稳态仅测热命中 |
| S04 | 不同大 V 关注数量 | [s04_celebrity_fanout.js](../deploy/bench/scenarios/s04_celebrity_fanout.js) | 推拉混合策略与 64 阈值切换；读取 0/1/4/16/64/65 位大 V 探针账号并输出六组 P50/P95/P99 对照（支持 `BENCH_CACHE_MODE=hot|cold`） |
| S05 | 大 V 发帖后粉丝集中访问 | [s05_celebrity_burst.js](../deploy/bench/scenarios/s05_celebrity_burst.js) | 热点读取性能、大 V 发帖幂等重试与 `user2` 轮询实测新帖可见延迟（`post_visibility_ms`） |
| S06 | 普通用户连续发帖 | [s06_normal_posting.js](../deploy/bench/scenarios/s06_normal_posting.js) | 中文动态写入吞吐、10% 同 `client_request_id` 幂等重放校验与 Worker `fanout` 积压消化 |
| S07 | 热门帖子集中点赞 | [s07_hot_post_likes.js](../deploy/bench/scenarios/s07_hot_post_likes.js) | 单帖高并发点赞行锁竞争与 `like_deltas` → `posts.likes_count` 最终一致性 |
| S08 | 全业务中文混合读写 | [s08_mixed_workload.js](../deploy/bench/scenarios/s08_mixed_workload.js) | 85% 读（关注流/推荐广场/热榜/通知与私信未读/主页/收件箱）+ 15% 写（已读上报/点赞/发帖/评论/互关私信/关注），自适应在线用户窗口 |
| S08_LEGACY | 历史配比混合读写对照 | [s08_legacy_mix.js](../deploy/bench/scenarios/s08_legacy_mix.js) | 严格保留旧 `mix.js` 99% 读 / 1% 写配比用于横向对照，修复硬编码规模与 VU 内存占用并补齐内容校验 |
| S09 | 推荐首页及已读上报 | [s09_recommend_seen.js](../deploy/bench/scenarios/s09_recommend_seen.js) | 抽样读取最新 40 条或近期热榜 20 条（`window_only=1`），验证 `/me/seen` 批量上报与回查 |
| S10 | 私信发送与未读查询 | [s10_direct_messages.js](../deploy/bench/scenarios/s10_direct_messages.js) | 验证互关并发私信、`client_id` 幂等重放、非互关 403 限发保护及未读查询 |

> 后续故障演练扩展规划：**S11** Redis 运行中故障与恢复、**S12** Worker 暂停与恢复。

## 3. 压测方法与常用命令

每秒目标迭代数由 `BENCH_RATE` 控制。翻页、发帖重试和已读上报等操作可能在一次迭代内产生多个 HTTP 请求。预热与稳态分别生成幂等键。S05 直接查询 user1 的粉丝，S06 使用粉丝数量低于当前大 V 阈值的作者。S02 只测时间线冷读，读者不足时应缩短时长。S04 冷态表示清理时间线与作者缓存后开始测量，后续重复访问会逐步回暖。冷态必须使用 `BENCH_WARMUP=0s`，网页端会自动将预热设为 0。

### 3.1 小规模冒烟验证

先在 `small` 或 `medium` 规模下以低速率快速跑通单场景：

```bash
# 运行单个场景（默认每秒 10 次迭代，稳态 15s，无预热）
make bench-run BENCH_SCENARIO=S01 BENCH_RATE=10 BENCH_DURATION=15s

# 冷 / 热缓存对照（S02 清理时间线与作者缓存，保留已读和热榜。S03 预热热点读者）
make bench-run BENCH_SCENARIO=S02 BENCH_RATE=10 BENCH_DURATION=15s
make bench-run BENCH_SCENARIO=S03 BENCH_RATE=10 BENCH_DURATION=15s

# 0/1/4/16/64/65 大 V 路径对照（分别测热态和冷态）
make bench-run BENCH_SCENARIO=S04 BENCH_CACHE_MODE=hot  BENCH_RATE=10 BENCH_DURATION=20s
make bench-run BENCH_SCENARIO=S04 BENCH_CACHE_MODE=cold BENCH_RATE=10 BENCH_DURATION=20s
```

### 3.2 阶梯递增压测（5 → 10 → 25 → 50 → 100 …）

```bash
make bench-ladder \
  BENCH_SCENARIO=S01 \
  BENCH_RATES="5 10 25 50" \
  BENCH_WARMUP=10s \
  BENCH_DURATION=30s \
  BENCH_REST=5
```

运行结束后自动生成中文 Markdown 阶梯对比表 `.bench/results/ladder-<scenario>-<timestamp>.md`。

### 3.3 正式基准建议

- **预热 30 秒 + 稳态 60～120 秒 + 重复 3 次**：

```bash
make bench-run \
  BENCH_SCENARIO=S08 \
  BENCH_RATE=25 \
  BENCH_WARMUP=30s \
  BENCH_DURATION=60s \
  BENCH_REPEATS=3
```

- **限流保护能力与纯业务处理能力必须分组独立测试与记录**：
  - 默认 `protected` 模式（IP `3000/min` ≈ 50 req/s，User `60/min`）用于验证**系统保护能力**；超过 50 req/s 时 429 限流生效，报告的 P50/P95/P99 已自动剔除 429 快速响应耗时，并在 429 占比 `>= 5%` 时输出醒目**防失真提示**，结果保存在 `.bench/results/protected/`。
  - `capacity` 模式仅在 `feed_bench` 隔离环境下显式切换，用于测量**放宽限流后的纯业务处理能力**，结果独立保存在 `.bench/results/capacity/`，`make bench-report` 分组展示绝不混淆：

```bash
# 查看当前限流模式
make bench-profile

# 1) 保留默认限流测试系统保护能力（结果存入 .bench/results/protected/）
make bench-profile BENCH_LIMIT_MODE=protected
make bench-run BENCH_SCENARIO=S08 BENCH_RATE=80 BENCH_DURATION=30s

# 2) 在隔离环境放宽限流测试纯业务处理能力（结果存入 .bench/results/capacity/）
make bench-profile BENCH_LIMIT_MODE=capacity
make bench-run BENCH_SCENARIO=S08 BENCH_RATE=100 BENCH_WARMUP=30s BENCH_DURATION=60s BENCH_REPEATS=3
```

- **随时单独复核业务一致性与分模式查看历史摘要**：

```bash
make bench-verify
make bench-report
```


### 离线检查与结果判定

- 在仓库根目录执行 `bash scripts/check-bench.sh`。脚本通过无网络的 k6 容器和假令牌检查所有场景，并用合成指标验证报告生成。不会访问应用、数据库或已有压测卷。
- 稳态请求数、成功率与成功延迟只统计业务指标。仅有预热流量时，稳态请求数为 0，成功延迟显示为 `--`。HTTP 全程总数单独记录为 `total_http_requests`。
- 网页任务和命令行核对都要求至少一次稳态请求成功，并且没有超时、5xx 和业务校验失败。允许限流保护场景出现部分 429，判断容量时还应查看限流占比与未执行迭代。网页保留失败任务生成的报告，命令行另做数据库和队列对账。
- 业务站点的系统监控页展示该站点自身指标。压测时使用隔离环境的 [Grafana](http://127.0.0.1:13000/d/feed/feed) 和 [Prometheus](http://127.0.0.1:19090/targets)。
