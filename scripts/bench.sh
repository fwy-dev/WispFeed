#!/usr/bin/env bash
# 所有操作固定项目、文件和环境，避免继承开发库地址、Compose 覆盖文件和 JWT。
set -euo pipefail
cd "$(dirname "$0")/.."
umask 077
# 不使用默认 .env、COMPOSE_FILE 或来自终端的密钥覆盖。
docker_local() {
    env -i HOME="$HOME" PATH="$PATH" docker "$@"
}
fail() { echo "压测环境：$*" >&2; exit 1; }
scale=${BENCH_SCALE:-}
users=${BENCH_USERS:-}
seed_val=${BENCH_SEED:-1}
big_threshold=${BENCH_BIG_THRESHOLD:-0}
media_images=${BENCH_MEDIA_IMAGES:-6}
media_videos=${BENCH_MEDIA_VIDEOS:-2}

validate_seed_args() {
    if [[ -n $scale ]]; then
        case "$scale" in
            small|medium|large) ;;
            *) fail "BENCH_SCALE 仅支持 small、medium 或 large。" ;;
        esac
    fi
    if [[ -n $users ]]; then
        [[ $users =~ ^[1-9][0-9]{3,5}$ && $users -le 100000 ]] || fail "BENCH_USERS 必须在 1000 到 100000 之间。"
    elif [[ -z $scale ]]; then
        users=1000
    fi
    [[ $seed_val =~ ^[0-9]+$ ]] || fail "BENCH_SEED 必须是非负整数。"
    [[ $big_threshold =~ ^[0-9]+$ ]] || fail "BENCH_BIG_THRESHOLD 必须是非负整数。"
    [[ $media_images =~ ^[0-9]+$ && $media_videos =~ ^[0-9]+$ ]] || fail "BENCH_MEDIA_IMAGES 和 BENCH_MEDIA_VIDEOS 必须是非负整数。"
}

seed_flags() {
    local -a args=("--seed=$seed_val" "--media-images=$media_images" "--media-videos=$media_videos")
    [[ -n $scale ]] && args+=("--scale=$scale")
    [[ -n $users ]] && args+=("--users=$users")
    [[ $big_threshold -gt 0 ]] && args+=("--big-threshold=$big_threshold")
    [[ ${BENCH_SKIP_REDIS:-0} == 1 ]] && args+=("--skip-redis")
    printf '%s\n' "${args[@]}"
}

scenario_script() {
    case "${1^^}" in
        S01) echo "/scripts/scenarios/s01_feed_browse.js" ;;
        S02) echo "/scripts/scenarios/s02_feed_cold.js" ;;
        S03) echo "/scripts/scenarios/s03_feed_hot.js" ;;
        S04) echo "/scripts/scenarios/s04_celebrity_fanout.js" ;;
        S05) echo "/scripts/scenarios/s05_celebrity_burst.js" ;;
        S06) echo "/scripts/scenarios/s06_normal_posting.js" ;;
        S07) echo "/scripts/scenarios/s07_hot_post_likes.js" ;;
        S08) echo "/scripts/scenarios/s08_mixed_workload.js" ;;
        S08_LEGACY) echo "/scripts/scenarios/s08_legacy_mix.js" ;;
        S09) echo "/scripts/scenarios/s09_recommend_seen.js" ;;
        S10) echo "/scripts/scenarios/s10_direct_messages.js" ;;
        *) fail "未知场景 $1，当前支持 S01 至 S10 及 S08_LEGACY。" ;;
    esac
}

if [[ $1 == dry-run ]]; then
    validate_seed_args
    mapfile -t flags < <(seed_flags)
    go run ./cmd/seed --dry-run "${flags[@]}"
    exit 0
fi

if [[ $1 == seed ]]; then
    [[ ${RESET_CONFIRMED:-} == feed_bench ]] || fail "未明确确认重置，未执行任何造数操作。"
    validate_seed_args
