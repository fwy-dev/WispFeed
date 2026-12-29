#!/usr/bin/env bash
# ECS 上的固定发布入口。仅接受提交号和包清单摘要，不执行上传的脚本。
set -euo pipefail
umask 077
export PATH=/usr/sbin:/usr/bin:/sbin:/bin
[[ $# == 2 && $1 =~ ^[a-f0-9]{40}$ && $2 =~ ^[a-f0-9]{64}$ ]] || exit 2
revision=$1
digest=$2
cd /opt/wispfeed
exec 9>.update.lock
flock -n 9 || { echo '已有发布任务运行中'; exit 1; }
dc() { docker compose -f compose.prod.yml "$@"; }
pg() { dc exec -T postgres sh -c 'exec "$@" -U "$POSTGRES_USER" -d "$POSTGRES_DB"' sh "$@"; }
schema() { pg psql -XqAt -v ON_ERROR_STOP=1 -c 'select version,dirty from schema_migrations'; }
start_apps() {
  dc up -d --no-build --no-deps --pull never --wait --wait-timeout 100 api &&
  dc up -d --no-build --no-deps --pull never --wait --wait-timeout 80 worker
}
check_api() {
  curl --noproxy '*' -fsS --retry 8 --retry-all-errors --retry-delay 2 --max-time 6 \
    'http://127.0.0.1:8088/api/explore?limit=1' -o /dev/null
}
dc config --quiet
db=$(dc ps -q postgres)
test "$(docker inspect -f '{{index .Config.Labels "com.docker.compose.project.working_dir"}}' "$db")" = "$PWD"
test -s web/dist/index.html
previous=$(schema)
[[ $previous =~ ^[0-9]+\|f$ ]]
[[ $(df -Pk . | awk 'NR==2 {print $4}') -gt 1048576 ]] || { echo '剩余磁盘空间不足 1 GiB'; exit 1; }
mkdir -p releases
backup=$(mktemp -d "$PWD/releases/${revision:0:12}-XXXXXXXX")
echo "本次备份目录 $backup"
stage=$(mktemp -d "$backup/stage-XXXXXXXX")
switched=no
finish() {
  local status=$?
  trap - EXIT
  rm -rf -- "$stage"
  if ((status != 0)) && [[ $switched == yes ]]; then
    if [[ "$(schema)" == "$previous" ]]; then
      echo '迁移版本未变化，恢复前一版容器与入口页'
      install -m 644 "$backup/compose.prod.yml" compose.prod.yml
      install -m 644 "$backup/index.html" web/dist/index.html
      start_apps && check_api || echo '恢复失败，请检查容器日志'
    else
      echo '迁移状态已改变或数据库不可用，请人工检查。未自动回写数据库。'
    fi
  fi
  exit "$status"
}
trap finish EXIT

# 只复制固定的三个常规文件，避免接收路径或符号链接。
for file in images.tar.gz web.tar.gz SHA256SUMS; do
  src=/var/lib/wispfeed-ci/incoming/$file
  [[ -f $src && ! -L $src ]]
  install -m 600 "$src" "$stage/$file"
done
(
  cd "$stage"
  echo "$digest  SHA256SUMS" | sha256sum -c -
  sha256sum images.tar.gz web.tar.gz | cmp - SHA256SUMS
  python3 - <<'PY'
import tarfile
with tarfile.open("web.tar.gz") as archive:
    if any(not (m.isfile() or m.isdir()) for m in archive):
        raise SystemExit("网页包只能包含目录和文件")
    archive.extractall("web", filter="data")
PY
  test -s web/index.html
  docker load -i images.tar.gz
)
for name in api worker; do
  image="wispfeed/$name:$revision"
  [[ $(docker image inspect --format '{{index .Config.Labels "org.opencontainers.image.revision"}}' "$image") == "$revision" ]]
  [[ $(grep -Ec "^    image: wispfeed/$name:[0-9a-f]+$" compose.prod.yml) == 1 ]]
done

cp -p compose.prod.yml web/dist/index.html "$backup/"
pg pg_dump -Fc > "$backup/postgres.dump"
dc exec -T postgres pg_restore --list < "$backup/postgres.dump" > "$backup/contents"
grep -q 'TABLE DATA public users ' "$backup/contents"
sed -E "s#^(    image: wispfeed/(api|worker):)[0-9a-f]+\$#\\1$revision#" compose.prod.yml > "$stage/next.yml"
docker compose --project-directory "$PWD" -f "$stage/next.yml" config --quiet

# 保持同一个 Compose 项目和 Nginx 绑定目录，保留旧页面引用的哈希资源。
switched=yes
chmod --reference=compose.prod.yml "$stage/next.yml"
mv "$stage/next.yml" compose.prod.yml
start_apps
check_api
rsync -rtp --chmod=D755,F644 --exclude=/index.html "$stage/web/" web/dist/
# 先以 Nginx 的实际权限读取新入口引用的资源，避免 HTML 正常但脚本返回 403。
grep -Eq '/assets/[^"]+\.js"' "$stage/web/index.html"
grep -Eo '/assets/[a-zA-Z0-9_.-]+\.(js|css)|/(favicon\.(ico|svg)|apple-touch-icon\.png)' "$stage/web/index.html" |
  sort -u | while read -r path; do
    curl --noproxy '*' -fsS --max-time 10 "http://127.0.0.1:8088$path" | cmp - "$stage/web$path" || exit 1
  done
install -m 644 "$stage/web/index.html" web/dist/.index.next
mv web/dist/.index.next web/dist/index.html
curl --noproxy '*' -fsS --max-time 6 http://127.0.0.1:8088/ | cmp - "$stage/web/index.html"
test "$(dc ps -q postgres)" = "$db"
[[ $(schema) =~ ^[0-9]+\|f$ ]]
printf '%s\n' "$revision" > releases/current
echo "发布成功 $revision"
