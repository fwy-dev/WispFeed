#!/usr/bin/env bash
# 由服务器管理员执行一次，参数是仅供发布使用的 Ed25519 公钥文件。
set -euo pipefail
cd "$(dirname "$0")"
[[ $EUID == 0 && $# == 1 ]]
read -r type key _ < "$1"
[[ $type == ssh-ed25519 && $key =~ ^[a-zA-Z0-9+/=]+$ ]]
ssh-keygen -l -f "$1"
test -s /opt/wispfeed/compose.prod.yml
if ! test -x /usr/bin/rrsync; then
  apt-get update -qq
  apt-get install -y --no-install-recommends rsync
fi
test -x /usr/bin/rrsync
command -v visudo >/dev/null
home=/var/lib/wispfeed-ci
if ! id wispdeploy >/dev/null 2>&1; then
  useradd --system --create-home --home-dir "$home" --shell /bin/sh --user-group wispdeploy
fi
test "$(getent passwd wispdeploy | cut -d: -f6)" = "$home"
test "$(id -Gn wispdeploy)" = wispdeploy
install -d -o root -g root -m 755 "$home" "$home/.ssh"
install -d -o wispdeploy -g wispdeploy -m 700 "$home/incoming"
install -m 755 gateway.sh /usr/local/bin/wispfeed-gateway
install -m 755 release.sh /usr/local/sbin/wispfeed-release
install -m 755 activate.sh /usr/local/sbin/wispfeed-activate
echo 'wispdeploy ALL=(root) NOPASSWD: /usr/local/sbin/wispfeed-activate' > ./sudoers.wispfeed
visudo -cf ./sudoers.wispfeed
install -m 440 ./sudoers.wispfeed /etc/sudoers.d/wispfeed
entry="restrict,command=\"/usr/local/bin/wispfeed-gateway\" $type $key"
auth="$home/.ssh/authorized_keys"
touch "$auth"
if ! grep -qxF "$entry" "$auth"; then
  test ! -s "$auth" || { echo '已存在另一把部署密钥，请核对后再轮换'; exit 1; }
  printf '%s\n' "$entry" > "$auth"
fi
chmod 644 "$auth"
echo '部署入口已安装'
