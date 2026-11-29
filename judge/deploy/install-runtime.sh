#!/usr/bin/env bash
# Usage: install-runtime.sh <archive sha256> <expanded tar bytes> <archive https URL>
# Streams the runtime archive into tar without storing it. The old tree is deleted first, because the disk
# cannot hold two trees. Until the new tree is in place there is no runtime-archive.sha256, so a half
# installation never looks installed.
set -euo pipefail
sha=$1
tree_bytes=$2
url=$3
parent=${JUDGE_RUNTIME_PARENT:-/opt}
assets=${JUDGE_ASSETS:-/opt/judge/assets}
record="$assets/runtime-archive.sha256"
tree="$parent/judge-runtimes"
stage="$parent/judge-runtime.staging"
[[ "$sha" =~ ^[a-f0-9]{64}$ ]]
[[ "$tree_bytes" =~ ^[0-9]+$ ]]
if [ -d "$tree" ] && [ -f "$record" ] && [ "$(cat "$record")" = "$sha" ]; then
  exit 0
fi
if [ -z "$url" ]; then
  echo 'The runtime archive changed but JUDGE_RUNTIME_URL is empty' >&2
  exit 1
fi
shopt -s nullglob
doomed=("$tree" "$stage" "$parent"/judge-runtimes.previous-* "$parent"/judge-runtime.??????)
# Check before deleting anything: what is deleted counts as free.
reclaim=0
for path in "${doomed[@]}"; do
  if [ -e "$path" ]; then
    reclaim=$((reclaim + $(du -sb "$path" | cut -f1)))
  fi
done
avail=$(df --output=avail -B1 "$parent" | tail -n 1 | tr -d ' ')
if [ $((avail + reclaim)) -lt $((tree_bytes + 2147483648)) ]; then
  echo "Not enough disk space for the runtime tree: $((avail + reclaim)) bytes available, need $((tree_bytes + 2147483648))" >&2
  exit 1
fi
rm -f "$record"
rm -rf "${doomed[@]}"
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
mkfifo "$work/sha.fifo"
sha256sum < "$work/sha.fifo" > "$work/sha.out" &
hasher=$!
mkdir "$stage"
ok=1
curl --fail --location --proto '=https' "$url" | tee "$work/sha.fifo" | tar -xz -C "$stage" || ok=0
wait "$hasher" || ok=0
actual=$(cut -d ' ' -f1 "$work/sha.out")
if [ "$ok" != 1 ] || [ "$actual" != "$sha" ] || [ ! -d "$stage/judge-runtimes" ]; then
  rm -rf "$stage"
  echo 'Runtime archive download or verification failed' >&2
  exit 1
fi
mv "$stage/judge-runtimes" "$tree"
rmdir "$stage"
printf '%s\n' "$sha" > "$record"
