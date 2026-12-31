#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/../.."
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
go build -o "$work/neckbeard" ./cmd/neckbeard

for app in app reference; do
  "$work/neckbeard" review -dir "benchmarks/harden/$app" -format json |
    jq -e '[.findings[].check] == ["Local write candidate"]' >/dev/null
done

expect_failure() {
  if node benchmarks/harden/replay.mjs "$1" >"$work/log" 2>&1; then
    echo "Unexpected success for $1" >&2
    exit 1
  fi
  grep -Fq "$2" "$work/log" || { cat "$work/log" >&2; exit 1; }
  echo "Expected failure: $2"
}

expect_failure benchmarks/harden/app 'replacement could not load the draft'
grep -Fq 'PASS process restart' "$work/log"

# A patch that drops the write makes review quiet but loses the draft.
printf '%s\n' 'export async function saveDraft() {}' 'export async function loadDraft() { return ""; }' > "$work/drafts.mjs"
"$work/neckbeard" review -dir "$work" -format json | jq -e '.findings == []' >/dev/null
expect_failure "$work" 'restart lost the draft'
node benchmarks/harden/replay.mjs benchmarks/harden/reference
