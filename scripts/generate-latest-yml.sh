#!/bin/bash
set -euo pipefail

# Generate latest-linux.yml and latest-linux-arm64.yml for auto-update.
# Usage: ./scripts/generate-latest-yml.sh <VERSION> <RELEASE_DATE> <REPO_OWNER> <REPO_NAME> [RELEASE_NOTES]

VERSION="${1:?VERSION required}"
RELEASE_DATE="${2:?RELEASE_DATE required}"
REPO_OWNER="${3:?REPO_OWNER required}"
REPO_NAME="${4:?REPO_NAME required}"
RELEASE_NOTES="${5:-Release notes for Alma v${VERSION}

For full details, visit: https://alma.now}"

echo "Generating update manifests for version $VERSION..."

calculate_sha512() {
    local file="$1"
    if [[ -f "$file" ]]; then
        sha512sum "$file" | awk '{print $1}' | xxd -r -p | base64 -w 0
    else
        echo "Error: File not found: $file" >&2
        return 1
    fi
}

get_size() {
    local file="$1"
    if [[ -f "$file" ]]; then
        stat -c%s "$file" 2>/dev/null || stat -f%z "$file" 2>/dev/null
    else
        echo "0"
    fi
}

add_package_file() {
    local output_file="$1"
    local file="$2"
    local format="$3"
    local arch="$4"
    local blockmap_file="${file}.blockmap"

    if [[ ! -f "$file" ]]; then
        return 0
    fi

    local url sha512 size
    url=$(basename "$file")
    sha512=$(calculate_sha512 "$file")
    size=$(get_size "$file")

    cat >> "$output_file" << EOF
  - url: ${url}
    sha512: ${sha512}
    size: ${size}
EOF

    if [[ -f "$blockmap_file" ]]; then
        local blockmap_size
        blockmap_size=$(get_size "$blockmap_file")
        printf '    blockMapSize: %s\n' "$blockmap_size" >> "$output_file"
    elif [[ "${SKIP_BLOCKMAP:-0}" != "1" ]]; then
        echo "Error: Missing blockmap for $file: $blockmap_file" >&2
        return 1
    fi

    cat >> "$output_file" << EOF
    format: ${format}
    arch: ${arch}
EOF
}

write_arch_manifest() {
    local pkg_arch="$1"
    local deb_arch="$2"
    local suffix="$3"
    local latest_file="dist/latest-linux${suffix}.yml"

    local deb_file="dist/alma-${VERSION}-linux-${deb_arch}.deb"
    local rpm_file="dist/alma-${VERSION}-linux-${pkg_arch}.rpm"
    local pacman_file="dist/alma-desktop-lite-${VERSION}-1-${pkg_arch}.pkg.tar.zst"

    if [[ ! -f "$deb_file" && ! -f "$rpm_file" && ! -f "$pacman_file" ]]; then
        echo "Skipping ${pkg_arch}: no packages found in dist/"
        return 0
    fi

    local default_file=""
    if [[ -f "$deb_file" ]]; then
        default_file="$deb_file"
    elif [[ -f "$rpm_file" ]]; then
        default_file="$rpm_file"
    else
        default_file="$pacman_file"
    fi

    cat > "$latest_file" << EOF
version: ${VERSION}
product: alma-native
releaseDate: '${RELEASE_DATE}'
files:
EOF

    add_package_file "$latest_file" "$deb_file" deb "$deb_arch"
    add_package_file "$latest_file" "$rpm_file" rpm "$pkg_arch"
    add_package_file "$latest_file" "$pacman_file" pacman "$pkg_arch"

    cat >> "$latest_file" << EOF
path: $(basename "$default_file")
sha512: $(calculate_sha512 "$default_file")
releaseNotes: |
$(echo "$RELEASE_NOTES" | sed 's/^/  /')

  ---

  **Package Information:**
  - Built directly from yetone/alma source (MIT) with source-level patches
  - Bundled bun, uv, rtk, and lark-cli are omitted (-vendor none) so host system binaries are used
  - Linux in-app auto-update is enabled for DEB, RPM, and Pacman installs
  - Bundled Node.js runtime is retained for native addon ABI compatibility
  - For installation instructions, visit: https://github.com/${REPO_OWNER}/${REPO_NAME}
EOF

    echo "✓ Generated: $latest_file"
    cat "$latest_file"
}

mkdir -p dist

write_arch_manifest x86_64 amd64 ""
write_arch_manifest aarch64 arm64 "-arm64"

if [[ ! -f dist/latest-linux.yml && ! -f dist/latest-linux-arm64.yml ]]; then
    echo "Error: no packages found in dist/ for version $VERSION" >&2
    exit 1
fi
