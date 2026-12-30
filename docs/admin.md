# 站点管理、访问记录与端口

## 开启管理入口

升级 API、前端静态文件和 Nginx 配置。API 启动时执行 [0024](../db/migrations/0024_admin.up.sql)，现有账号和新注册账号均不带管理权限。没有默认管理员、特殊用户名或公开授权接口。建议使用单独的管理账号，只通过 HTTPS 或本机 SSH 隧道登录。管理账号不要在明文公网 HTTP 上使用。

在可信终端进入部署目录。下面使用本地 Compose，离线部署包须对每条命令使用 `docker compose -f compose.prod.yml`。先从自己的个人主页确认用户名，再通过主库核对 ID 和账号归属。不要仅凭用户名授予权限。

```bash
docker compose exec postgres sh -c 'psql -X -U "$POSTGRES_USER" -d "$POSTGRES_DB"'
```

在 psql 中依次执行。确认 ID 后再执行更新，检查返回的账号和 `UPDATE 1`。指定的 ID 与用户名不匹配时不会更新任何行。

```sql
\prompt '请输入完整用户名（不带 @） ' handle
select id, handle, created_at, status, is_admin from users where handle = :'handle';
\prompt '确认账号归属后输入用户 ID ' uid
update users set is_admin = true
where id = :'uid'::bigint and handle = :'handle' and status = 'active'
returning id, handle, is_admin;
```

撤权时同样核对 ID 和用户名，将更新语句中的 `true` 改为 `false`。下次管理请求会重新检查主库。角色直接绑定账号，已签发给该账号的有效令牌也会获得新权限。若账号曾在不可信设备登录，先修改密码、退出所有设备并等待旧访问令牌到期。回滚 0024 会丢失管理员标记。

刷新个人主页，点击「管理后台」，也可以直接进入 `/admin`。`/admin` 使用专属管理员登录入口（`POST /admin/login`），仅允许状态正常的管理员账号登录，普通账号登录会被拒绝且不创建会话。

管理与运维台提供四个独立管理员页面（全部受管理员登录与主库 `is_admin` 鉴权保护）：

| 页面路由 | 功能说明 |
|---|---|
| `/admin` | **内容与用户管理**：分页查看并删除动态、一级评论与回复，查找用户并封禁/解封（操作前需确认） |
| `/admin/monitoring` | **系统监控（Prometheus + Grafana）**：实时指标卡片、采集目标健康、9 条中文告警状态，并内嵌经 Nginx `auth_request` 鉴权保护的 Grafana 简体中文大屏（普通用户和游客直接访问 `/grafana/` 会被拦截重定向回 `/admin`） |
| `/admin/seed` | **Seed 中文数据生成**：支持 `small`/`medium`/`large` 与自定义规模、只读资源预估（Dry-Run）、二次确认库名防误删、查看实时日志。业务账号不参与造数 |
| `/admin/bench` | **k6 中文压测台**：内置 `S01～S10` 场景选择、参数配置、任务中止、实时日志以及历史中文压测报告在线查看 |

删除、封禁及解封前都会弹出确认框。帖子删除会清除关联评论、回复及附件记录，后台任务负责清理媒体文件。删除一级评论同时删除其回复。删除回复只移除这一条。

## 接口和封禁范围

以下是 Go 路由，浏览器端统一加 `/api`。`POST /admin/login` 受来源 IP 认证限流保护，仅校验通过且主库确认 `is_admin = true` 的活跃账号可登录（普通账号返回 403 且不签发令牌）。其余管理请求先通过 JWT 和用户限流，再查主库确认账号正常且具备管理员权限。列表使用 `cursor` 和 `limit`，后台每页 10 条。未登录返回 401，普通账号返回 403。

| 方法 | 路由 | 作用 |
|---|---|---|
| POST | `/admin/login` | 管理员专属登录，拒绝普通账号 |
| POST / DELETE | `/admin/session-cookie` | 签发或清除仅限 `/grafana` 路径的 `HttpOnly` 管理员 Cookie |
| GET | `/admin/auth-check` | 供 Nginx `auth_request` 内部校验管理员权限 |
| GET | `/admin/ops/monitoring` | 聚合 Prometheus 实时指标、采集目标与告警状态 |
| GET / POST | `/admin/ops/*` | 代理到内部受控 `ops` 执行器（Seed 预估/执行、k6 场景/启动/中止/历史报告） |
| GET | `/admin/posts` | 最新动态，含附件预览 |
| GET | `/admin/comments` | 全站评论及回复，包含关联帖子和根评论 ID |
| GET | `/admin/users` | 用户状态和权限，可传 `handle` 精确查找 |
| DELETE | `/admin/posts/:id` | 删除动态 |
| DELETE | `/admin/comments/:id` | 删除评论或回复 |
| PUT | `/admin/users/:id/ban` | 封禁普通账号并撤销刷新会话 |
| DELETE | `/admin/users/:id/ban` | 解封，已撤销的刷新会话保持失效 |

