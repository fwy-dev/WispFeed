#!/bin/sh
# 仅在首次初始化空数据卷时执行。标记不属于业务迁移，已有卷不会被自动认领。
set -eu
echo 'host replication bench_replica 172.29.43.0/24 scram-sha-256' >> "$PGDATA/pg_hba.conf"
psql -v ON_ERROR_STOP=1 -U "$POSTGRES_USER" -d "$POSTGRES_DB" <<'SQL'
\getenv replica_password REPLICA_PASSWORD
\getenv marker BENCH_MARKER
CREATE ROLE bench_replica WITH REPLICATION LOGIN PASSWORD :'replica_password';
SELECT pg_create_physical_replication_slot('bench_replica');
CREATE SCHEMA bench_guard;
CREATE TABLE bench_guard.identity (
    name text PRIMARY KEY CHECK (name = 'feed_bench'),
    marker text NOT NULL CHECK (marker ~ '^[0-9a-f]{64}$')
);
INSERT INTO bench_guard.identity VALUES ('feed_bench', :'marker');
CREATE EXTENSION pg_stat_statements;
SQL