fi
mkdir -p .bench/{load,results/protected,results/capacity,seed}
exec 9>.bench/lock
flock -n 9 || fail "另一个压测命令正在运行。"
envfile=.bench/bench.env
if [[ $1 == up && ! -e $envfile ]]; then
    volumes=$(docker_local volume ls -q --filter name=^feed_bench_)
    if [[ -n $volumes ]]; then
        fail "发现已有压测卷，请恢复原 .bench/bench.env，不能重新生成。"
    fi
    for key in DB_PASSWORD REPLICA_PASSWORD MQ_PASSWORD MINIO_PASSWORD GRAFANA_PASSWORD JWT SEED_PASSWORD MARKER; do
        secret=$(openssl rand -hex 32)
        printf 'BENCH_%s=%s\n' "$key" "$secret"
    done > "$envfile.tmp"
    mv "$envfile.tmp" "$envfile"
fi
[[ -s $envfile ]] || fail "请先执行 make bench-up。"

dc() {
    docker_local compose -p feed_bench --env-file "$envfile" -f compose.bench.yml "$@" </dev/null
}
tool() {
    dc run --rm --no-deps -T --user "$(id -u):$(id -g)" tools "$@"
}
sql() {
    dc exec -T bench-postgres psql -XAt -v ON_ERROR_STOP=1 -U bench_owner -d feed_bench -c "$1"
}
probe() {
    curl --noproxy '*' -fsS --max-time 5 "http://127.0.0.1:$1"
}
check() {
    local ids
    ids=$(dc ps --all -q)
    [[ -n $ids ]] || fail "没有运行中的压测环境。"
    # IDs 全部来自固定项目，不检查或改动开发服务。
    docker_local inspect $ids | python3 scripts/bench-check.py "$@"
    tool /seed --check
    [[ $(sql "select count(*) from pg_stat_replication where usename='bench_replica' and state='streaming'") == 1 ]] || fail "副本未在流式复制。"
    [[ $(sql 'select dirty from schema_migrations') == f ]] || fail "数据库迁移未完成。"
    [[ $(dc exec -T redis redis-cli ping) == PONG ]] || fail "Redis 不可用。"
    dc exec -T redis wget -T 5 -qO- http://minio:9000/minio/health/ready
    probe '18080/explore?limit=1' >/dev/null
    probe '13000/api/health' >/dev/null
    # 四条业务队列都应有消费者，避免将 Worker 已降级为本地模式误判为成功。
    dc exec -T rabbitmq rabbitmqctl -q list_queues name consumers |
        awk '$1 ~ /^(feed\.fanout|notify\.(like|follow|comment))\.q$/ && $2+0>0 {n++} END {exit n!=4}' ||
        fail "RabbitMQ 消费者未全部就绪。"
    echo "feed_bench 检查通过，主从复制、Redis、MinIO、网关、两个 API、Worker、MQ 与监控均已就绪。"
}
start() {
    dc up -d --no-build --wait --wait-timeout 180
}

wait_async_drain() {
    local deadline=$(($(date +%s) + 20))
    while [[ $(date +%s) -lt $deadline ]]; do
        local pending_jobs pending_deltas mq_msgs
        pending_jobs=$(sql "select count(*) from jobs where status <> 'dead'")
        pending_deltas=$(sql "select count(*) from like_deltas")
        mq_msgs=$(dc exec -T rabbitmq rabbitmqctl -q list_queues name messages | awk '{t+=$2} END {print t+0}')
        if [[ $pending_jobs == 0 && $pending_deltas == 0 && $mq_msgs == 0 ]]; then
            return 0
        fi
        sleep 1
    done
}

env_get() {
    local key=$1 def=$2
    local val
    val=$(grep -E "^${key}=" "$envfile" 2>/dev/null | tail -n1 | cut -d= -f2- || true)
    echo "${val:-$def}"
}

env_set() {
    local key=$1 val=$2
    local tmp="${envfile}.tmp"
    grep -v -E "^${key}=" "$envfile" > "$tmp" || true
    printf '%s=%s\n' "$key" "$val" >> "$tmp"
    mv "$tmp" "$envfile"
}

current_limit_mode() {
    env_get BENCH_LIMIT_MODE protected
}

current_limit_desc() {
    local mode ipm ipb upm upb
    mode=$(current_limit_mode)
    ipm=$(env_get BENCH_IP_PER_MINUTE 3000)
    ipb=$(env_get BENCH_IP_BURST 100)
    upm=$(env_get BENCH_USER_PER_MINUTE 60)
    upb=$(env_get BENCH_USER_BURST 20)
    if [[ $mode == capacity ]]; then
        echo "容量模式（capacity · IP ${ipm}/min 突发 ${ipb}, User ${upm}/min 突发 ${upb}）"
    else
        echo "保护模式（protected · IP ${ipm}/min 突发 ${ipb}, User ${upm}/min 突发 ${upb}）"
    fi
}

