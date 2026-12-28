# 本地服务从环境变量读取数据库和 Redis 地址
ifeq ($(filter bench-% seed load load-tokens ramp,$(MAKECMDGOALS)),)
-include .env
endif
FEED_DB_USER ?= feed
FEED_DB_NAME ?= feed
export FEED_DB_USER FEED_DB_NAME
ifdef FEED_DB_PASSWORD
export FEED_DB_PASSWORD
endif
DATABASE_URL ?= postgres://$(FEED_DB_USER):$(FEED_DB_PASSWORD)@localhost:5432/$(FEED_DB_NAME)?sslmode=disable&connect_timeout=5
REDIS_URL ?= redis://localhost:6379/0
# 手动启动时信任本机代理，容器使用 Compose 配置
TRUSTED_PROXIES ?= 127.0.0.1/32
export DATABASE_URL REDIS_URL TRUSTED_PROXIES

.PHONY: up down run test seed load explain redis worker jobs claim dead retry poison ps roll

# 构建并启动主从数据库、缓存、接口、后台任务、网关和监控。可用 make scale 调整实例数
up: init minio-image web/dist/index.html
	docker compose up -d --wait rabbitmq
	docker compose up -d --build --wait

.PHONY: demo
# 单 API 与本地任务模式。演示阈值设为 2，三个账号即可触发分发路径切换。
demo: minio web
	API=1 BIG_ACCOUNT=$${BIG_ACCOUNT:-2} RABBITMQ_URL= docker compose up -d --build --wait api worker nginx

# 停止服务并保留数据卷
down:
	docker compose down

# 查看服务和健康状态
ps:
	@docker compose ps --format "table {{.Service}}\t{{.Status}}"

# 逐台重启 API，等当前实例就绪后再继续
roll:
	@for c in $$(docker compose ps -q api); do \
		docker restart $$c > /dev/null; \
		until [ "$$(docker inspect -f '{{.State.Health.Status}}' $$c)" = healthy ]; do sleep 0.2; done; \
		echo "$$(docker inspect -f '{{.Name}}' $$c | cut -c2-) is back, and ready"; \
	done

