#!/usr/bin/env bash
# Run from any directory. Count each Fedlite statement once, including when
# exercised by another package. An optional argument keeps the raw Go profile.
set -eu
# Report shortfalls in CI while keeping the local minimum check by default.
enforce=true
if [ "${1:-}" = --report-only ]; then enforce=false; shift; fi
cd "$(dirname "$0")/.."
tmp=$(mktemp -d)
trap 'rm -f "$tmp/coverage.out" "$tmp/summary" "$tmp/cli.out"; rmdir "$tmp"' EXIT
profile=${1:-"$tmp/coverage.out"}
module=$(go list -m)
status=0
go run tests/run.go -count=1 -covermode=set \
    -coverpkg="$module/..." -coverprofile="$profile" ./... || status=$?
if [ ! -s "$profile" ]; then exit 1; fi
# Command packages cannot be imported into tests. Include execution of the
# host-built binaries and their worker processes in the same set profile.
bash tests/cli_workers.sh "$tmp/cli.out"
tail -n +2 "$tmp/cli.out" >> "$profile"
# Multiple test binaries contribute records for identical source ranges.
awk -v module="$module" '
NF==3 && index($1,module "/")==1 {
    block=$1
    pkg=block
    sub("/[^/]+$", "", pkg)
    if (!(block in seen)) { seen[block]=1; total[pkg]+=$2; all+=$2 }
    if ($3 && !(block in hit)) { hit[block]=1; covered[pkg]+=$2; sum+=$2 }
}
END {
    if (!all) exit 1
    for (pkg in total) {
        n=covered[pkg]+0
        printf "%5.1f%% %6d / %-6d %-6s %s\n",100*n/total[pkg],n,total[pkg],(100*n<85*total[pkg]?"LOW":100*n<90*total[pkg]?"OK":"90%+"),pkg
    }
    printf "%5.1f%% %6d / %-6d        TOTAL\n",100*sum/all,sum,all
}' "$profile" > "$tmp/summary"
LC_ALL=C sort -n "$tmp/summary"
if [ "$status" -ne 0 ]; then echo "Tests failed. Coverage may be incomplete." >&2; exit "$status"; fi
if $enforce && grep -q ' LOW ' "$tmp/summary"; then exit 1; fi
