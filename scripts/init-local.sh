#!/usr/bin/env bash
# 仅为本地 Compose 准备凭据。保留已有配置，避免重复启动使数据卷与密码失配。
set -euo pipefail
cd "$(dirname "$0")/.."
umask 077
exec 9>>.env
flock 9
for key in FEED_DB_PASSWORD REPLICA_PASSWORD FEED_MQ_PASSWORD GRAFANA_ADMIN_PASSWORD OPS_RUNNER_TOKEN; do
    if grep -Eq "^[[:space:]]*${key}=" .env; then
        continue
    fi
    value=$(openssl rand -hex 24)
    if [[ -s .env && -n $(tail -c 1 .env) ]]; then printf '\n' >&9; fi
    printf '%s=%s\n' "$key" "$value" >&9
done
chmod 600 .env
