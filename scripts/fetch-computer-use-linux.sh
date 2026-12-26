#!/bin/bash
set -euo pipefail

# Usage: ./scripts/fetch-computer-use-linux.sh --resolve
#        ./scripts/fetch-computer-use-linux.sh <amd64|arm64> <dest-dir>
# COMPUTER_USE_LINUX_RELEASE   JSON from --resolve, shared by both CI architectures
# COMPUTER_USE_LINUX_LOCAL_DIR Pre-staged binaries to verify instead of downloading
# COMPUTER_USE_LINUX_CACHE_DIR Download cache root

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
readonly REPO="agent-sh/computer-use-linux"
readonly PREFIX="v0.7."

resolve_release() {
    # Releases are ordered by publication date, not by patch number.
    gh api --paginate "repos/$REPO/releases?per_page=100" |
        jq -cse --arg prefix "$PREFIX" '
            [.[][] | select(.draft == false and .prerelease == false)
             | select(.tag_name | startswith($prefix) and (ltrimstr($prefix) | test("^(0|[1-9][0-9]*)$")))]
            | max_by(.tag_name | ltrimstr($prefix) | tonumber)
            | if . == null then error("No stable release for " + $prefix + "x") else . end
            | {tag: .tag_name, digests: (.assets | map(
                select(.state == "uploaded" and (.name | endswith("-gnu")))
                | {key: .name, value: .digest}) | from_entries)}
        '
}

if [[ ${1:-} == --resolve ]]; then
    resolve_release
    exit 0
fi

ARCH="${1:?target architecture required (amd64 or arm64)}"
DEST_DIR="${2:?destination directory required}"
case "$ARCH" in
    amd64) TRIPLE=x86_64-unknown-linux-gnu ;;
    arm64) TRIPLE=aarch64-unknown-linux-gnu ;;
    *) echo "Error: unsupported architecture '$ARCH'" >&2; exit 1 ;;
esac

release="${COMPUTER_USE_LINUX_RELEASE:-}"
if [[ -z "$release" ]]; then
    release=$(resolve_release)
fi
tag=$(jq -er '.tag' <<<"$release")
if [[ "$tag" != "$PREFIX"* || ! ${tag#"$PREFIX"} =~ ^(0|[1-9][0-9]*)$ ]]; then
    echo "Error: expected a stable ${PREFIX}x release, got $tag" >&2
    exit 1
fi

BIN_NAMES=(computer-use-linux computer-use-linux-indicator computer-use-linux-cosmic)
declare -A checksums
for bin in "${BIN_NAMES[@]}"; do
    asset="$bin-$TRIPLE"
    digest=$(jq -r --arg asset "$asset" '.digests[$asset] // empty' <<<"$release")
    if [[ ! "$digest" =~ ^sha256:([a-fA-F0-9]{64})$ ]]; then
        echo "Error: missing or invalid GitHub SHA256 digest for $tag/$asset" >&2
        exit 1
    fi
    checksums[$bin]="${BASH_REMATCH[1],,}"
done

verify_sha256() {
    local actual
    actual=$(sha256sum < "$1") || return 1
    if [[ "${actual%% *}" != "$2" ]]; then
        echo "Error: SHA256 mismatch for $1 (expected $2, got ${actual%% *})" >&2
        return 1
    fi
}

cache_root="${COMPUTER_USE_LINUX_CACHE_DIR:-$SCRIPT_DIR/../.cache/computer-use-linux}"
cache_dir="$cache_root/$tag/$ARCH"
local_dir="${COMPUTER_USE_LINUX_LOCAL_DIR:-}"
tmp_dir=$(mktemp -d)
trap 'rm -rf "$tmp_dir"' EXIT

echo "Installing $REPO $tag ($ARCH) -> $DEST_DIR"
for bin in "${BIN_NAMES[@]}"; do
    asset="$bin-$TRIPLE"
    expected="${checksums[$bin]}"
    if [[ -n "$local_dir" ]]; then
        src="$local_dir/$bin"
        if [[ ! -f "$src" ]]; then
            src="$local_dir/$asset"
        fi
        verify_sha256 "$src" "$expected"
    else
        src="$cache_dir/$asset"
        if [[ -f "$src" ]] && verify_sha256 "$src" "$expected"; then
            echo "  Using verified cache: $asset"
        else
            echo "  Downloading $asset"
            mkdir -p "$cache_dir"
            gh release download "$tag" -R "$REPO" -p "$asset" -O "$tmp_dir/$asset"
            verify_sha256 "$tmp_dir/$asset" "$expected"
            mv -f "$tmp_dir/$asset" "$src"
        fi
    fi
    install -m 0755 "$src" "$tmp_dir/$bin"
done
mkdir -p "$DEST_DIR"
install -m 0755 -t "$DEST_DIR" "${BIN_NAMES[@]/#/$tmp_dir/}"
echo "✓ Installed SHA256-verified computer-use-linux $tag ($ARCH)"
