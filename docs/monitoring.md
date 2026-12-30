# Prometheus + Grafana 中文监控指南

日常观测统一以 **Grafana 简体中文界面**（`GF_USERS_DEFAULT_LANGUAGE: zh-Hans`）为主，Prometheus 保留规范英文指标名和 PromQL，告警规则说明全部中文化。不额外引入第三方 Exporter，全部指标均由现有 `api`、`worker` 进程轻量采集。

## 1. 监控改进要点

1. **HTTP 延迟按状态类细分**：`http_request_duration_seconds` 新增 `status_class`（`2xx` / `3xx` / `4xx` / `5xx`），成功请求 P50/P95/P99 不再被 429 限流或 500 瞬时报错扭曲。
2. **IP 限流路由精准归属**：在 [internal/api/router.go](../internal/api/router.go) 中将 `metrics.Route` 调整到 `ratelimit.Limit(cfg.PerIP, ...)` 之前，被限流的 429 请求准确记录到真实路由（如 `GET /feed`）而非 `other`。
3. **主从连接池全覆盖**：`feed_db_pool_*` 新增 `role="primary|replica"` 标签，`cmd/api` 同时采集主库与只读副本连接池使用量与等待时间。
4. **完整补齐业务与可靠性指标**：
   - 时间线缓存：`feed_timeline_hits_total`、`feed_timeline_misses_total`、`feed_timeline_rebuilds_total`、`feed_timeline_sql_reads_total`、`feed_post_visibility_seconds`。
   - 慢 SQL 与点赞合并：`feed_pg_slow_statements`、`feed_pg_slow_query_max_mean_ms`、`feed_like_folds_total`、`feed_like_deltas_folded_total`。
   - RabbitMQ 队列积压关联：`feed_mq_queue_messages{queue}`、`feed_mq_queue_consumers{queue}`、`feed_mq_consumed_total{queue, result}`。
   - 实时互动与幂等：`feed_live_publish_errors_total`、`feed_dm_send_total{result}`、`feed_post_create_total{result}`。

## 2. Grafana 四组中文监控面板（[feed.json](../deploy/grafana/dashboards/feed.json)）

访问地址：
- 隔离压测环境：`http://127.0.0.1:13000/d/feed/feed`
- 开发环境：`http://127.0.0.1:3000/grafana/d/feed/feed`，使用 admin 和本地 `.env` 中的 `GRAFANA_ADMIN_PASSWORD` 登录。

| 面板分组 | 核心指标 |
| --- | --- |
| 一、系统运行总览 | 在线进程数、QPS、2xx 业务成功率、5xx 错误率、2xx 成功请求 P50/P95/P99、429 限流（按路由）、两台 API 负载分布、Goroutine、Go 堆内存 |
| 二、Feed 与缓存性能 | `GET /feed` 成功延迟 P50/P95/P99、时间线缓存命中率、大 V 作者缓存命中率、L1/L2 命中率、PostgreSQL 回源次数、缓存重建与 singleflight 合并、SQL 降级与 Redis 错误 |
| 三、数据库与异步任务 | 主从数据库连接池使用量、连接等待次数与等待时间、`pg_stat_statements` 慢 SQL 分析、待执行/死信任务数、最老任务等待时间、Worker 处理量与重试、RabbitMQ 队列积压与消费者关联、点赞增量积压与合并速率 |
| 四、实时互动与可靠性 | SSE 在线连接数与断开率、实时推送失败次数、私信发送结果与未互关拦截、发帖/私信幂等重放命中次数、发帖到分发完成的延迟 P50/P95、Redis/MQ 降级与恢复状态 |

## 3. Prometheus 中文告警规则（[prometheus-rules.yml](../deploy/prometheus-rules.yml)）

Prometheus 每 15 秒评估以下 9 条中文告警规则：
- `FeedInstanceDown`：API/Worker 实例离线
- `FeedHighServerErrorRate`：服务端 5xx 错误率超过 1%
- `FeedHighP99Latency`：成功请求 P99 延迟超过 500ms
- `FeedRateLimitSpike`：429 限流激增
- `FeedDBPoolExhausted`：主/从数据库连接池使用率超过 85%
- `FeedQueueBacklogHigh`：Outbox 任务积压或最老任务等待超时
- `FeedDeadJobsOrDLQ`：出现死信任务或 RabbitMQ 死信队列消息
- `FeedMQConsumerMissing`：RabbitMQ 业务队列消费者掉线
- `FeedRedisOrMQFallbackActive`：Redis 或 RabbitMQ 触发故障降级

`feed_post_visibility_seconds` 记录 Worker 成功完成分发处理时距发帖的时长。若要测量读者实际能刷到帖子的时间，请使用 S05 对粉丝关注流的轮询结果。

### 大屏鉴权与告警自检

Grafana 分片请求经过 Nginx 鉴权。API 对 `/admin/auth-check` 单独按 IP 限流，默认突发 250、每分钟 3000，可用 `GRAFANA_BURST` 和 `GRAFANA_PER_MINUTE` 调整。每次请求都校验当前管理员权限。大屏鉴权失败时，指标卡片仍可查看，点击“重新验证权限”重试。

规则接口失败、规则未加载、处于观察期或评估异常时，管理页会分别提示。实例离线规则覆盖整个 API 或 Worker 采集组从 DNS 消失的情况。组内副本缩容后若仍有存活目标，不能据此推断原有副本数。5xx 比例按实际流量计算，无请求时不触发该告警。

在仓库根目录离线校验规则（使用本地镜像）：

```bash
docker run --rm --network none -v "$PWD/deploy:/conf:ro" --entrypoint /bin/promtool prom/prometheus:v3.16.0 test rules /conf/prometheus-rules.test.yml
```