封禁不会删除历史内容。封禁期间禁止登录、刷新和新业务写入，管理员账号受保护。每次受保护的业务写入增加一次主库账号检查。已通过检查的在途请求可能完成。普通读取和已建立的事件流仍可使用原 JWT 至到期，最长 15 分钟。解封时尚未过期的访问令牌可恢复写入。管理操作成功后，API 输出操作人 ID、动作和目标 ID，不包含内容正文。

## 访客日志与监控

```bash
docker compose logs --tail=200 nginx | grep '"event":"visit"'
docker compose logs --tail=200 api | grep '"msg":"moderation"'
```

Nginx 的 8088 站点访客日志只记录已知页面入口的请求时间、页面类别、状态码、请求耗时和 IPv4 网段。其他地址记为 `-`。不记录完整 IP、原始路径、用户名、查询参数、请求正文或令牌。单页应用内部切换路由通常不会重新获取 HTML，记录中也可能包含爬虫和刷新请求，不能据此计算独立访客。8080 网关不写访问日志。本地 Compose 的 Nginx 日志按 10 MiB 轮转，最多保留 3 个文件。使用独立部署文件时也应配置相同的轮转限制。

- [HTTPS 与网关](deployment.md#网关与-https)使用 443。保留 80 用于证书续期与跳转。8088 供本机健康检查，公网旧链接可重定向至 HTTPS。SSH 22 仅允许管理与发布来源访问。
- 尚未启用 HTTPS 时，在本机执行 `ssh -N -L 127.0.0.1:18088:127.0.0.1:8088 用户@服务器` 并保持连接。用浏览器打开 `http://127.0.0.1:18088/admin`，在此入口登录专用管理账号。切勿在公网 HTTP 上输入该账号的凭据。
- [Grafana](monitoring.md) 和 Prometheus 保持本机访问。开发环境分别是 3000、9090，压测环境分别是 13000、19090。服务器精简包未包含监控。若已在服务器回环地址启动 Grafana，可在本机执行 `ssh -N -L 127.0.0.1:13001:127.0.0.1:3000 用户@服务器`，再访问 `http://127.0.0.1:13001`。

## 启用本机隔离执行器

三个管理员页面可独立访问。监控读取当前站点的 Prometheus，Grafana 使用只读代理身份。精简部署未启动监控时页面会提示未连接。未接入执行器时 Seed 和 k6 禁用，管理员直接发起写操作也会收到 503。常规发布无需安装执行器或放行新端口。

仅在本地完整开发环境中按下面步骤启用。先阅读[隔离环境说明](benchmark-environment.md)，确保本机资源足够并且没有其他测试任务。以下命令只负责启动和连接，不执行 Seed 或 k6。

```bash
make up
make bench-up
bash scripts/bench.sh ops
docker compose -f docker-compose.yml -f compose.admin.yml up -d --no-deps --wait api
```

- `ops` 只在 `feed_bench` 中运行，使用该环境的数据库、缓存、媒体桶、签名密钥和 k6 网关。业务 API 仅接入内部控制网络，通过独立令牌向执行器发送请求。执行器不映射宿主端口，不挂载 Docker 套接字。
- 启动时执行只读主库核验。重置时仍须输入 `feed_bench` 并在写事务内校验主库身份。大 V 阈值与压测 API 同步，新建环境首次启用时默认为 80。选择可容纳该阈值的数据规模。仅在隔离环境空闲、队列已排空时执行造数，重置会删除该环境的已有用户和内容。请勿在造数期间向压测 API 发送其他请求。
- 使用页面完成造数后再启动 k6，页面摘要和报告保存在压测项目的 opsdata 卷。页面报告展示 k6 结果。需要完整的前后业务校验、资源采样以及停写重置时，使用原有命令行流程。两个入口不能同时执行。
- 中止任务时向 `POST /admin/ops/tasks/cancel` 提交 `{"task_id":"当前任务 ID"}`。缺少 ID 返回 400，任务已结束或 ID 不匹配返回 409。更新后请同步重建本地 ops 并刷新管理页面。
- 停用前等待任务结束。先让开发 API 脱离控制网络，再停止执行器。保留数据卷。

```bash
docker compose -f docker-compose.yml up -d --no-deps --wait api
bash scripts/bench.sh ops-off
make bench-down
```
