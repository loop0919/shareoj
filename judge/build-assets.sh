#!/usr/bin/env bash
# Fetch/build inputs on the developer machine (GitHub is not assumed IPv6-capable).
set -euo pipefail
cd "$(dirname "$0")"
: "${ISOLATE_COMMIT:=8f185bb37f3f23e29b33b0c7727c91c13429abe3}"
[[ "$ISOLATE_COMMIT" =~ ^[a-f0-9]{40}$ ]]
build_dir=$(mktemp -d)
trap 'rm -rf "$build_dir"' EXIT
curl --fail --location --proto '=https' --tlsv1.2 \
  "https://codeload.github.com/ioi/isolate/tar.gz/$ISOLATE_COMMIT" -o "$build_dir/isolate.tar.gz"
printf '%s\n' "$ISOLATE_COMMIT" > "$build_dir/isolate-commit"
cp runner/{host.py,tolerance.py,sandbox.py,interactive.py,interactive_smoke.py,testlib_smoke.py,worker.py,telemetry.py,pool.py,smoke.py,fingerprint.py,smoke.sh,runtimes.py,language-smoke.json} "$build_dir/"
cp deploy/{install.sh,install-runtime.sh,judge-worker.service} "$build_dir/"
: "${RUNTIME_ARCHIVE:=.build/runtime-additions.tar.gz}"
mkdir -p .build
# The runtime archive is not part of the release: hosts stream it from S3 into tar.
runtime_sha=$(sha256sum "$RUNTIME_ARCHIVE" | cut -d ' ' -f1)
printf '%s\n' "$runtime_sha" > "$build_dir/runtime-archive.sha256"
# Counting the expanded bytes takes minutes, so cache the count per archive.
bytes_cache=".build/runtime-tree-bytes.$runtime_sha"
tree_bytes=$(cat "$bytes_cache" 2> /dev/null || true)
# The installer checks the free space against this number, so a cache that is not one number is counted again.
if [[ ! "$tree_bytes" =~ ^[0-9]+$ ]]; then
  gzip -dc "$RUNTIME_ARCHIVE" | wc -c | tr -d '[:space:]' > "$bytes_cache.tmp"
  mv "$bytes_cache.tmp" "$bytes_cache"
  tree_bytes=$(cat "$bytes_cache")
  [[ "$tree_bytes" =~ ^[0-9]+$ ]]
fi
printf '%s' "$tree_bytes" > "$build_dir/runtime-tree-bytes"
tar -C "$build_dir" -I 'gzip -1' -cf .build/worker.tar.gz .
sha256sum .build/worker.tar.gz
