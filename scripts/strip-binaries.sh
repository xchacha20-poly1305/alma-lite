#!/bin/bash
set -euo pipefail

# Strip debug info and unneeded symbol tables from the bundled Node.js runtime
# and unstripped native addons while keeping dynamic symbol tables (.dynsym)
# intact for Node-API / native addon loading.
#
# Supports both x86_64 and aarch64 ELF binaries (automatically selecting the
# appropriate cross-strip or llvm-strip tool).
#
# Strict mode: detects unpatched, already-patched, and partial/missing states
# across all expected ELF targets before modifying any file.

BASE_PATH="${1:?app base path required}"
SERVER_DIR="$BASE_PATH/alma-server"
NODE_MODULES_DIR="$SERVER_DIR/lib/node_modules"

if [[ ! -d "$SERVER_DIR" ]]; then
    echo "Error: alma-server directory not found: $SERVER_DIR" >&2
    exit 1
fi

if ! command -v readelf >/dev/null 2>&1; then
    echo "Error: readelf not found (install binutils)" >&2
    exit 1
fi

echo "Stripping unstripped bundled ELF binaries..."

resolve_strip_tool() {
    local elf_path="$1"
    local machine
    local host_arch

    local header
    header=$(LC_ALL=C readelf -h "$elf_path" 2>/dev/null)
    machine=$(sed -n 's/^[[:space:]]*Machine:[[:space:]]*//p' <<< "$header")
    machine="${machine%%$'\n'*}"
    host_arch=$(uname -m)

    case "$machine" in
        *X86-64*|*x86-64*)
            if [[ "$host_arch" == "x86_64" ]] && command -v strip >/dev/null 2>&1; then
                command -v strip
                return 0
            fi
            for tool in x86_64-linux-gnu-strip llvm-strip; do
                if command -v "$tool" >/dev/null 2>&1; then
                    command -v "$tool"
                    return 0
                fi
            done
            echo "Error: no strip tool available for x86_64 ELF: $elf_path" >&2
            return 1
            ;;
        *AArch64*)
            if [[ "$host_arch" == "aarch64" ]] && command -v strip >/dev/null 2>&1; then
                command -v strip
                return 0
            fi
            for tool in aarch64-linux-gnu-strip llvm-strip; do
                if command -v "$tool" >/dev/null 2>&1; then
                    command -v "$tool"
                    return 0
                fi
            done
            echo "Error: no strip tool available for AArch64 ELF: $elf_path (install binutils-aarch64-linux-gnu or llvm)" >&2
            return 1
            ;;
        *)
            echo "Error: unsupported ELF machine '${machine:-unknown}' for: $elf_path" >&2
            return 1
            ;;
    esac
}

is_unstripped_elf() {
    local elf_path="$1"
    local sections
    sections=$(LC_ALL=C readelf -SW "$elf_path" 2>/dev/null)
    grep -Eq '[[:space:]]\.(symtab|debug_info)[[:space:]]' <<< "$sections"
}

# Collect expected ELF targets (fixed paths + arch-parameterized paths).
TARGETS=()
MISSING=()

FIXED_TARGETS=(
    "$SERVER_DIR/runtime/alma-server"
    "$NODE_MODULES_DIR/better-sqlite3/build/Release/better_sqlite3.node"
    "$NODE_MODULES_DIR/node-pty/build/Release/pty.node"
)

for target in "${FIXED_TARGETS[@]}"; do
    if [[ -f "$target" && ! -L "$target" ]]; then
        TARGETS+=("$target")
    else
        MISSING+=("$target")
    fi
done

shopt -s nullglob
onnx_bindings=("$NODE_MODULES_DIR"/onnxruntime-node/bin/napi-v3/linux/*/onnxruntime_binding.node)
sqlite_vecs=("$NODE_MODULES_DIR"/sqlite-vec-linux-*/vec0.so)
shopt -u nullglob

if [[ "${#onnx_bindings[@]}" -eq 1 && -f "${onnx_bindings[0]}" && ! -L "${onnx_bindings[0]}" ]]; then
    TARGETS+=("${onnx_bindings[0]}")
else
    MISSING+=("onnxruntime-node/bin/napi-v3/linux/*/onnxruntime_binding.node (found ${#onnx_bindings[@]})")
fi

if [[ "${#sqlite_vecs[@]}" -eq 1 && -f "${sqlite_vecs[0]}" && ! -L "${sqlite_vecs[0]}" ]]; then
    TARGETS+=("${sqlite_vecs[0]}")
else
    MISSING+=("sqlite-vec-linux-*/vec0.so (found ${#sqlite_vecs[@]})")
fi

if [[ "${#MISSING[@]}" -gt 0 ]]; then
    echo "Error: expected ELF strip target(s) missing: ${MISSING[*]}" >&2
    exit 1
fi

unstripped_count=0
stripped_count=0
states=()
for target in "${TARGETS[@]}"; do
    if ! LC_ALL=C readelf -h "$target" >/dev/null 2>&1; then
        echo "Error: target is not a valid ELF binary: $target" >&2
        exit 1
    fi
    rel="${target#"$BASE_PATH"/}"
    if is_unstripped_elf "$target"; then
        unstripped_count=$((unstripped_count + 1))
        states+=("${rel}=unstripped")
    else
        stripped_count=$((stripped_count + 1))
        states+=("${rel}=stripped")
    fi
done

if [[ "$stripped_count" -eq "${#TARGETS[@]}" ]]; then
    echo "  ✓ Bundled ELF binaries already stripped, skipping"
    exit 0
fi

# Some targets (e.g. a prebuilt Node or native addon) may already arrive stripped
# depending on the build environment; strip whichever targets still contain
# unneeded symbols and report cleanly.
STRIP_TOOLS=()
TO_STRIP=()
for target in "${TARGETS[@]}"; do
    if is_unstripped_elf "$target"; then
        TO_STRIP+=("$target")
        STRIP_TOOLS+=("$(resolve_strip_tool "$target")")
    fi
done

total_saved=0
for i in "${!TO_STRIP[@]}"; do
    target="${TO_STRIP[$i]}"
    strip_tool="${STRIP_TOOLS[$i]}"
    rel="${target#"$BASE_PATH"/}"
    size_before=$(stat -c %s "$target")
    "$strip_tool" --strip-unneeded "$target"
    size_after=$(stat -c %s "$target")
    saved=$((size_before - size_after))
    total_saved=$((total_saved + saved))
    echo "  ✓ Stripped $rel (saved $((saved / 1024)) KB)"
done

echo "  ✓ Total stripped: $((total_saved / 1024)) KB"
