#!/usr/bin/env bash
set -euo pipefail

# Fast deterministic pre-push gate to prevent avoidable CI/PR-gate bounces.
# Usage: scripts/pre-push-check.sh [pr-body-file]

PR_BODY_FILE="${1:-}"
BASE_SHA=$(git merge-base origin/main HEAD)

changed_go=$(git diff --name-only --diff-filter=ACMR "$BASE_SHA" HEAD -- '*.go' || true)
untracked_go=$(git ls-files --others --exclude-standard -- '*.go' || true)
all_go=$(printf "%s\n%s\n" "$changed_go" "$untracked_go" | sed '/^$/d' | sort -u)

if [[ -n "$all_go" ]]; then
  unformatted=$(echo "$all_go" | xargs gofmt -l)
  if [[ -n "$unformatted" ]]; then
    echo "FAIL: Unformatted changed Go files (run gofmt -w):" >&2
    echo "$unformatted" >&2
    exit 1
  fi
fi

go vet ./...
python3 scripts/package-release.py --check-sources

if [[ -n "$PR_BODY_FILE" ]]; then
  python3 scripts/check-pr-review-gate.py \
    --base-sha "$BASE_SHA" \
    --head-sha HEAD \
    --pr-body-file "$PR_BODY_FILE" \
    --result-out /tmp/pr-gate-result.json
fi

echo "PASS: pre-push checks clean"
