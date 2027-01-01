#!/usr/bin/env bash
# Fetches the published snapshots of ubx's own providers, at the versions in
# internal/published/snapshots.txt, into a directory for UBX_SCHEMAS.
#
#   scripts/fetch-schemas.sh <dir>
#   UBX_SCHEMAS=<dir> go test ./internal/standin ./internal/circle
#
# A tag can be moved, so the commit counts. The repositories are public.
#
# Each of them is made again here, from the fixed sources in internal/specs, and has
# to have the digest behind the commit. That is the test of the generation, and what
# is made is what the other tests use.
set -euo pipefail

dir=${1:?"usage: $0 <dir>"}
repo=$(cd "$(dirname "$0")/.." && pwd)
list=$repo/internal/published/snapshots.txt
mkdir -p "$dir"
dir=$(cd "$dir" && pwd)

fetch() {
  local name=$1 version=$2 commit=$3 made=$4 to=$dir/$1
  if [ "$(git -C "$to" rev-parse HEAD 2>/dev/null)" = "$commit" ]; then
    echo "$name $version is there"
    make "$name" "$made"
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
  make "$name" "$made"
}

make() {
  local name=$1 made=$2 to=$dir/$1-made
  if [ ! -e "$to" ]; then
    (cd "$repo" && go run ./cmd/ubx-provider-dynamic --generate-snapshot-group "$to" --group-repo-name "$name" \
      --group-list internal/specs --prev-snapshot "$dir/$name" --allow-dev-binary) || return 1
  fi
  local got
  got=$(cd "$repo" && go run ./cmd/spec-list digest "$to")
  if [ "$got" != "$made" ]; then
    echo "$to has the digest $got, and snapshots.txt has $made. If a source or the code that makes it has changed, write the new one down. If not, remove $to and try again." >&2
    return 1
  fi
  echo "$name made again"
}

jobs=()
while read -r name version commit made; do
  fetch "$name" "$version" "$commit" "$made" &
  jobs+=($!)
done <"$list"
failed=0
for job in "${jobs[@]}"; do
  wait "$job" || failed=1
done
exit $failed