verify_business() {
    local run_id=${1:-}
    local stats_file=${2:-}
    local subdir=${3:-}
    local likes_mismatch pending_deltas comments_mismatch replies_mismatch dup_idem jobs_waiting jobs_running jobs_dead dm_violations mq_msgs

    read -r likes_mismatch pending_deltas comments_mismatch replies_mismatch dup_idem jobs_waiting jobs_running jobs_dead dm_violations < <(
        sql "with lc as (select post_id, count(*) as n from likes group by post_id),
                  ld as (select post_id, sum(delta) as d from like_deltas group by post_id),
                  cc as (select post_id, count(*) as n from comments group by post_id),
                  rc as (select root_id, count(*) as n from comments where root_id is not null group by root_id)
        select
            (select count(*) from posts p left join lc on lc.post_id = p.id left join ld on ld.post_id = p.id
             where p.likes_count <> coalesce(lc.n, 0) - coalesce(ld.d, 0)),
            (select count(*) from like_deltas),
            (select count(*) from posts p left join cc on cc.post_id = p.id
             where p.comments_count <> coalesce(cc.n, 0)),
            (select count(*) from comments c left join rc on rc.root_id = c.id
             where c.reply_count <> coalesce(rc.n, 0)),
            (select count(*) from (select user_id, client_request_id from posts where client_request_id is not null group by user_id, client_request_id having count(*) > 1) d),
            (select count(*) from jobs where status = 'waiting'),
            (select count(*) from jobs where status = 'running'),
            (select count(*) from jobs where status = 'dead'),
            (select count(*) from (
                select sender_id, recipient_id from direct_messages dm
                where not (
                    exists (select 1 from follows f1 where f1.follower_id = dm.sender_id and f1.followee_id = dm.recipient_id)
                    and exists (select 1 from follows f2 where f2.follower_id = dm.recipient_id and f2.followee_id = dm.sender_id)
                )
                group by sender_id, recipient_id having count(*) > 1
            ) v)" | tr '|' ' '
    )
    mq_msgs=$(dc exec -T rabbitmq rabbitmqctl -q list_queues name messages | awk '{t+=$2} END {print t+0}')

    local tmp_json
    tmp_json=$(mktemp .bench/results/.verify-XXXXXX.json)
    python3 - "$tmp_json" "$likes_mismatch" "$pending_deltas" "$comments_mismatch" "$replies_mismatch" "$dup_idem" "$jobs_waiting" "$jobs_running" "$jobs_dead" "$dm_violations" "$mq_msgs" "$stats_file" <<'PY'
import json, pathlib, sys
out = pathlib.Path(sys.argv[1])
vals = [int(x) for x in sys.argv[2:12]]
stats_file = sys.argv[12]
resources = {}
if stats_file and pathlib.Path(stats_file).exists():
    for line in pathlib.Path(stats_file).read_text(encoding="utf-8").splitlines():
        parts = line.split("|")
        if len(parts) != 3:
            continue
        name, cpu_s, mem = parts[0].strip(), parts[1].strip().rstrip("%"), parts[2].strip()
        try:
            cpu = float(cpu_s)
        except ValueError:
            cpu = 0.0
        cur = resources.get(name)
        if cur is None:
            resources[name] = {"name": name, "max_cpu": cpu, "mem_usage": mem}
        else:
            if cpu > cur["max_cpu"]:
                cur["max_cpu"] = cpu
            cur["mem_usage"] = mem
payload = {
    "likes_mismatch": vals[0],
    "pending_like_deltas": vals[1],
    "comments_mismatch": vals[2],
    "replies_mismatch": vals[3],
    "duplicate_idempotency": vals[4],
    "jobs_waiting": vals[5],
    "jobs_running": vals[6],
    "jobs_dead": vals[7],
    "dm_stranger_violations": vals[8],
    "mq_messages": vals[9],
    "resources": sorted(resources.values(), key=lambda x: x["name"]),
}
out.write_text(json.dumps(payload, ensure_ascii=False, indent=2), encoding="utf-8")
PY
    local rc=0
    if [[ -n $run_id ]]; then
        python3 scripts/bench-verify.py verify "$tmp_json" "$run_id" "$subdir" || rc=$?
    else
        python3 scripts/bench-verify.py verify "$tmp_json" || rc=$?
    fi
    rm -f "$tmp_json"
    return "$rc"
}

