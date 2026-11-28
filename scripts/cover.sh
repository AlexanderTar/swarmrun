#!/usr/bin/env bash
# Coverage gate (spec §23.3): 85% for items, runtime, hook, mcpserver, worktree, migrate;
# 75% for every other internal package that has tests.
# With a file argument (the output of `go test -cover ./...`, as `make test-go` and CI tee it) the gate reads that
# run instead of running the tests again, and also fails on any FAIL line or internal package with tests but no ok line.
set -euo pipefail
GO=${GO:-go}
strict=" items runtime hook mcpserver worktree migrate "
if [ $# -gt 0 ]; then
  out=$(cat "$1")
  if grep -qE '^(FAIL|--- FAIL)' <<<"$out"; then echo "coverage gate: $1 has FAIL lines"; exit 1; fi
  missing=0
  while read -r p; do
    grep -qE "^ok[[:space:]]+$p[[:space:]]" <<<"$out" || { echo "coverage gate: $p has tests but no ok line in $1"; missing=1; }
  done < <("$GO" list -f '{{if or .TestGoFiles .XTestGoFiles}}{{.ImportPath}}{{end}}' ./internal/...)
  [ "$missing" = 0 ] || exit 1
else
  out=$("$GO" test -cover ./internal/... 2>&1) || { echo "$out"; exit 1; }
  echo "$out"
fi
fail=0
while read -r line; do
  pkg=$(awk '{print $2}' <<<"$line")
  pct=$(grep -oE 'coverage: [0-9.]+%' <<<"$line" | grep -oE '[0-9.]+' || true)
  [ -z "$pct" ] && continue
  name=${pkg#github.com/AlexanderTar/swarmrun/internal/}
  top=${name%%/*}
  min=75
  [[ "$strict" == *" $top "* ]] && min=85
  if awk -v p="$pct" -v m="$min" 'BEGIN { exit !(p < m) }'; then
    echo "coverage gate: internal/$name is at $pct%, needs $min%"
    fail=1
  fi
done < <(grep -E '^ok[[:space:]]+github.com/AlexanderTar/swarmrun/internal/' <<<"$out")
[ "$fail" = 0 ] && echo "coverage gate: passed"
exit "$fail"
