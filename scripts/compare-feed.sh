#!/usr/bin/env bash
# 在临时数据库与 Redis 上对照 SQL、全量重建与单次重建。
set -euo pipefail
cd "$(dirname "$0")/.."
pg=''
rd=''
cleanup() {
  if [[ -n "$pg" ]]; then docker rm -f "$pg" >/dev/null || true; fi
  if [[ -n "$rd" ]]; then docker rm -f "$rd" >/dev/null || true; fi
}
trap cleanup EXIT
FEED_DB_PASSWORD=$(openssl rand -hex 24)
export FEED_DB_USER=feed FEED_DB_PASSWORD FEED_EXPERIMENT=1 GOWORK=off
pg=$(docker run --rm -d -p 127.0.0.1::5432 -e POSTGRES_USER=feed -e POSTGRES_PASSWORD="$FEED_DB_PASSWORD" postgres:17-alpine)
rd=$(docker run --rm -d -p 127.0.0.1::6379 redis:8-alpine)
pg_addr=$(docker port "$pg" 5432/tcp)
rd_addr=$(docker port "$rd" 6379/tcp)
export TEST_POSTGRES_PORT="${pg_addr##*:}" TEST_REDIS_PORT="${rd_addr##*:}"
[[ "$TEST_POSTGRES_PORT" =~ ^[0-9]+$ && "$TEST_REDIS_PORT" =~ ^[0-9]+$ ]] || exit 1
for i in {1..45}; do
  if docker exec "$pg" pg_isready -q -h 127.0.0.1 -U feed && docker exec "$rd" redis-cli ping | grep -q PONG; then break; fi
  if [[ $i == 45 ]]; then echo 'Temporary database startup timed out' >&2; exit 1; fi
  sleep 1
done
go test -count=1 -v -run '^TestPullExperiment$' ./internal/timeline
