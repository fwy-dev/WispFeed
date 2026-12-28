#!/bin/sh
# 空副本先从主库复制数据
set -eu
if [ ! -s "$PGDATA/PG_VERSION" ]; then
  pg_basebackup -h postgres -U replicator -D "$PGDATA" -S replica -R
fi
exec docker-entrypoint.sh "$@"
