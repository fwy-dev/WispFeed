# 从 GitHub Actions 更新现有 ECS

发布库是 `fwy-dev/WispFeed`。在本地确认 `git remote -v` 指向发布库后推送 main，即可在 [Actions](https://github.com/fwy-dev/WispFeed/actions/workflows/release.yml) 看两个测试任务和发布结果。开发库 `feed_demo` 的提交不会同步到发布库，开发库可手动运行测试。

## 工作流

- main 的推送和拉取请求触发 Go 竞态与集成测试、前端格式、测试和构建。测试在临时运行器上使用独立 PostgreSQL、Redis、RabbitMQ、MinIO 和 FFmpeg。测试不会连接 ECS。
- 仅发布库的 main 通过两组检查且仓库变量 `DEPLOY_ENABLED=true` 时发布。支持在 Actions 选择 main 手动运行。发布步骤串行，上传前后各核对一次 main 提交号，跳过已过时的任务。
- Runner 构建带完整 Git SHA 标签的 API、Worker 镜像和 React 静态文件。rsync 通过 SSH 上传三个文件到专用目录。每次传输量约 105 MiB，不依赖外部镜像仓库托管应用。
- ECS 校验文件和镜像版本，备份配置、前端入口和 PostgreSQL，再依次启动 API、Worker。API 自动执行 SQL 迁移。接口通过后先同步资源，显式设置目录 755 和文件 644。通过 Nginx 逐一读取新版入口引用的 JS、CSS 和图标并核对字节，成功后再替换 index.html，核对网关和数据库容器。单实例切换可能短暂返回 502。
- 沿用 `/opt/wispfeed` 的生产 Compose、Nginx、环境文件和数据卷，只更新两个镜像标签及网页。修改服务器 Nginx、Compose 或发布脚本时需单独检查并应用。这里不执行首次建站、Seed 或压测。

## 一次性配置

已有服务器须运行 Ubuntu 24.04、Docker Compose 和精简部署，工作目录为 `/opt/wispfeed`。服务名为 postgres、redis、minio、api、worker、nginx，镜像为 wispfeed/api 和 wispfeed/worker，标签使用提交号。Nginx 挂载 web/dist，站点从本机 8088 可访问。运行器需能连接服务器 SSH 22 端口。

1. 为此仓库单独生成无口令 Ed25519 密钥，保护私钥。只把公钥 `id.pub` 和本目录的 install.sh、gateway.sh、activate.sh、release.sh 复制到服务器受信任的临时目录。管理员在该目录执行 `sudo bash install.sh id.pub`。已有相同公钥时可更新脚本。不要将个人密钥、服务器密码或 .env 上传到 GitHub。
2. 在发布库 Settings → Secrets and variables → Actions 填写下表中的变量与密钥。通过可信终端核对服务器 SSH 主机指纹，主机密钥变化时先查明原因。
3. 在同一页面 Variables 中创建 Repository variable `DEPLOY_ENABLED`，值为 `true`。设为 `false` 可暂停新发布。只允许可信维护者修改工作流和 main。部署密钥可更换运行业务的代码，须按生产凭据保管。

| 名称 | 内容 |
|---|---|
| Variables · DEPLOY_HOST | ECS 主机名或 IPv4，不含协议、账号和端口 |
| Variables · DEPLOY_USER | 固定为受限账号 `wispdeploy` |
| Variables · SSH_HOST_KEY | 可信终端核实的服务器主机公钥，填写 `ssh-ed25519` 和公钥正文，中间一个空格 |
| Secrets · DEPLOY_KEY | 专用私钥全文，包含首尾行 |

在 GitHub 网页即可完成配置。[教程中的手动配置步骤](https://xn--ygr25xpohxwz.com/zero-to-fullstack/lessons/module-7-6/)使用相同变量名。未填主机或主机公钥变量时，兼容已有的 DEPLOY_HOST 和 DEPLOY_KNOWN_HOSTS 仓库密钥。

专用用户 wispdeploy 无 Docker 组权限。SSH 强制命令只接受受限 rsync 上传和带 SHA 与摘要的发布指令。sudo 只允许运行固定启动器。发布在 systemd 临时服务中执行，SSH 断开后先检查实际结果。

## 故障检查

在 ECS 的 `/opt/wispfeed` 中执行以下只读检查。

```bash
cat releases/current
docker compose -f compose.prod.yml ps
journalctl -u wispfeed-release -n 30 --no-pager
curl -fsS 'http://127.0.0.1:8088/api/explore?limit=1'
df -h .
```

`releases/current` 在首次成功发布后生成。若 SSH 断开，结合运行镜像标签判断进度。校验失败时不切换容器。切换失败时仅在迁移版本相同且数据库状态正常时尝试恢复旧镜像和入口。数据库版本已变化或迁移中断时，先排查迁移状态和兼容性，禁止直接用旧备份覆盖线上数据。

每次切换前的 `releases/<提交前缀>-<随机值>/` 内保留 compose.prod.yml、index.html 和 postgres.dump。数据库备份不包含 MinIO 对象。定期检查磁盘和备份，确认回退窗口后再清理旧备份、旧镜像和不再引用的静态文件。

## 网关与 HTTPS

[本地 Nginx 配置](../deploy/nginx.conf) 中的网页入口和压测入口分开。网页的 gzip、缓存和限流规则不改变内部 8080 的压测路径。服务器网关在此基础上启用 HTTPS。修改网关后应保留线上监听、证书挂载、ACME 路径和自定义配置，在容器里执行 `nginx -t` 再重载。应用发布脚本不会覆盖这些设置。

| 类型 | 策略 |
|---|---|
| HTML 与单页路由 | `no-cache`，浏览器复用前先验证 |
| Vite 生成的带哈希 JS、CSS、字体 | 可缓存一年，文件名随内容变更 |
| 图标 | 数字版本参数缓存 30 天，固定 URL 缓存 1 天。更换文件时同时更新页面和组件引用的版本号 |
| gzip | 压缩 HTML、JS、CSS、SVG 和内容列表、资料等 JSON，级别 5，长度已知时至少 256 字节。按 Accept-Encoding 区分响应 |
| 视频与实时事件 | 不压缩视频、图片二进制、字体、SSE、登录和令牌响应。保留 Range 和实时推送 |
| 异常请求 | 拒绝隐藏文件、常见备份文件、无关后台路径与不支持的方法。按连接 IP 限制网页入口每秒 30 个请求，允许突发 100 个。注册与登录共用每秒 1 个、突发 10 个的额外配额，超出返回 429。Go 层保留现有限流 |

在本机启动开发站点后运行 `bash scripts/check-nginx.sh 8088`。脚本检查缓存、压缩、接口转发及拒绝规则。压缩体积与具体文件相关，不能直接换算成首屏耗时。共享出口下多人可能共用 IP 配额，出现误限流时先对照网关和应用的 429 记录。如果增加 CDN，需重新评估真实来源 IP 的信任边界。

生产环境用 [Certbot 的 IP 证书](https://letsencrypt.org/2026/03/11/shorter-certs-certbot)，保留 80 的 `/.well-known/acme-challenge/` 和 443。证书在宿主机续期，Nginx 只读挂载该 IP 对应的 live 和 archive 子目录。续期钩子在容器里校验并重载 Nginx。旧的明文书签重定向到固定 HTTPS 主机。服务器自身通过回环地址访问的 8088 仍用于健康检查。域名、IP 或证书名变更时一并检查重定向、挂载和钩子。

```bash
sudo certbot certificates
systemctl list-timers snap.certbot.renew.timer
sudo certbot renew --dry-run --run-deploy-hooks
```
