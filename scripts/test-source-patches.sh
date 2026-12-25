#!/bin/bash
set -euo pipefail

# Verify alma-lite source patches apply cleanly & idempotently against an
# upstream yetone/alma checkout and pass targeted Go unit tests.
#
# Usage: ./scripts/test-source-patches.sh <upstream-repo-dir>

UPSTREAM_DIR="${1:?upstream yetone/alma repository directory required}"
UPSTREAM_DIR="$(cd "$UPSTREAM_DIR" && pwd)"
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

echo "=== [1/4] Applying source patches (first pass) ==="
"$SCRIPT_DIR/apply-source-patches.sh" "$UPSTREAM_DIR"

echo "=== [2/4] Re-applying source patches (idempotence check) ==="
"$SCRIPT_DIR/apply-source-patches.sh" "$UPSTREAM_DIR"

echo "=== [3/4] Running desktop-native unit tests (nupdate, sidecar, almapack) ==="
(
    cd "$UPSTREAM_DIR/desktop-native"
    go test -count=1 ./internal/nupdate -run 'TestX4|TestK2'
    go test -count=1 ./internal/sidecar -run 'TestFa6CLI'
    go test -count=1 ./cmd/almapack -run 'TestPruneNodeModules|TestRuntimePackages'
)

echo "=== [4/4] Running server-go unit tests (bun & rtk PATH fallback) ==="
(
    cd "$UPSTREAM_DIR/server-go"
    go test -count=1 ./internal/server -run 'TestG22ResolveBunPath|TestG28'
)

echo ""
echo "✓ All source patch checks and unit tests passed!"
