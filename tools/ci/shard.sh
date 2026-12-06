#!/usr/bin/env bash
# Prints a `go test -run` pattern for shard INDEX (1-based) of COUNT of the
# tests, fuzz seeds and examples in a package directory. Names are spread by
# a checksum of the name, so a shard does not depend on the alphabet and the
# split stays balanced when tests are added. Every name lands in exactly one
# shard: together the shards run everything.
#
# Usage: tools/ci/shard.sh DIR INDEX COUNT
set -euo pipefail
dir=$1 idx=$2 count=$3
names=$(grep -hoE '^func (Test|Fuzz|Example)[A-Za-z0-9_]*' "$dir"/*_test.go | awk '{print $2}' | sort -u)
mine=$(while read -r n; do
  [ -n "$n" ] || continue
  h=$(printf '%s' "$n" | cksum | cut -d' ' -f1)
  if [ $((h % count + 1)) -eq "$idx" ]; then echo "$n"; fi
done <<<"$names" | paste -sd'|' -)
[ -n "$mine" ] || { echo "no tests in shard $idx/$count of $dir" >&2; exit 1; }
echo "^($mine)\$"
