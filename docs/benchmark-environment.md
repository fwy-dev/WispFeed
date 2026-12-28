# WispFeed 隔离压测环境

目标是让造数、API、Worker 和 k6 只能接触专用数据，保留与开发环境相同的主从读取、缓存与异步处理路径。两套服务仍共享本机 CPU、内存、磁盘和 Docker 引擎。做性能对比时需记录其他负载。

## 从空库验证环境

在 Linux 项目根目录操作。需要 Docker Compose v2 或更新版本、GNU Make、Bash、Python 3、curl、openssl 与 flock。缺少本地 MinIO 镜像时还需要 Go。首次构建和拉取镜像需要网络。

```bash
make bench-up
make bench-check
make bench-smoke
make bench-report
```

| 入口 | 行为 |
|---|---|
| [API 网关](http://127.0.0.1:18080/explore?limit=1) | 经过 Nginx 和两个 API，空库返回空帖子数组 |
| [Prometheus](http://127.0.0.1:19090/targets) | 每 5 秒采集两个 API 和一个 Worker |
| [Grafana](http://127.0.0.1:13000/d/feed/feed) | 默认简体中文、匿名只读，[四组中文监控](monitoring.md)，含 32 个指标面板 |

`bench-up` 构建专用镜像，启动前先核对主库，再由 API 按已有版本化 SQL 迁移。它不会造数。检查脚本确认实际项目、网络、数据卷、端口、服务健康、流复制、队列消费者、MinIO 就绪状态和当前实例的采集目标。重启后 Prometheus 历史序列短暂保留旧 IP，以 Targets 为准。

`bench-smoke` 只用 k6 发一次公开列表请求，校验状态和数组结构。`bench-report` 显示各模式上一次生成的 JSON 摘要，时间为 UTC。原始文件在 `.bench/results/`。小样本仅供验证连通性，不能用来估算容量。

**停止并保留数据**用 `make bench-down`。此命令移除本项目的容器与网络，保留六个命名卷及本地密钥、令牌和报告。Redis 仅作缓存，重启后为空。再次执行 `make bench-up` 恢复环境。不要删除数据卷或密钥。

## 仅在需要重建压测数据时

**下面的 `make bench-seed` 会清空并重建 feed_bench 的业务表，已有压测账号、帖子和互动数据会丢失。** 每次都需要在同一条 make 命令显式传入确认值。不要把它写进环境配置。首次验证连通性无需执行本节。

```bash
# 大规模造数前可先执行只读资源预估（不连接数据库、不需要 RESET）
make bench-dry-run BENCH_SCALE=large

# 按分级规模（small=1000 / medium=10000 / large=100000）或 BENCH_USERS 生成中文社区数据集
make bench-seed BENCH_RESET=feed_bench BENCH_SCALE=small
make bench-tokens
make bench-load BENCH_REQUESTS=5
make bench-report
```

- `BENCH_SCALE` 支持 `small`（1,000 用户 / 20,000 帖子）、`medium`（10,000 / 200,000）与 `large`（100,000 / 2,000,000）；也可直接传 `BENCH_USERS`（默认 1000，范围 1000 到 100000）、`BENCH_SEED`（默认 1）、`BENCH_BIG_THRESHOLD`、`BENCH_MEDIA_IMAGES`（默认 6）和 `BENCH_MEDIA_VIDEOS`（默认 2）。数据设计、UTF-8 字节分布、0/1/4/16/64/65 大 V 查询路径测试账号与资源评估见[中文 Seed 说明](seed.md)。造数摘要自动写入 `.bench/seed/latest.json`。造数前停止网关、API 和 Worker，检查所有队列含死信均为空，然后重启无持久化的 Redis。已有上传中的对象会阻止重置。事务保留旧媒体回收任务，完成后补充真实图片/视频上传与 Redis 已读/热榜数据，并执行 `VACUUM ANALYZE`。该维护操作在提交之后，若它失败，先检查数据量。
- `bench-tokens` 单独验证签发流程。空库、错误密码和账号编号断档都会失败。`bench-load` 自动重签 15 分钟令牌，使用 1 个虚拟用户顺序读取 `/feed`，每次间隔约 200 毫秒，默认 5 次，允许 1 到 999 次。空页或非 200 返回会使检查失败。
- 除连通性冒烟（`make bench-smoke` / `make bench-load`）外，还提供中文业务场景压测入口 `make bench-run BENCH_SCENARIO=S01`、阶梯压测 `make bench-ladder` 与业务一致性核对 `make bench-verify`，详见[k6 中文压测场景指南](k6-scenarios.md)。旧版 [load/](../load/) 脚本仅作参考，`make seed`、`make load-tokens`、`make load`、`make ramp` 会报错退出，避免在开发配置下造数或发起流量。

## 隔离和保护

| 边界 | 具体设置 |
|---|---|
| 启动配置 | [脚本](../scripts/bench.sh)固定项目 `feed_bench`、[独立 Compose](../compose.bench.yml) 和 `.bench/bench.env`，不继承终端连接串、开发环境变量或 Compose 覆盖项。flock 防止本机命令重叠 |
| 内网 | `feed_bench_default` 为 internal 网络，网段 `172.29.43.0/24`，可信代理同步设置。只有网关和两项监控另接 `feed_bench_local`，仅发布上表三个回环端口 |
| 主从 | 主库 `bench-postgres:5432/feed_bench`，独立账号 `bench_owner`、复制账号及复制槽 `bench_replica`，使用 `feed_bench_pgdata`、`feed_bench_replicadata` |
| 缓存和消息 | 独立 Redis 8 实例与 Pub/Sub。独立 RabbitMQ 账号 `bench_mq` 和卷 `feed_bench_mqdata`，不占宿主机 5672 |
| 媒体 | 独立 MinIO 进程、凭据和 `feed_bench_miniodata`，复用只读程序镜像。应用首次写媒体时创建 `feed-bench-media` 桶 |
| 监控 | `feed_bench_promdata` 和 `feed_bench_grafanadata` 独立保存。采集和面板配置只读挂载 |
| 凭据 | 首次生成的密钥文件权限 0600。k6 仅读取 `.bench/load/tokens.json`，无数据库密码或 JWT 密钥。`.bench/` 不提交到 Git |

[主库初始化](../deploy/bench/primary.sh)只在新空卷写入随机标记。它位于业务迁移之外的 `bench_guard.identity`。Seed 不执行迁移，也不会补建标记。[校验代码](../internal/platform/benchdb/guard.go)限制连接串、库名与账号，并在写事务中再次验证实际服务器地址、端口、客户端网段、主库角色和标记。标记用于防止误操作，不能防御持有 Docker 或数据库管理员权限的人。不要把开发库挂进压测环境。

## 排查

- 如果已有卷但密钥丢失，恢复与该卷配套的 `.bench/bench.env`。不要手动改标记。不要将完整的 Compose 配置、容器环境变量或令牌贴到日志中。
- 如果网段或端口冲突，先核对 `docker network ls` 和 `docker ps`。网段、静态地址、可信代理、复制访问范围和数据库校验需一起调整。
- 检查容器与日志可使用下方只读命令。确认 RabbitMQ 四条业务队列都有消费者，队列积压或死信应先排查，不能为通过造数检查而丢弃消息。

```bash
docker compose -p feed_bench --env-file .bench/bench.env -f compose.bench.yml ps
docker compose -p feed_bench --env-file .bench/bench.env -f compose.bench.yml logs --tail 30 worker
```
