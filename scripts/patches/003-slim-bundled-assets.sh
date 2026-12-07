#!/bin/bash
set -euo pipefail

# Slim redundant/non-Linux bundled assets from the extracted upstream Alma app:
#   1. resources/web: remove uncompressed *.wasm when matching *.wasm.gz exists
#      (server.mjs serves *.wasm.gz directly with Content-Encoding: gzip)
#   2. onnxruntime-node: replace duplicate libonnxruntime.so.1 copy with a symlink
#      to the versioned libonnxruntime.so.1.* (after verifying identical SHA-256)
#   3. tui.mjs: replace duplicate resources/cli/tui.mjs with a symlink to ../../lib/tui.mjs
#   4. @fugood/whisper.node: remove build-time C++ sources (whisper.cpp, src, CMakeLists.txt, scripts)
#   5. jieba-wasm: remove non-Node targets (pkg/deno, pkg/bundler, pkg/web)
#   6. node-pty: remove Windows ConPTY and build-time sources
#   7. @types: remove runtime-unused TypeScript type definitions (@types/node, etc.)
#   8. resources/AppIcons: remove macOS (.icns, .iconset, .xcassets) and Windows (.ico) icons
#
# Strict mode: detects unpatched, already-patched, and partial/invalid states
# across all items before mutating anything.

BASE_PATH="${1:?app base path required}"
SERVER_DIR="$BASE_PATH/alma-server"
LIB_DIR="$SERVER_DIR/lib"
NODE_MODULES_DIR="$LIB_DIR/node_modules"
RESOURCES_DIR="$SERVER_DIR/resources"

if [[ ! -d "$SERVER_DIR" || ! -d "$LIB_DIR" || ! -d "$RESOURCES_DIR" ]]; then
    echo "Error: alma-server directory layout not found under: $BASE_PATH" >&2
    exit 1
fi

echo "Slimming redundant bundled assets..."

file_sha256() {
    sha256sum "$1" | awk '{print $1}'
}

# Check a fixed list of paths under a required anchor directory/file.
# Outputs: unpatched | patched | partial | missing_anchor
check_removal_group() {
    local anchor="$1"
    shift
    local items=("$@")

    if [[ ! -e "$anchor" ]]; then
        echo "missing_anchor"
        return 0
    fi

    local present=0
    local missing=0
    local item
    for item in "${items[@]}"; do
        if [[ -e "$item" || -L "$item" ]]; then
            present=$((present + 1))
        else
            missing=$((missing + 1))
        fi
    done

    if [[ "$present" -eq "${#items[@]}" ]]; then
        echo "unpatched"
    elif [[ "$missing" -eq "${#items[@]}" ]]; then
        echo "patched"
    else
        echo "partial"
    fi
}