# 在容器外运行 API，业务端口为 8081，健康检查和指标端口为 9081
run_with_storage = if test -f .env.minio; then set -a; . ./.env.minio; set +a; export MINIO_ENDPOINT=$${MINIO_ENDPOINT:-http://127.0.0.1:9000}; fi; exec ./bin/$(1)

.PHONY: init
init: .env.jwt .env.minio
	@bash scripts/init-local.sh

# 多个 API 实例共享签名密钥。
.env.jwt:
	@umask 077; secret=$$(openssl rand -hex 32) && printf 'JWT_SECRET=%s\n' "$$secret" > $@

run: .env.jwt
	go build -o bin/api ./cmd/api
	@if test -z "$$JWT_SECRET"; then set -a; . ./.env.jwt; set +a; fi; $(call run_with_storage,api)

# 构建并运行后台进程，管理端口为 9101
worker:
	go build -o bin/worker ./cmd/worker
	@$(call run_with_storage,worker)

# 测试共用数据库，按包串行执行
test:
	go test -race -p 1 ./...

# 压测入口只操作独立项目，重置确认必须在本次命令行显式给出。
.PHONY: seed load load-tokens ramp bench-up bench-check bench-seed bench-dry-run bench-profile bench-tokens bench-smoke bench-load bench-run bench-ladder bench-verify bench-report bench-down
seed load load-tokens ramp:
	@echo "旧的造数和压测入口已停用，请阅读 docs/benchmark-environment.md，使用 make bench-*。" >&2
	@exit 1

ifeq ($(origin BENCH_RESET),command line)
bench-seed: override export RESET_CONFIRMED := $(BENCH_RESET)
else
bench-seed: override export RESET_CONFIRMED :=
endif
bench-up bench-check bench-seed bench-dry-run bench-profile bench-tokens bench-smoke bench-load bench-run bench-ladder bench-verify bench-report bench-down:
	@bash scripts/bench.sh $(@:bench-%=%)

# 查看指定用户首页查询的执行计划，例如 make explain U=42
Q ?= feed
explain:
	@docker compose exec -T postgres psql -U $(FEED_DB_USER) -d $(FEED_DB_NAME) -v user=$(U) < db/explain/$(Q).sql \
		| grep -E "Scan|Execution"

# 在容器内执行 Redis 命令，例如 make redis C=dbsize
redis:
	@docker compose exec redis redis-cli $(C)

# 查看各状态任务数和两条样例，优先展示运行中的任务
jobs:
	@docker compose exec postgres psql -U $(FEED_DB_USER) -d $(FEED_DB_NAME) \
		-c "select count(*) filter (where status = 'waiting') as waiting, \
			count(*) filter (where status = 'running') as running, \
			count(*) filter (where status = 'dead') as dead, \
			max(now() - created_at) filter (where status <> 'dead')::interval(0) as oldest from jobs" \
		-c "select id, kind, status, payload from jobs where status <> 'dead' order by status, id limit 2"

# 查看耗尽重试次数的任务和最后一次错误
dead:
	@docker compose exec postgres psql -U $(FEED_DB_USER) -d $(FEED_DB_NAME) \
		-c "select id, kind, attempts, left(last_error, 84) as last_error \
			from jobs where status = 'dead' order by id"

# 重置失败任务，可用 make retry ID=7 指定任务
retry:
	@docker compose exec postgres psql -U $(FEED_DB_USER) -d $(FEED_DB_NAME) \
		-c "update jobs set status = 'waiting', attempts = 0, run_at = now() \
			where status = 'dead' $(if $(ID),and id = $(ID))"

# 插入作者类型错误的任务，演示重试耗尽
poison:
	@docker compose exec postgres psql -U $(FEED_DB_USER) -d $(FEED_DB_NAME) \
		-c "insert into jobs (kind, payload) \
			values ('fanout', jsonb_build_object('author', 'alice', 'post', 1))"

# 手动领取任务，保持锁八秒后回滚
claim:
	@docker compose exec -T postgres psql -U $(FEED_DB_USER) -d $(FEED_DB_NAME) -q \
		-c 'begin' -c '\timing on' -f - -c '\timing off' -c '\! sleep 8' -c 'rollback' < db/claim.sql

.PHONY: watch backlog cpu waits hold head likes followers

# 每两秒查看排队数、运行数和最长等待时间
watch:
	@echo "select 'waiting ' || lpad((count(*) filter (where status = 'waiting'))::text, 6) \
		|| '   running ' || lpad((count(*) filter (where status = 'running'))::text, 3) \
		|| '   oldest ' || coalesce(extract(epoch from max(now() - created_at) \
		filter (where status <> 'dead'))::int, 0) || ' s' from jobs \\watch 2" \
		| docker compose exec -T postgres psql -U $(FEED_DB_USER) -d $(FEED_DB_NAME) -At

# 重新分发小账号最近的 N 条帖子，模拟任务积压
N ?= 10000
backlog:
	@docker compose exec -T postgres psql -U $(FEED_DB_USER) -d $(FEED_DB_NAME) -c \
		"insert into jobs (kind, payload) \
		select 'fanout', jsonb_build_object('author', p.user_id, 'post', p.id) \
		from posts p join users u on u.id = p.user_id \
		where u.followers_count $(if $(BIG),>=,<) 1000 order by p.id desc limit $(N)"

# 查看数据库和缓存的即时 CPU 占用，100% 对应一个核心
cpu:
	@docker compose stats --no-stream --format "table {{.Name}}\t{{.CPUPerc}}"

# 连续采样二十次，查看正在执行的语句和等待原因
waits:
	@for i in $$(seq 20); do docker compose exec -T postgres psql -U $(FEED_DB_USER) -d $(FEED_DB_NAME) -Atc \
		"select coalesce(wait_event, 'working') from pg_stat_activity \
		where state = 'active' and backend_type = 'client backend' and pid <> pg_backend_pid()"; \
	done | sort | uniq -c | sort -rn

# 模拟备份长时间持有快照，例如 make hold FOR=35
hold:
	@docker compose exec -T postgres psql -U $(FEED_DB_USER) -d $(FEED_DB_NAME) -q -c 'begin isolation level repeatable read' \
		-c 'select count(*) as users from users' -c '\! sleep $(FOR)' -c 'rollback'

# 查看领取任务的耗时和访问页数
head:
	@docker compose exec -T postgres psql -U $(FEED_DB_USER) -d $(FEED_DB_NAME) -c "explain (analyze, buffers, costs off, timing off) \
		select id from jobs where status = 'waiting' and run_at <= now() \
		order by run_at, id limit 1 for update skip locked" \
		| grep -E -A 3 "Scan|Execution" | grep -E "Buffers|Execution" | sed 's/^ *//'

# 对比点赞记录、帖子计数和待合并的增量
likes:
	@docker compose exec -T postgres psql -U $(FEED_DB_USER) -d $(FEED_DB_NAME) -c \
		"select (select count(*) from likes where post_id = p.id) as likes, p.likes_count as counted, \
			(select coalesce(sum(delta), 0) from like_deltas where post_id = p.id) as waiting \
		from posts p where p.id = $(P)"

# 查询关注者 ID，供事件流客户端使用
followers:
	@docker compose exec -T postgres psql -U $(FEED_DB_USER) -d $(FEED_DB_NAME) -Atc \
		"select follower_id from follows where followee_id = $(OF) order by 1"

.PHONY: statements

# 按语句查看数据库耗时统计
DB ?= postgres
statements:
	@docker compose exec -T $(DB) psql -U $(FEED_DB_USER) -d $(FEED_DB_NAME) -q \
		-c "set client_min_messages = warning" \
		$(if $(filter replica,$(DB)),,-c "create extension if not exists pg_stat_statements") \
		-c "select left(regexp_replace(query, '\s+', ' ', 'g'), 52) as statement, calls, plans, \
			round(total_plan_time) as plan_ms, round(total_exec_time) as exec_ms \
			from pg_stat_statements order by total_plan_time + total_exec_time desc limit 6" \
		-c "select pg_stat_statements_reset()" | grep -E "\||-\+-"

.PHONY: scale drained lag pause resume

# 用 make scale API=4 WORKER=3 调整实例数，无需重新构建
scale:
	docker compose up -d --wait --no-build

# 等待任务队列清空，可用 time make drained 计时
drained:
	@until docker compose exec -T postgres psql -U $(FEED_DB_USER) -d $(FEED_DB_NAME) -Atc \
		"select count(*) from jobs where status <> 'dead'" | grep -qx 0; do sleep 0.5; done

# 查看主库发送和副本回放的进度差
lag:
	@docker compose exec -T postgres psql -U $(FEED_DB_USER) -d $(FEED_DB_NAME) -c "select state, \
		pg_wal_lsn_diff(sent_lsn, replay_lsn) as bytes_behind, replay_lag from pg_stat_replication"

# 暂停副本回放，仍然接收日志。用 make resume 恢复
pause:
	@docker compose exec -T replica psql -U $(FEED_DB_USER) -d $(FEED_DB_NAME) -Atc "select pg_wal_replay_pause()"
resume:
	@docker compose exec -T replica psql -U $(FEED_DB_USER) -d $(FEED_DB_NAME) -Atc "select pg_wal_replay_resume()"

.PHONY: hot

# 从 FROM 开始批量模拟两千个用户关注同一账号
FROM ?= 50000
hot:
	@docker compose exec -T postgres psql -U $(FEED_DB_USER) -d $(FEED_DB_NAME) -Atc \
		"select pg_stat_reset_single_table_counters('users'::regclass)" > /dev/null
	@docker compose exec -T postgres psql -U $(FEED_DB_USER) -d $(FEED_DB_NAME) -qc "with added as ( \
		insert into follows (follower_id, followee_id) \
		select g, 1 + (g * 7919) % 100000 from generate_series($(FROM), $(FROM) + 1999) g \
		where 1 + (g * 7919) % 100000 <> g on conflict do nothing returning followee_id) \
		update users set followers_count = followers_count + 1 where id in (select followee_id from added)"
	@sleep 1
	@docker compose exec -T postgres psql -U $(FEED_DB_USER) -d $(FEED_DB_NAME) -c "select n_tup_upd as updated, \
		n_tup_hot_upd as in_place from pg_stat_user_tables where relname = 'users'"

.PHONY: plan counts

# 对比执行计划的估算值和实际值，例如 make plan Q=posts U=1
plan:
	@docker compose exec -T postgres psql -U $(FEED_DB_USER) -d $(FEED_DB_NAME) -Aqt -v user=$(U) < db/explain/$(Q).sql \
		| sed -E 's/cost=[^ ]+ //; s/ width=[0-9]+//' \
		| grep -vE "Recheck|Heap Blocks|Index Cond|Filter|Planning|Sort Key|Bitmap Index|Heap Fetches"

# 检查生成的数据量、典型账号和数据指纹
counts:
	@docker compose exec -T postgres psql -U $(FEED_DB_USER) -d $(FEED_DB_NAME) \
		-c "select (select count(*) from users) as users, (select count(*) from follows) as follows, \
			(select count(*) from posts) as posts, \
			(select followers_count from users where id = 1) as user1_followers, \
			(select count(*) from posts where user_id = 1) as user1_posts, \
			(select followers_count from users where id = 16726) as quiet_followers" \
		-c "select (select md5(string_agg(user_id || ' ' || created_at, ',' order by id)) from posts) \
			as posts_md5, (select md5(string_agg(follower_id || ' ' || followee_id, ',' \
			order by follower_id, followee_id)) from follows) as follows_md5"

.PHONY: web web-dev

# Nginx 直接挂载 web/dist。首次启动或前端有改动时自动构建，make web 可强制重建。
web web/dist/index.html: web/index.html web/package.json web/package-lock.json web/vite.config.ts \
		$(wildcard web/tsconfig*.json) $(shell find web/src web/public -type f)
	cd web && npm ci && npm run build
	@chmod -R a+rX web/dist

# 本地开发端口为 5173，接口转发给网关
web-dev:
	cd web && npm run dev

# 在业务模块外编译固定版本的 MinIO 社区版
MINIO_VERSION := v0.0.0-20260212201848-7aac2a2c5b7c
MINIO_DIR := $(CURDIR)/bin/minio-image
.PHONY: minio minio-image

.env.minio:
	@umask 077; secret=$$(openssl rand -hex 24) && printf 'MINIO_ROOT_USER=feedlocal\nMINIO_ROOT_PASSWORD=%s\n' "$$secret" > $@

$(MINIO_DIR)/minio: deploy/minio.Dockerfile Makefile
	mkdir -p "$(MINIO_DIR)/rootfs/data" "$(MINIO_DIR)/rootfs/home/minio" "$(MINIO_DIR)/rootfs/tmp"
	CGO_ENABLED=0 GOBIN="$(MINIO_DIR)" go install -trimpath -ldflags="-s -w" github.com/minio/minio@$(MINIO_VERSION)

minio-image: .env.minio $(MINIO_DIR)/minio
	docker build -f deploy/minio.Dockerfile --build-arg VERSION=$(MINIO_VERSION) -t feed-minio:local "$(MINIO_DIR)"

minio: init minio-image
	docker compose up -d minio
	@curl --noproxy '*' -fs --retry 10 --retry-delay 1 --retry-all-errors --max-time 5 http://127.0.0.1:9000/minio/health/ready || \
		{ echo "MinIO is not ready. See docker compose logs minio." >&2; exit 1; }

.PHONY: test-minio
test-minio: minio
	@set -a; . ./.env.minio; set +a; TEST_MINIO_ENDPOINT=http://127.0.0.1:9000 go test -race -count=1 ./internal/platform/objectstore
