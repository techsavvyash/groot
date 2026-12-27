#!/usr/bin/env bash
# Exercise each IR fuzz target separately. Go accepts exactly one per process.
set -euo pipefail
cd "$(dirname "$0")/.."

usage() {
  echo "Usage: scripts/fuzz-ir.sh [TIME_OR_COUNT [TARGET]]"
  echo "Examples: scripts/fuzz-ir.sh 30s | scripts/fuzz-ir.sh 10000x FuzzRequestCompatibility"
  echo "Set GROOT_FUZZ_WORKERS to adjust the number of parallel workers per target (default 2)."
}

budget=${1:-30s}
filter=${2:-}
workers=${GROOT_FUZZ_WORKERS:-2}
if [[ $budget == --help || $budget == -h ]]; then usage; exit 0; fi
if [[ $# -gt 2 || ! $budget =~ ^[1-9][0-9]*(s|m|h|x)$ || ! $workers =~ ^[1-9][0-9]*$ ]]; then
  usage >&2
  exit 2
fi

count=0
for package in ./internal/irjson ./internal/ir ./internal/fullmodel ./internal/modelquery ./internal/cli ./backends/go/model; do
  targets=$(go test -list '^Fuzz' "$package")
  while IFS= read -r name; do
    [[ $name =~ ^Fuzz[A-Za-z0-9_]+$ ]] || continue
    [[ -z $filter || $name == "$filter" ]] || continue
    count=$((count+1))
    echo "Fuzzing $package/$name ($budget, $workers workers)"
    go test "$package" -run '^$' -fuzz "^$name$" -fuzztime "$budget" -parallel "$workers"
  done <<< "$targets"
done
if [[ $count == 0 ]]; then
  echo "No IR fuzz target matched '$filter'." >&2
  exit 2
fi
echo "Passed $count IR fuzz targets."
