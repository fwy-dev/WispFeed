#!/usr/bin/env bash
# 只对本机测试站使用。校验公开响应，无需登录或修改数据库。
set -euo pipefail
port=${1:-8088}
[[ $port =~ ^[0-9]{1,5}$ ]]
base="http://127.0.0.1:$port"
tmp=$(mktemp -d)
trap 'rm -rf -- "$tmp"' EXIT
get() {
  curl --noproxy '*' -fsS --max-time 10 -H 'Accept-Encoding: gzip' \
    -D "$tmp/headers" "$base$1" -o "$tmp/body"
}
header() { grep -Eiq "^$1" "$tmp/headers" || { cat "$tmp/headers"; exit 1; }; }
get /
header 'Cache-Control: no-cache'
header 'Content-Encoding: gzip'
asset=$(gzip -dc "$tmp/body" | grep -Eo '/assets/[a-zA-Z0-9_-]+\.js' | head -1)
test -n "$asset"
get "$asset"
header 'Content-Encoding: gzip'
header 'Vary: .*Accept-Encoding'
header 'Cache-Control: public, max-age=31536000, immutable'
gzip -t "$tmp/body"
printf 'JS 压缩前后大小（字节） '
gzip -dc "$tmp/body" | wc -c
wc -c < "$tmp/body"
get '/favicon.svg?v=2'
header 'Cache-Control: public, max-age=2592000, immutable'
get '/api/explore?limit=1'
header 'Content-Type: application/json'
status() { curl --noproxy '*' -sS --max-time 5 -o /dev/null -w '%{http_code}' "$@"; }
test "$(status "$base/api/admin/users")" = 401
test "$(status "$base/.env")" = 403
test "$(status "$base/example.bak")" = 403
test "$(status -X TRACE "$base/")" = 405
echo '网关检查通过'
