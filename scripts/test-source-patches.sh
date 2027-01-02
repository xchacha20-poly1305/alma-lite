#!/bin/bash
set -euo pipefail

# Verify alma-lite source patches apply cleanly & idempotently against an
# upstream yetone/alma checkout and pass targeted Go unit tests.
#
# Usage: ./scripts/test-source-patches.sh <upstream-repo-dir>

UPSTREAM_DIR="${1:?upstream yetone/alma repository directory required}"
UPSTREAM_DIR="$(cd "$UPSTREAM_DIR" && pwd)"
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"

echo "=== [1/5] Applying source patches (first pass) ==="
"$SCRIPT_DIR/apply-source-patches.sh" "$UPSTREAM_DIR"

echo "=== [2/5] Re-applying source patches (idempotence check) ==="
"$SCRIPT_DIR/apply-source-patches.sh" "$UPSTREAM_DIR"

echo "=== [3/5] Running desktop-native unit tests (nupdate, sidecar, almapack, app) ==="
(
    cd "$UPSTREAM_DIR/desktop-native"
    go test -count=1 ./internal/nupdate -run 'TestX4|TestK2'
    go test -count=1 ./internal/sidecar -run 'TestFa6CLI'
    go test -count=1 ./cmd/almapack -run 'TestPruneNodeModules|TestRuntimePackages|TestSherpaRuntimePackageIncluded'
    go test -count=1 ./internal/app -run 'TestSettingsTabShown|TestA2TrueDefaults|TestA2AnalyticsOptIn|TestGb1OptOut|TestGb1PendingThenOptIn'
)

echo "=== [4/5] Running server-go unit tests (bun, rtk, computer-use, herdr) ==="
(
    cd "$UPSTREAM_DIR/server-go"
    go test -count=1 ./internal/computeruse
    go test -count=1 ./internal/server -run 'TestG22ResolveBunPath|TestG22TTSIdleSherpa|TestG28|TestPlatformSkillOffered|TestG22HelperPath'
    go test -count=1 ./internal/herdr -run 'TestComputerUseSkill|TestInstallManagedSkill'
)

echo "=== [5/5] Running linux-computer-use adapter unit tests ==="
(
    cd "$REPO_ROOT/linux-computer-use"
    go test -race -count=1 ./...
)

echo ""
echo "✓ All source patch checks and unit tests passed!"
