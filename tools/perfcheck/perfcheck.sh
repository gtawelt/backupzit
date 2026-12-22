#!/usr/bin/env bash
# Performance regression check: runs the core benchmarks (backup, index, blob
# writer, restore of small files, restore and data check of a whole data set:
# the two that bound a recovery and its verification) and fails when one is
# more than FACTOR times slower than tools/perfcheck/baseline.txt (default 3:
# loose enough for a different machine, tight enough to catch an accidental
# slowdown of an inner loop).
#   tools/perfcheck/perfcheck.sh            check
#   tools/perfcheck/perfcheck.sh --update   write the current numbers as baseline
set -euo pipefail
cd "$(dirname "$0")/../.."
factor="${FACTOR:-3}"
base=tools/perfcheck/baseline.txt
out=$(mktemp)
trap 'rm -f "$out"' EXIT
go test ./internal/archiver ./internal/repo ./internal/restorer ./internal/e2e -run '^$' -count=1 \
  -bench 'BackupSmallFiles|BackupLargeFile|BackupUnchanged|IndexLoad|IndexLookup|BlobWriter|RestoreSmallFiles|RunRestore|RunCheckData' \
  -benchtime 3x | tee "$out" >&2
# "BenchmarkX/y-4  3  123 ns/op ..." -> "BenchmarkX/y 123"
cur=$(awk '/^Benchmark/ { n=$1; sub(/-[0-9]+$/,"",n); for(i=2;i<=NF;i++) if($i=="ns/op") print n, $(i-1) }' "$out")
if [ "${1:-}" = "--update" ]; then
  { head -1 "$base"; grep -E '^Benchmark' "$base" | while read -r n _; do echo "$cur" | grep -F "$n " | head -1; done; } >"$base.new"
  mv "$base.new" "$base"; echo "baseline updated"; exit 0
fi
fail=0
while read -r n b; do
  case "$n" in \#*|"") continue;; esac
  c=$(echo "$cur" | awk -v n="$n" '$1==n {print $2; exit}')
  if [ -z "$c" ]; then echo "MISSING $n"; fail=1; continue; fi
  awk -v n="$n" -v b="$b" -v c="$c" -v f="$factor" 'BEGIN{
    r=c/b; s=(r>f)?"SLOW":"ok"; printf "%-4s %-50s %.2fx baseline\n", s, n, r; exit (r>f)}' || fail=1
done <"$base"
exit $fail
