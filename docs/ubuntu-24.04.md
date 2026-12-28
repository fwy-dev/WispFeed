# 在 Ubuntu 24.04 LTS 上开发 WispFeed

本文面向本地开发和功能演示。应用默认开放注册，所有端口仅供本机访问。

## 准备工具

```bash
sudo apt update
sudo apt install -y git make build-essential curl ca-certificates openssl util-linux python3 ffmpeg
```

- 按 [Docker 的 Ubuntu 安装说明](https://docs.docker.com/engine/install/ubuntu/)安装 Engine、Buildx 和 Compose 插件，确认当前用户可以使用 Docker。
- 按 [Go 安装说明](https://go.dev/doc/install)安装 Go 1.26.5 或更新版本。构建本地对象存储镜像也会用到 Go。
- 按 [Node.js 下载说明](https://nodejs.org/en/download)安装 Node.js 22.12 以上的 22.x 或 24.x 和 npm。使用仓库内的锁文件安装前端依赖。

```bash
go version
node --version
npm --version
docker version
docker compose version
docker buildx version
```

## 首次运行

在仓库根目录执行以下命令。首次构建需要访问 Docker 镜像仓库、Go 模块代理和 npm。

```bash
make init
docker compose config --quiet
make demo
make ps
curl -fsS http://127.0.0.1:8088/api/explore
```

打开 [首页](http://127.0.0.1:8088)，按[三账号演示](demo.md)验证关注与发布。需要队列和监控时先运行 `make down`，再运行 `make up`。如果本地 5672 或 15672 已被占用，可在 `.env` 里设置 `RABBITMQ_PORT=5673` 和 `RABBITMQ_MGMT_PORT=15673`。

- API 网关和网页分别使用 8080、8088。数据库和缓存分别使用 5432、6379。对象存储使用 9000、9001。
- 完整模式增加 [Prometheus](http://127.0.0.1:9090/targets)、[Grafana](http://127.0.0.1:3000) 和 [RabbitMQ](http://127.0.0.1:15672)。Grafana 用户名为 `admin`，RabbitMQ 用户名为 `wispfeed`。密码读取本机 `.env` 中的 `GRAFANA_ADMIN_PASSWORD` 和 `FEED_MQ_PASSWORD`。
- 数据库名和用户名均默认为 `feed`，手动运行单个 Go 集成测试前，先在当前终端执行 `set -a; source .env; set +a`。使用 `make test` 时自动加载。测试会清空 `feed_test` 和 Redis 1 号库。
- API 启动时执行 SQL 迁移。已有数据卷需要匹配原来的账号和密码，初始化脚本不会重设卷内凭据。保留已有凭据和备份，停机用 `make down`。