run_one_scenario() {
    local scenario=${1^^}
    local rate=$2
    local warmup=$3
    local duration=$4
    local run_id=$5
    local script
    script=$(scenario_script "$scenario")
    local cache_mode=${BENCH_CACHE_MODE:-hot}
    [[ ${cache_mode,,} == hot || ${cache_mode,,} == cold ]] || fail "缓存模式仅支持 hot 或 cold。"
    if [[ $scenario == S04 && ${cache_mode,,} == cold && ! $warmup =~ ^0(s|ms|m|h)?$ ]]; then
        fail "S04 冷启动不能预热同一批探针账号，请设置 BENCH_WARMUP=0s。"
    fi
    local active_limit_mode
    active_limit_mode=$(current_limit_mode)
    if [[ -n ${BENCH_LIMIT_MODE:-} && ${BENCH_LIMIT_MODE,,} != "$active_limit_mode" ]]; then
        fail "当前隔离环境处于 ${active_limit_mode} 模式，与请求的 BENCH_LIMIT_MODE=${BENCH_LIMIT_MODE} 不一致；请先执行 make bench-profile BENCH_LIMIT_MODE=${BENCH_LIMIT_MODE,,}。"
    fi
    local limit_desc
    limit_desc=$(current_limit_desc)

    check --dataset
    tool /loadtokens
    # 角色由当前主库决定，不能按用户编号猜测粉丝或普通作者。
    if [[ $scenario == S05 || $scenario == S06 ]]; then
        local threshold
        threshold=$(env_get BENCH_BIG_ACCOUNT 1000)
        [[ $threshold =~ ^[1-9][0-9]*$ ]] || fail "大 V 阈值无效。"
        sql "select json_build_object(
                'fans', (select json_agg(follower_id order by follower_id) from follows where followee_id=1),
                'authors', (select json_agg(id order by id) from users where followers_count < $threshold
                    and id <= (select max(id)-6 from users)))" > .bench/load/roles.json
    fi

    # 只清理时间线和作者缓存，保留已读记录、热榜和限流状态。
    if [[ $scenario == S02 || ( $scenario == S04 && ${cache_mode,,} == cold ) ]]; then
        dc exec -T redis sh -ec '
            for pattern in "timeline:*" "author:posts:*"; do
                redis-cli --scan --pattern "$pattern" | xargs -r -n 100 redis-cli UNLINK >/dev/null
            done'
    fi

    # 后台采样被测服务与压测客户端（k6）的资源占用，异常或中断时保证回收进程与临时文件。
    local stats_file sampler_pid=""
    stats_file=$(mktemp .bench/results/.stats-XXXXXX.log)
    cleanup_sampler() {
        if [[ -n ${sampler_pid:-} ]]; then
            kill "$sampler_pid" >/dev/null 2>&1 || true
            wait "$sampler_pid" >/dev/null 2>&1 || true
            sampler_pid=""
        fi
    }
    trap 'cleanup_sampler; rm -f "$stats_file"' EXIT INT TERM
    (
        while true; do
            docker_local stats --no-stream --format '{{.Name}}|{{.CPUPerc}}|{{.MemUsage}}' \
                $(docker_local ps -q --filter label=com.docker.compose.project=feed_bench) \
                >> "$stats_file" 2>/dev/null || true
            sleep 2
        done
    ) &
    sampler_pid=$!

    local k6_rc=0
    dc run --rm --no-deps -T --user "$(id -u):$(id -g)" \
        -e RUN_ID="$run_id" \
        -e BENCH_LIMIT_MODE="$active_limit_mode" \
        -e BENCH_LIMIT_DESC="$limit_desc" \
        -e BENCH_RESULTS_SUBDIR="$active_limit_mode" \
        -e BENCH_RATE="$rate" \
        -e BENCH_WARMUP="$warmup" \
        -e BENCH_DURATION="$duration" \
        -e BENCH_CACHE_MODE="$cache_mode" \
        -e BENCH_HOT_USERS="${BENCH_HOT_USERS:-120}" \
        -e BENCH_TARGET_POST="${BENCH_TARGET_POST:-0}" \
        -e BENCH_PUBLISH_INTERVAL="${BENCH_PUBLISH_INTERVAL:-3}" \
        k6 run -q "$script" || k6_rc=$?

    cleanup_sampler

    if [[ $scenario =~ ^S0[5678] || $scenario == S10 ]]; then
        wait_async_drain
    fi

    local verify_rc=0
    verify_business "$run_id" "$stats_file" "$active_limit_mode" || verify_rc=$?
    rm -f "$stats_file"
    trap - EXIT INT TERM

    echo "中文报告：.bench/results/${active_limit_mode}/${run_id}.md"
    echo "原始数据：.bench/results/${active_limit_mode}/${run_id}.json"
    if [[ $k6_rc -ne 0 ]]; then return "$k6_rc"; fi
    return "$verify_rc"
}

