#!/bin/sh
set -eu
if [ ! -s "$PGDATA/PG_VERSION" ]; then
    pg_basebackup -h bench-postgres -U bench_replica -D "$PGDATA" -S bench_replica -R
fi
exec docker-entrypoint.sh "$@"
