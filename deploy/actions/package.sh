#!/usr/bin/env bash
# 在干净的 GitHub Runner 上构建。只把运行镜像和公开网页交给部署步骤。
set -euo pipefail
: "${GITHUB_SHA:?缺少提交号}" "${RUNNER_TEMP:?缺少临时目录}"
[[ $GITHUB_SHA =~ ^[0-9a-f]{40}$ ]]
test "$(git rev-parse HEAD)" = "$GITHUB_SHA"
out="$RUNNER_TEMP/wispfeed"
mkdir "$out"
(cd web && npm ci && npm run build)
test -s web/dist/index.html
tar -czf "$out/web.tar.gz" -C web/dist .

api="wispfeed/api:$GITHUB_SHA"
worker="wispfeed/worker:$GITHUB_SHA"
label="org.opencontainers.image.revision=$GITHUB_SHA"
docker build --label "$label" -t "$api" .
docker build --label "$label" --target worker -t "$worker" .
docker save "$api" "$worker" | gzip -1 > "$out/images.tar.gz"
(cd "$out" && sha256sum images.tar.gz web.tar.gz > SHA256SUMS)
