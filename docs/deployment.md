# 从 GitHub Actions 更新现有 ECS

发布库是 `fwy-dev/WispFeed`。在本地确认 `git remote -v` 指向发布库后推送 main，即可在 [Actions](https://github.com/fwy-dev/WispFeed/actions/workflows/release.yml) 看两个测试任务和发布结果。开发库 `feed_demo` 的提交不会同步到发布库，开发库可手动运行测试。

## 工作流

- main 的推送和拉取请求触发 Go 竞态与集成测试、前端格式、测试和构建。测试在临时运行器上使用独立 PostgreSQL、Redis、RabbitMQ、MinIO 和 FFmpeg。测试不会连接 ECS。
- 仅发布库的 main 通过两组检查且仓库变量 `DEPLOY_ENABLED=true` 时发布。支持在 Actions 选择 main 手动运行。发布步骤串行，上传前后各核对一次 main 提交号，跳过已过时的任务。
- Runner 构建带完整 Git SHA 标签的 API、Worker 镜像和 React 静态文件。rsync 通过 SSH 上传三个文件到专用目录。每次传输量约 105 MiB，不依赖外部镜像仓库托管应用。
- ECS 校验文件和镜像版本，备份配置、前端入口和 PostgreSQL，再依次启动 API、Worker。API 自动执行 SQL 迁移。接口通过后先同步资源，再替换 index.html，核对网关和数据库容器。单实例切换可能短暂返回 502。
- 沿用 `/opt/wispfeed` 的生产 Compose、Nginx、环境文件和数据卷，只更新两个镜像标签及网页。修改服务器 Nginx、Compose 或发布脚本时需单独检查并应用。这里不执行首次建站、Seed 或压测。

## 一次性配置

已有服务器须运行 Ubuntu 24.04、Docker Compose 和精简部署，工作目录为 `/opt/wispfeed`。服务名为 postgres、redis、minio、api、worker、nginx，镜像为 wispfeed/api 和 wispfeed/worker，标签使用提交号。Nginx 挂载 web/dist，站点从本机 8088 可访问。运行器需能连接服务器 SSH 22 端口。

1. 为此仓库单独生成无口令 Ed25519 密钥，保护私钥。只把公钥 `id.pub` 和本目录的 install.sh、gateway.sh、activate.sh、release.sh 复制到服务器受信任的临时目录。管理员在该目录执行 `sudo bash install.sh id.pub`。已有相同公钥时可更新脚本。不要将个人密钥、服务器密码或 .env 上传到 GitHub。
2. 在发布库 Settings → Secrets and variables → Actions 创建下面三个 Repository secrets。通过可信终端核对服务器 SSH 主机指纹，主机密钥变化时先查明原因。
3. 在同一页面 Variables 中创建 Repository variable `DEPLOY_ENABLED`，值为 `true`。设为 `false` 可暂停新发布。只允许可信维护者修改工作流和 main。部署密钥可更换运行业务的代码，须按生产凭据保管。

| 名称 | 内容 |
|---|---|
| DEPLOY_HOST | ECS 主机名或 IPv4，不含协议、账号和端口 |
| DEPLOY_KNOWN_HOSTS | 核实过的 OpenSSH known_hosts 行，主机匹配 DEPLOY_HOST |
| DEPLOY_KEY | 专用私钥全文，包含首尾行 |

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
