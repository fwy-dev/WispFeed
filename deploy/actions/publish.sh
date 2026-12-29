#!/usr/bin/env bash
set -euo pipefail
: "${DEPLOY_HOST:?}" "${DEPLOY_KEY:?}" "${RUNNER_TEMP:?}"
[[ $GITHUB_SHA =~ ^[0-9a-f]{40}$ && $DEPLOY_HOST =~ ^[a-zA-Z0-9.-]+$ ]]
# 支持从 GitHub Variables 填写主机公钥，同时兼容已有的 known_hosts 密文。
[[ ${DEPLOY_USER:-wispdeploy} == wispdeploy ]] || { echo '请使用专用发布用户 wispdeploy'; exit 1; }
if [[ -n ${SSH_HOST_KEY:-} ]]; then
  SSH_HOST_KEY=$(printf "%s" "$SSH_HOST_KEY" | tr -d "\r\n" | sed "s/^[[:blank:]]*//;s/[[:blank:]]*$//")
  [[ $SSH_HOST_KEY =~ ^ssh-ed25519[[:blank:]][A-Za-z0-9+/=]+$ ]] || { echo '主机公钥格式错误'; exit 1; }
  DEPLOY_KNOWN_HOSTS="$DEPLOY_HOST $SSH_HOST_KEY"
fi
: "${DEPLOY_KNOWN_HOSTS:?缺少服务器主机公钥}"
check_main() {
  local head
  head=$(curl -fsS --retry 3 -H "Authorization: Bearer $GH_TOKEN" \
    "$GITHUB_API_URL/repos/$GITHUB_REPOSITORY/git/ref/heads/main" | jq -er .object.sha)
  if [[ $head != "$GITHUB_SHA" ]]; then
    echo "main 已更新，跳过旧提交 $GITHUB_SHA"
    exit 0
  fi
}
check_main
umask 077
auth=$(mktemp -d)
trap 'rm -f "$auth/key" "$auth/hosts"; rmdir "$auth"' EXIT
printf '%s\n' "$DEPLOY_KEY" | tr -d '\r' > "$auth/key"
printf '%s\n' "$DEPLOY_KNOWN_HOSTS" | tr -d '\r' > "$auth/hosts"
unset DEPLOY_KEY DEPLOY_KNOWN_HOSTS
opts=(-o IPQoS=none -i "$auth/key" -o IdentitiesOnly=yes -o BatchMode=yes -o StrictHostKeyChecking=yes
      -o UserKnownHostsFile="$auth/hosts" -o ConnectTimeout=15 -o ServerAliveInterval=10)
target="${DEPLOY_USER:-wispdeploy}@$DEPLOY_HOST"
cd "$RUNNER_TEMP/wispfeed"
digest=$(sha256sum SHA256SUMS | cut -d' ' -f1)
rsync -rt --checksum --partial --timeout=120 -e "ssh ${opts[*]}" images.tar.gz web.tar.gz SHA256SUMS "$target:./"
check_main
ssh "${opts[@]}" "$target" "publish $GITHUB_SHA $digest"
