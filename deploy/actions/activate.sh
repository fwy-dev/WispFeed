#!/usr/bin/env bash
# 让更新独立于 SSH 连接执行，成功与失败均将本次结果返回给 Actions。
set -euo pipefail
[[ $# == 2 && $1 =~ ^[a-f0-9]{40}$ && $2 =~ ^[a-f0-9]{64}$ ]] || exit 2
umask 077
log=$(mktemp /run/wispfeed-release-XXXXXXXX)
trap 'cat "$log"; rm -f "$log"' EXIT
systemd-run --quiet --wait --collect --unit=wispfeed-release \
  --property="StandardOutput=append:$log" --property=StandardError=inherit \
  /usr/local/sbin/wispfeed-release "$1" "$2"
