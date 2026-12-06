#!/bin/bash
set -euo pipefail

# Remove bundled third-party CLI tools (bun, uv, lark-cli, rtk) so they are
# provided by the host system instead of duplicated in every Alma package.
# Replace bundled bun/bun with a lightweight POSIX shell shim so ~/.local/bin/alma
# (written by the native Go launcher's Fa6InstallCLI) and server.mjs's CLI binder
# continue to work seamlessly.
# The bundled Node.js runtime (alma-server/runtime/alma-server) is kept because
# better-sqlite3 is compiled against its Node ABI.

BASE_PATH="${1:?app base path required}"
RESOURCES_DIR="$BASE_PATH/alma-server/resources"
BUN_SHIM_MARKER="# alma-lite bun shim"

if [[ ! -d "$RESOURCES_DIR" ]]; then
    echo "Error: alma-server resources directory not found: $RESOURCES_DIR" >&2
    exit 1
fi

echo "Unbundling third-party CLI binaries (bun, uv, lark-cli, rtk)..."

BUN_TARGET="$RESOURCES_DIR/bun/bun"
REMOVE_TOOLS=(
    "uv/uv"
    "lark-cli/lark-cli"
    "rtk/rtk"
)

is_bun_shim() {
    [[ -f "$1" && ! -L "$1" ]] && grep -Fq "$BUN_SHIM_MARKER" "$1" 2>/dev/null
}

bun_state="missing"
if is_bun_shim "$BUN_TARGET"; then
    bun_state="patched"
elif [[ -e "$BUN_TARGET" || -L "$BUN_TARGET" ]]; then
    bun_state="unpatched"
fi

present_other=()
missing_other=()
for rel in "${REMOVE_TOOLS[@]}"; do
    if [[ -e "$RESOURCES_DIR/$rel" || -L "$RESOURCES_DIR/$rel" ]]; then
        present_other+=("$rel")
    else
        missing_other+=("$rel")
    fi
done

if [[ "$bun_state" == "patched" && "${#present_other[@]}" -eq 0 ]]; then
    echo "  ✓ Bundled CLI binaries already unbundled (bun shim installed), skipping"
    exit 0
fi

if [[ "$bun_state" != "unpatched" || "${#missing_other[@]}" -ne 0 ]]; then
    echo "Error: partial bundled CLI state detected (bun=$bun_state, present=${present_other[*]:-none}, missing=${missing_other[*]:-none})" >&2
    exit 1
fi

rm -f "$BUN_TARGET"
cat > "$BUN_TARGET" << 'EOF'
#!/bin/sh
# alma-lite bun shim: delegate bundled bun lookups (e.g. ~/.local/bin/alma) to host bun
set -eu

self_dir="."
case "$0" in
    */*) self_dir="${0%/*}" ;;
esac
self_dir="$(CDPATH= cd -- "${self_dir:-/}" && pwd -P)"
self_path="$self_dir/${0##*/}"

find_bun() {
    old_ifs="$IFS"
    set -f
    IFS=:
    for dir in ${PATH:-} ${HOME:+"$HOME/.bun/bin"} ${HOME:+"$HOME/.local/bin"} /usr/local/bin /usr/bin; do
        [ -n "$dir" ] || continue
        candidate="$dir/bun"
        [ -f "$candidate" ] && [ -x "$candidate" ] || continue
        cand_dir="$(CDPATH= cd -- "$dir" 2>/dev/null && pwd -P)" || continue
        [ "$cand_dir/bun" = "$self_path" ] && continue
        IFS="$old_ifs"
        set +f
        printf '%s\n' "$candidate"
        return 0
    done
    IFS="$old_ifs"
    set +f
    return 1
}

if bun_bin="$(find_bun)"; then
    exec "$bun_bin" "$@"
fi

# Fallback for Alma's own CLI entrypoint when host bun is not installed:
# resources/cli/alma is a standard ESM script runnable by the bundled Node runtime.
cli_dir="$(CDPATH= cd -- "$self_dir/../cli" 2>/dev/null && pwd -P || true)"
runtime_dir="$(CDPATH= cd -- "$self_dir/../../runtime" 2>/dev/null && pwd -P || true)"
if [ -n "${1:-}" ] && [ -n "$cli_dir" ] && [ -n "$runtime_dir" ] && [ -x "$runtime_dir/alma-server" ]; then
    arg1_dir="."
    case "$1" in
        */*) arg1_dir="${1%/*}" ;;
    esac
    arg1_dir="$(CDPATH= cd -- "${arg1_dir:-/}" 2>/dev/null && pwd -P || true)"
    if [ -n "$arg1_dir" ] && [ "$arg1_dir/${1##*/}" = "$cli_dir/alma" ]; then
        exec "$runtime_dir/alma-server" "$@"
    fi
fi

echo "Error: bun not found in PATH (checked PATH, ~/.bun/bin, ~/.local/bin, /usr/local/bin, /usr/bin)." >&2
echo "Install bun on the host system to use this feature." >&2
exit 127
EOF
chmod 0755 "$BUN_TARGET"
echo "  ✓ Replaced alma-server/resources/bun/bun with host-delegating shim"

for rel in "${REMOVE_TOOLS[@]}"; do
    target="$RESOURCES_DIR/$rel"
    rm -f "$target"
    parent_dir="$(dirname "$target")"
    rmdir "$parent_dir" 2>/dev/null || true
    echo "  ✓ Removed: alma-server/resources/$rel"
done
