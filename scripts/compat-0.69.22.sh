#!/usr/bin/env bash
#
# Slice 4 of docs/MIGRATION-DISCORD.md 11.2 against the release before it:
# the register and its audit lines, and the link-view cost. Writes the records with this tree,
# checks out the 0.69.22 tag in a scratch worktree, runs
# scripts/compat/custody_test.go.txt there against them, and runs the link
# view benchmark in both trees (0.69.22 has the benchmark already).
#
#   ./scripts/compat-0.69.22.sh [scratch dir]
#
# Nothing is written into this tree; the scratch dir (default under
# $TMPDIR) is removed at the end unless KEEP=1.
set -euo pipefail
REPO="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
TAG="${TAG:-v0.69.22}"
WORK="${1:-$(mktemp -d "${TMPDIR:-/tmp}/concord-compat.XXXXXXXX")}"
OLD="$WORK/old"
RECS="$WORK/records"
mkdir -p "$RECS"
cleanup() {
  git -C "$REPO" worktree remove --force "$OLD" >/dev/null 2>&1 || true
  [[ "${KEEP:-}" == "1" ]] || rm -rf "$WORK"
}
trap cleanup EXIT

echo "compat: writing the records with this tree"
CONCORD_WRITE_COMPAT="$RECS" go test -C "$REPO" ./internal/app -run TestWriteCompatCustody -count=1 >/dev/null

echo "compat: checking out $TAG"
git -C "$REPO" worktree add --detach "$OLD" "$TAG" >/dev/null 2>&1
cp "$REPO/scripts/compat/custody_test.go.txt" "$OLD/internal/app/zz_compat_custody_test.go"

echo "compat: $TAG against the records"
CONCORD_COMPAT_DIR="$RECS" go test -C "$OLD" ./internal/app -run 'TestCompatCustody' -count=1 -v | grep -E '^(=== RUN|--- |ok|FAIL)|custody:|zz_compat'

if [[ "${BENCH:-1}" == "1" ]]; then
  echo "compat: link view, $TAG"
  go test -C "$OLD" ./internal/app -run XXX -bench 'LinkViewV1' -benchtime "${BENCHTIME:-2s}" -count "${COUNT:-3}" | grep -E '^Benchmark'
  echo "compat: link view, this tree"
  go test -C "$REPO" ./internal/app -run XXX -bench 'LinkView' -benchtime "${BENCHTIME:-2s}" -count "${COUNT:-3}" | grep -E '^Benchmark'
fi
