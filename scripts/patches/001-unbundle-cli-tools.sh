#!/bin/bash
set -euo pipefail

# Remove bundled third-party CLI tools (bun, uv, lark-cli, rtk) so they are
# provided by the host system instead of duplicated in every Alma package.
# The bundled Node.js runtime (alma-server/runtime/alma-server) is kept because
# better-sqlite3 is compiled against its Node ABI.

BASE_PATH="${1:?app base path required}"
RESOURCES_DIR="$BASE_PATH/alma-server/resources"

if [[ ! -d "$RESOURCES_DIR" ]]; then
    echo "Error: alma-server resources directory not found: $RESOURCES_DIR" >&2
    exit 1
fi

echo "Removing bundled third-party CLI binaries (bun, uv, lark-cli, rtk)..."

TOOLS=(
    "bun/bun"
    "uv/uv"
    "lark-cli/lark-cli"
    "rtk/rtk"
)

present=()
missing=()
for rel in "${TOOLS[@]}"; do
    if [[ -e "$RESOURCES_DIR/$rel" || -L "$RESOURCES_DIR/$rel" ]]; then
        present+=("$rel")
    else
        missing+=("$rel")
    fi
done

if [[ "${#present[@]}" -eq 0 ]]; then
    echo "  ✓ Bundled CLI binaries already removed, skipping"
    exit 0
fi

if [[ "${#missing[@]}" -ne 0 ]]; then
    echo "Error: partial bundled CLI state detected (present: ${present[*]}, missing: ${missing[*]})" >&2
    exit 1
fi

for rel in "${TOOLS[@]}"; do
    target="$RESOURCES_DIR/$rel"
    rm -f "$target"
    parent_dir="$(dirname "$target")"
    rmdir "$parent_dir" 2>/dev/null || true
    echo "  ✓ Removed: alma-server/resources/$rel"
done
