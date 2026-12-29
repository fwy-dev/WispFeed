#!/usr/bin/env bash
set -euo pipefail
export PATH=/usr/sbin:/usr/bin:/sbin:/bin
cmd=${SSH_ORIGINAL_COMMAND:-}
if [[ $cmd == "rsync --server "* ]]; then
  exec /usr/bin/rrsync -wo -no-del -munge /var/lib/wispfeed-ci/incoming
fi
if [[ $cmd =~ ^publish\ ([a-f0-9]{40})\ ([a-f0-9]{64})$ ]]; then
  exec sudo -n /usr/local/sbin/wispfeed-activate "${BASH_REMATCH[1]}" "${BASH_REMATCH[2]}"
fi
echo '仅允许上传和发布 WispFeed' >&2
exit 1