# --- 1. resources/web/*.wasm (keep *.wasm.gz) ---
WEB_DIR="$RESOURCES_DIR/web"
WEB_WASM_TARGETS=()
web_state="invalid"
if [[ -f "$WEB_DIR/index.html" ]]; then
    shopt -s nullglob
    wasm_gz_files=("$WEB_DIR"/*.wasm.gz)
    shopt -u nullglob
    if [[ "${#wasm_gz_files[@]}" -gt 0 ]]; then
        web_present=0
        web_missing=0
        for gz in "${wasm_gz_files[@]}"; do
            raw="${gz%.gz}"
            WEB_WASM_TARGETS+=("$raw")
            if [[ -f "$raw" && ! -L "$raw" ]]; then
                web_present=$((web_present + 1))
            elif [[ ! -e "$raw" && ! -L "$raw" ]]; then
                web_missing=$((web_missing + 1))
            else
                web_state="invalid"
                break
            fi
        done
        if [[ "$web_present" -eq "${#wasm_gz_files[@]}" ]]; then
            web_state="unpatched"
        elif [[ "$web_missing" -eq "${#wasm_gz_files[@]}" ]]; then
            web_state="patched"
        else
            web_state="partial"
        fi
    fi
fi

# --- 2. onnxruntime-node libonnxruntime.so.1 dedup (arch-agnostic) ---
ONNX_LINUX_DIR="$NODE_MODULES_DIR/onnxruntime-node/bin/napi-v3/linux"
ONNX_ARCH_DIRS=()
ONNX_VERSIONED_NAMES=()
onnx_state="invalid"
if [[ -d "$ONNX_LINUX_DIR" ]]; then
    shopt -s nullglob
    arch_candidates=("$ONNX_LINUX_DIR"/*)
    shopt -u nullglob
    onnx_unpatched=0
    onnx_patched=0
    onnx_invalid=0
    for arch_dir in "${arch_candidates[@]}"; do
        [[ -d "$arch_dir" ]] || continue
        shopt -s nullglob
        ver_files=("$arch_dir"/libonnxruntime.so.1.*)
        shopt -u nullglob
        if [[ "${#ver_files[@]}" -ne 1 || ! -f "${ver_files[0]}" || -L "${ver_files[0]}" ]]; then
            onnx_invalid=$((onnx_invalid + 1))
            continue
        fi
        ver_file="${ver_files[0]}"
        ver_base="$(basename "$ver_file")"
        so1="$arch_dir/libonnxruntime.so.1"
        ONNX_ARCH_DIRS+=("$arch_dir")
        ONNX_VERSIONED_NAMES+=("$ver_base")

        if [[ -L "$so1" && "$(readlink "$so1")" == "$ver_base" ]]; then
            onnx_patched=$((onnx_patched + 1))
        elif [[ -f "$so1" && ! -L "$so1" ]] && [[ "$(file_sha256 "$so1")" == "$(file_sha256 "$ver_file")" ]]; then
            onnx_unpatched=$((onnx_unpatched + 1))
        else
            onnx_invalid=$((onnx_invalid + 1))
        fi
    done

    if [[ "${#ONNX_ARCH_DIRS[@]}" -gt 0 && "$onnx_invalid" -eq 0 ]]; then
        if [[ "$onnx_unpatched" -eq "${#ONNX_ARCH_DIRS[@]}" ]]; then
            onnx_state="unpatched"
        elif [[ "$onnx_patched" -eq "${#ONNX_ARCH_DIRS[@]}" ]]; then
            onnx_state="patched"
        else
            onnx_state="partial"
        fi
    fi
fi

# --- 3. tui.mjs dedup ---
LIB_TUI="$LIB_DIR/tui.mjs"
CLI_TUI="$RESOURCES_DIR/cli/tui.mjs"
tui_state="invalid"
if [[ -f "$LIB_TUI" && ! -L "$LIB_TUI" ]]; then
    if [[ -L "$CLI_TUI" && "$(readlink "$CLI_TUI")" == "../../lib/tui.mjs" ]]; then
        tui_state="patched"
    elif [[ -f "$CLI_TUI" && ! -L "$CLI_TUI" ]] && [[ "$(file_sha256 "$LIB_TUI")" == "$(file_sha256 "$CLI_TUI")" ]]; then
        tui_state="unpatched"
    fi
fi

# --- 4. @fugood/whisper.node build-time C++ sources ---
WHISPER_DIR="$NODE_MODULES_DIR/@fugood/whisper.node"
WHISPER_REMOVE=(
    "$WHISPER_DIR/whisper.cpp"
    "$WHISPER_DIR/src"
    "$WHISPER_DIR/CMakeLists.txt"
    "$WHISPER_DIR/scripts"
)
whisper_state="$(check_removal_group "$WHISPER_DIR/lib" "${WHISPER_REMOVE[@]}")"

# --- 5. jieba-wasm non-Node targets ---
JIEBA_PKG_DIR="$NODE_MODULES_DIR/jieba-wasm/pkg"
JIEBA_REMOVE=(
    "$JIEBA_PKG_DIR/deno"
    "$JIEBA_PKG_DIR/bundler"
    "$JIEBA_PKG_DIR/web"
)
jieba_state="$(check_removal_group "$JIEBA_PKG_DIR/nodejs" "${JIEBA_REMOVE[@]}")"

# --- 6. node-pty Windows ConPTY & build-time sources ---
NODE_PTY_DIR="$NODE_MODULES_DIR/node-pty"
NODE_PTY_REMOVE=(
    "$NODE_PTY_DIR/third_party"
    "$NODE_PTY_DIR/deps"
    "$NODE_PTY_DIR/src"
    "$NODE_PTY_DIR/binding.gyp"
    "$NODE_PTY_DIR/node-addon-api"
    "$NODE_PTY_DIR/scripts"
    "$NODE_PTY_DIR/typings"
)
if [[ -d "$NODE_PTY_DIR/build" && -d "$NODE_PTY_DIR/lib" ]]; then
    node_pty_state="$(check_removal_group "$NODE_PTY_DIR/lib" "${NODE_PTY_REMOVE[@]}")"
else
    node_pty_state="missing_anchor"
fi

# --- 7. @types runtime-unused TypeScript definitions ---
TYPES_DIR="$NODE_MODULES_DIR/@types"
if [[ -d "$TYPES_DIR/node" ]]; then
    types_state="unpatched"
elif [[ ! -e "$TYPES_DIR" && ! -L "$TYPES_DIR" ]]; then
    types_state="patched"
else
    types_state="partial"
fi

# --- 8. resources/AppIcons non-Linux icons ---
APP_ICONS_DIR="$RESOURCES_DIR/AppIcons"
APP_ICONS_REMOVE=(
    "$APP_ICONS_DIR/alma.icns"
    "$APP_ICONS_DIR/alma-alt1.icns"
    "$APP_ICONS_DIR/alma.ico"
    "$APP_ICONS_DIR/alma-alt1.ico"
    "$APP_ICONS_DIR/AppIcon.iconset"
    "$APP_ICONS_DIR/Assets.xcassets"
)
app_icons_state="$(check_removal_group "$APP_ICONS_DIR/alma.png" "${APP_ICONS_REMOVE[@]}")"

# --- Aggregate strict state validation ---
ALL_STATES=(
    "web_wasm=$web_state"
    "onnxruntime=$onnx_state"
    "tui=$tui_state"
    "whisper=$whisper_state"
    "jieba=$jieba_state"
    "node_pty=$node_pty_state"
    "types=$types_state"
    "app_icons=$app_icons_state"
)

unpatched_count=0
patched_count=0
for entry in "${ALL_STATES[@]}"; do
    val="${entry#*=}"
    case "$val" in
        unpatched) unpatched_count=$((unpatched_count + 1)) ;;
        patched) patched_count=$((patched_count + 1)) ;;
    esac
done

if [[ "$patched_count" -eq "${#ALL_STATES[@]}" ]]; then
    echo "  ✓ Redundant bundled assets already slimmed, skipping"
    exit 0
fi

if [[ "$unpatched_count" -ne "${#ALL_STATES[@]}" ]]; then
    echo "Error: partial or unexpected bundled asset state detected (${ALL_STATES[*]})" >&2
    exit 1
fi

# --- Apply mutations ---
for raw in "${WEB_WASM_TARGETS[@]}"; do
    rm -f "$raw"
    echo "  ✓ Removed uncompressed web WASM (kept .gz): alma-server/resources/web/$(basename "$raw")"
done

for i in "${!ONNX_ARCH_DIRS[@]}"; do
    arch_dir="${ONNX_ARCH_DIRS[$i]}"
    ver_base="${ONNX_VERSIONED_NAMES[$i]}"
    ln -sfn "$ver_base" "$arch_dir/libonnxruntime.so.1"
    echo "  ✓ Symlinked onnxruntime libonnxruntime.so.1 -> $ver_base"
done

ln -sfn "../../lib/tui.mjs" "$CLI_TUI"
echo "  ✓ Symlinked alma-server/resources/cli/tui.mjs -> ../../lib/tui.mjs"

rm -rf "${WHISPER_REMOVE[@]}"
echo "  ✓ Removed @fugood/whisper.node build-time C++ sources"

rm -rf "${JIEBA_REMOVE[@]}"
echo "  ✓ Removed jieba-wasm non-Node targets (deno, bundler, web)"

rm -rf "${NODE_PTY_REMOVE[@]}"
echo "  ✓ Removed node-pty Windows ConPTY and build-time sources"

rm -rf "$TYPES_DIR"
echo "  ✓ Removed node_modules/@types"

rm -rf "${APP_ICONS_REMOVE[@]}"
echo "  ✓ Removed non-Linux AppIcons (macOS .icns/.iconset/.xcassets, Windows .ico)"
