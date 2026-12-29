#!/usr/bin/env bash
# Fetches the published snapshots of ubx's own providers, at the versions in
# internal/published/snapshots.txt, into a directory for UBX_SCHEMAS.
#
#   scripts/fetch-schemas.sh <dir>
#   UBX_SCHEMAS=<dir> go test ./internal/standin ./internal/circle
#
# A tag can be moved, so the commit counts. The repositories are public.
set -euo pipefail

dir=${1:?"usage: $0 <dir>"}
list=$(cd "$(dirname "$0")/.." && pwd)/internal/published/snapshots.txt
mkdir -p "$dir"

fetch() {
  local name=$1 version=$2 commit=$3 to=$dir/$1
  if [ "$(git -C "$to" rev-parse HEAD 2>/dev/null)" = "$commit" ]; then
    echo "$name $version is there"
    return
  fi
  if [ -e "$to" ]; then
    echo "$to is something else than $version. Remove it, or give another directory." >&2
    return 1
  fi
  git -c advice.detachedHead=false clone --quiet --depth 1 --branch "$version" \
    "https://github.com/Ubiquex/ubx-schema-$name" "$to"
  local got
  got=$(git -C "$to" rev-parse HEAD)
  if [ "$got" != "$commit" ]; then
    echo "$name: the tag $version is at $got now, and snapshots.txt has $commit" >&2
    return 1
  fi
  echo "$name $version"
}

jobs=()
while read -r name version commit; do
  fetch "$name" "$version" "$commit" &
  jobs+=($!)
done <"$list"
failed=0
for job in "${jobs[@]}"; do
  wait "$job" || failed=1
done
exit $failed