# 网页任务与命令行任务不能同时修改同一套压测数据。
case "$1" in
    ops-off) dc --profile ops rm -sf ops; exit 0 ;;
    check|ops) ;;
    *)
        [[ -z $(docker_local ps -q --filter label=com.docker.compose.project=feed_bench --filter label=com.docker.compose.service=ops) ]] ||
            fail "网页执行器正在运行。请先确认任务结束，断开管理 API 后执行 bash scripts/bench.sh ops-off。"
        ;;
esac
case "$1" in
    ops)
        check
        token=$(sed -n 's/^OPS_RUNNER_TOKEN=//p' .env)
        [[ $token =~ ^[0-9a-f]{48}$ ]] || fail "请先执行 make init。"
        if ! grep -q '^BENCH_BIG_ACCOUNT=' "$envfile"; then
            # 新建环境按 small 的默认阈值启动，已有数据集保持原配置。
            env_set BENCH_BIG_ACCOUNT 80
            start
        fi
        env -i HOME="$HOME" PATH="$PATH" OPS_RUNNER_TOKEN="$token" docker compose \
            -p feed_bench --env-file "$envfile" -f compose.bench.yml up -d --build --no-deps --wait ops
        ;;
    up)
        if ! docker_local image inspect feed-minio:local >/dev/null 2>&1; then
            make --no-print-directory "$PWD/bin/minio-image/minio"
            docker_local build -t feed-minio:local -f deploy/minio.Dockerfile bin/minio-image
        fi
        docker_local image inspect grafana/k6:2.4.0 >/dev/null 2>&1 || dc pull k6
        dc build api worker tools
        # 在 API 自动执行版本迁移之前，先用专用工具只读核对实际目标。
        dc up -d --no-build --wait --wait-timeout 120 bench-postgres
        tool /seed --check
        start
        check
        ;;
    check) check ;;
    seed)
        check
        # 不删除消息。旧任务未消费完成时拒绝重用账号 ID。
        trap 'start' EXIT
        dc stop nginx api worker
        dc exec -T rabbitmq rabbitmqctl -q list_queues name messages |
            awk '$2 ~ /^[0-9]+$/ {n++; total+=$2} END {exit !(n>=5 && total==0)}' ||
            fail "MQ 未清空或无法核实，请先检查积压和死信。"
        # Redis 没有持久化，先重启并等待就绪，以免新数据复用旧时间线或未读缓存。
        dc restart redis
        dc up -d --no-build --wait --wait-timeout 30 redis
        mapfile -t flags < <(seed_flags)
        tool /seed --reset=feed_bench --summary-out=/seed-out/latest.json "${flags[@]}"
        # 以生成器实际选用的阈值为准，避免 small 和 medium 的探针全部落到普通路径。
        threshold=$(python3 -c 'import json; print(int(json.load(open(".bench/seed/latest.json"))["big_threshold"]))')
        [[ $threshold =~ ^[1-9][0-9]*$ ]] || fail "大 V 阈值无效。"
        env_set BENCH_BIG_ACCOUNT "$threshold"
        trap - EXIT
        start
        check
        ;;
    profile)
        target=${BENCH_LIMIT_MODE:-}
        case "${target,,}" in
            protected)
                env_set BENCH_LIMIT_MODE protected
                env_set BENCH_IP_PER_MINUTE 3000
                env_set BENCH_IP_BURST 100
                env_set BENCH_USER_PER_MINUTE 60
                env_set BENCH_USER_BURST 20
                ;;
            capacity)
                ipm=${BENCH_IP_PER_MINUTE:-120000}
                ipb=${BENCH_IP_BURST:-5000}
                upm=${BENCH_USER_PER_MINUTE:-6000}
                upb=${BENCH_USER_BURST:-500}
                for v in "$ipm" "$ipb" "$upm" "$upb"; do
                    [[ $v =~ ^[1-9][0-9]*$ ]] || fail "限流参数必须为正整数：$v"
                done
                env_set BENCH_LIMIT_MODE capacity
                env_set BENCH_IP_PER_MINUTE "$ipm"
                env_set BENCH_IP_BURST "$ipb"
                env_set BENCH_USER_PER_MINUTE "$upm"
                env_set BENCH_USER_BURST "$upb"
                ;;
            *)
                echo "当前限流模式：$(current_limit_desc)"
                echo "切换方式：make bench-profile BENCH_LIMIT_MODE=protected 或 capacity"
                exit 0
                ;;
        esac
        dc up -d --no-build --wait --wait-timeout 120 api
        check
        echo "已切换隔离压测环境为：$(current_limit_desc)"
        ;;
    tokens)
        tool /loadtokens
        echo '短效令牌已写入 .bench/load/tokens.json。'
        ;;
    smoke|load)
        [[ -z ${S:-} ]] || fail "当前仅提供有界读请求检查，中文场景压测请使用 make bench-run BENCH_SCENARIO=S01。"
        requests=${BENCH_REQUESTS:-5}
        [[ $requests =~ ^[1-9][0-9]{0,2}$ ]] || fail "BENCH_REQUESTS 必须在 1 到 999 之间。"
        check
        if [[ $1 == load ]]; then tool /loadtokens; fi
        dc run --rm --no-deps -T --user "$(id -u):$(id -g)" k6 run -q -e MODE="$1" -e REQUESTS="$requests" /scripts/check.js
        ;;
    run)
        scenario=${BENCH_SCENARIO:-S01}
        rate=${BENCH_RATE:-10}
        warmup=${BENCH_WARMUP:-0s}
        duration=${BENCH_DURATION:-15s}
        repeats=${BENCH_REPEATS:-1}
        [[ $rate =~ ^[1-9][0-9]{0,4}$ ]] || fail "BENCH_RATE 必须是正整数。"
        [[ $repeats =~ ^[1-9][0-9]?$ ]] || fail "BENCH_REPEATS 必须在 1 到 99 之间。"
        stamp=$(date -u +%Y%m%dT%H%M%SZ)
        for rep in $(seq 1 "$repeats"); do
            run_id="${scenario,,}-r${rate}-${stamp}-n${rep}"
            echo ">>> 开始执行 ${scenario^^} 第 ${rep}/${repeats} 轮（速率 ${rate} 次迭代/秒，预热 ${warmup}，稳态 ${duration}）"
            run_one_scenario "$scenario" "$rate" "$warmup" "$duration" "$run_id"
        done
        ;;
    ladder)
        scenario=${BENCH_SCENARIO:-S01}
        rates=${BENCH_RATES:-"5 10 25 50"}
        warmup=${BENCH_WARMUP:-0s}
        duration=${BENCH_DURATION:-20s}
        rest=${BENCH_REST:-5}
        active_limit_mode=$(current_limit_mode)
        stamp=$(date -u +%Y%m%dT%H%M%SZ)
        run_ids=()
        for rate in $rates; do
            [[ $rate =~ ^[1-9][0-9]{0,4}$ ]] || fail "BENCH_RATES 包含非法速率：$rate"
            run_id="ladder-${scenario,,}-r${rate}-${stamp}"
            echo ">>> 阶梯压测 ${scenario^^} [${active_limit_mode}]：${rate} 次迭代/秒（预热 ${warmup}，稳态 ${duration}）"
            run_one_scenario "$scenario" "$rate" "$warmup" "$duration" "$run_id"
            run_ids+=("$run_id")
            sleep "$rest"
        done
        out_md=".bench/results/${active_limit_mode}/ladder-${scenario,,}-${stamp}.md"
        python3 scripts/bench-verify.py ladder-summary "$active_limit_mode" "$out_md" "${run_ids[@]}"
        ;;
    verify)
        check
        verify_business
        ;;
    report)
        python3 scripts/bench-verify.py report
        ;;
    down) dc down ;;
    *) fail "未知命令" ;;
esac
