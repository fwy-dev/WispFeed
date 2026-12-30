#!/usr/bin/env bash
# 离线核对脚本与报告统计。假令牌只在临时目录中，容器无网络，无法向网关发请求。
set -euo pipefail
cd "$(dirname "$0")/.."
fixtures=$(mktemp -d)
trap 'rm -f "$fixtures/tokens.json" "$fixtures/roles.json"; rmdir "$fixtures"' EXIT
python3 - "$fixtures" <<'PY'
import json
import sys
from pathlib import Path

root = Path(sys.argv[1])
(root / "tokens.json").write_text(json.dumps(["offline"] * 1000))
(root / "roles.json").write_text(json.dumps({"fans": [2], "authors": [80]}))
PY
docker run --rm --network none --user "$(id -u):$(id -g)" \
    -v "$PWD/deploy/bench:/scripts:ro" -v "$fixtures:/load:ro" \
    --entrypoint sh grafana/k6:2.4.0 -ec '
        for script in /scripts/scenarios/*.js; do
            k6 inspect "$script" >/dev/null
            echo "已校验 ${script##*/}"
        done
        k6 run --no-usage-report -q -i 1 -u 1 /scripts/summary.test.js
    '
