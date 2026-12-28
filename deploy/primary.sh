#!/bin/sh
# 只初始化空数据卷，凭据不进入 psql 命令行。
set -eu
echo 'host replication replicator 172.30.0.0/24 scram-sha-256' >> "$PGDATA/pg_hba.conf"
psql -X -v ON_ERROR_STOP=1 -U "$POSTGRES_USER" -d "$POSTGRES_DB" <<'SQL'
\getenv replica_password REPLICA_PASSWORD
CREATE ROLE replicator WITH REPLICATION LOGIN PASSWORD :'replica_password';
SELECT pg_create_physical_replication_slot('replica');
SELECT pg_reload_conf();
SQL
