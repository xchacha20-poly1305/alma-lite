#!/bin/bash
set -euo pipefail

# Apply repository-maintained unified patches (patches/*.patch) to an upstream
# yetone/alma checkout. Idempotent: already-applied patches are skipped cleanly;
# partial or conflicting patch states fail loudly before mutating files.
#
# Usage: ./scripts/apply-source-patches.sh <upstream-repo-dir>

UPSTREAM_DIR="${1:?upstream yetone/alma repository directory required}"
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
PATCH_DIR="$REPO_ROOT/patches"

if [[ ! -d "$UPSTREAM_DIR" ]]; then
    echo "Error: upstream directory not found: $UPSTREAM_DIR" >&2
    exit 1
fi

if [[ ! -d "$PATCH_DIR" ]]; then
    echo "Error: patches directory not found: $PATCH_DIR" >&2
    exit 1
fi

shopt -s nullglob
PATCHES=("$PATCH_DIR"/*.patch)
shopt -u nullglob

if [[ "${#PATCHES[@]}" -eq 0 ]]; then
    echo "No source patches found in $PATCH_DIR"
    exit 0
fi

echo "Applying source patches to $UPSTREAM_DIR..."

for patch in "${PATCHES[@]}"; do
    name="$(basename "$patch")"
    if git -C "$UPSTREAM_DIR" apply --reverse --check "$patch" 2>/dev/null; then
        echo "  ✓ Already applied: $name"
        continue
    fi
    if ! git -C "$UPSTREAM_DIR" apply --check "$patch" 2>/dev/null; then
        echo "Error: patch does not apply cleanly (conflict or partial state): $name" >&2
        git -C "$UPSTREAM_DIR" apply --check "$patch" || true
        exit 1
    fi
    git -C "$UPSTREAM_DIR" apply "$patch"
    echo "  ✓ Applied: $name"
done

echo "  ✓ All source patches applied"
echo ""
