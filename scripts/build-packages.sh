#!/bin/bash
set -euo pipefail

# Build unbundled Pacman, RPM, and DEB packages for Alma using nfpm.
# Expects extracted/ produced by scripts/build-from-source.sh.
# Usage: ./scripts/build-packages.sh <VERSION>

VERSION="${1:?VERSION required}"
REPO_OWNER="${REPO_OWNER:-xchacha20-poly1305}"
REPO_NAME="${REPO_NAME:-alma-lite}"

if [[ ! -f "extracted/APP_PATH" || ! -f "extracted/ARCH" ]]; then
    echo "Error: Run scripts/build-from-source.sh first" >&2
    exit 1
fi

APP_PATH=$(cat extracted/APP_PATH)
BASE_PATH="extracted/data/$APP_PATH"

# Derive architectures from extracted/ARCH so amd64 and arm64 share one pipeline.
DEB_ARCH=$(tr -d '[:space:]' < extracted/ARCH)
case "$DEB_ARCH" in
    amd64) PKG_ARCH="x86_64" ;;
    arm64) PKG_ARCH="aarch64" ;;
    *)
        echo "Error: unsupported staged architecture: '${DEB_ARCH:-unknown}'" >&2
        exit 1
        ;;
esac

# Set SOURCE_DATE_EPOCH for reproducible builds if not already set.
if [[ -z "${SOURCE_DATE_EPOCH:-}" ]]; then
    if SOURCE_DATE_EPOCH=$(git log -1 --format=%ct 2>/dev/null); then
        echo "SOURCE_DATE_EPOCH not set, using git HEAD timestamp: $SOURCE_DATE_EPOCH" >&2
    else
        SOURCE_DATE_EPOCH=$(date +%s)
        echo "Warning: SOURCE_DATE_EPOCH not set and git timestamp unavailable, using current time: $SOURCE_DATE_EPOCH" >&2
    fi
fi
export SOURCE_DATE_EPOCH

format_epoch() {
    date -d "@$SOURCE_DATE_EPOCH" 2>/dev/null || date -r "$SOURCE_DATE_EPOCH" 2>/dev/null
}

format_epoch_rfc3339() {
    date -u -d "@$SOURCE_DATE_EPOCH" "+%Y-%m-%dT%H:%M:%SZ" 2>/dev/null || date -u -r "$SOURCE_DATE_EPOCH" "+%Y-%m-%dT%H:%M:%SZ" 2>/dev/null
}

normalize_timestamps() {
    local path
    for path in "$@"; do
        [[ -e "$path" || -L "$path" ]] || continue
        find "$path" -exec touch -h -d "@${SOURCE_DATE_EPOCH}" {} + 2>/dev/null || true
    done
}

normalize_package() {
    local package_path="$1"
    [[ -f "$package_path" ]] || return 0
    touch -h -d "@${SOURCE_DATE_EPOCH}" "$package_path" 2>/dev/null || true
}

set_package_type() {
    local app_dir="$1"
    local package_type="$2"

    printf '%s\n' "$package_type" > "$app_dir/package-type"
    normalize_package "$app_dir/package-type"
}

prepare_app_builder_candidate() {
    local candidate="$1"

    [[ -f "$candidate" ]] || return 1
    if [[ ! -x "$candidate" ]]; then
        chmod +x "$candidate" 2>/dev/null || return 1
    fi
    echo "$candidate"
}

resolve_app_builder() {
    local candidate
    local npm_root

    if [[ -n "${APP_BUILDER_PATH:-}" ]] && prepare_app_builder_candidate "$APP_BUILDER_PATH"; then
        return 0
    fi

    if command -v node >/dev/null 2>&1; then
        if candidate=$(node -p 'require("app-builder-bin").appBuilderPath' 2>/dev/null) && prepare_app_builder_candidate "$candidate"; then
            return 0
        fi

        if command -v npm >/dev/null 2>&1; then
            npm_root=$(npm root -g 2>/dev/null || true)
            if [[ -n "$npm_root" ]] && candidate=$(NODE_PATH="$npm_root" node -p 'require("app-builder-bin").appBuilderPath' 2>/dev/null) && prepare_app_builder_candidate "$candidate"; then
                return 0
            fi
        fi
    fi

    if command -v app-builder >/dev/null 2>&1; then
        command -v app-builder
        return 0
    fi

    echo "Error: app-builder not found. Install app-builder-bin or set APP_BUILDER_PATH." >&2
    return 1
}

generate_blockmap() {
    local package_path="$1"
    local blockmap_path="${package_path}.blockmap"

    if [[ "${SKIP_BLOCKMAP:-0}" == "1" ]]; then
        return 0
    fi

    APP_BUILDER_PATH=$(resolve_app_builder)
    "$APP_BUILDER_PATH" blockmap \
        --input "$package_path" \
        --output "$blockmap_path" >/dev/null
    normalize_package "$blockmap_path"
}

NFPM_MTIME="$(format_epoch_rfc3339)"

append_yaml_list() {
    local config_path="$1"
    local field="$2"
    shift 2

    [[ $# -gt 0 ]] || return 0
    printf '%s:\n' "$field" >> "$config_path"
    local item
    for item in "$@"; do
        printf '  - "%s"\n' "$item" >> "$config_path"
    done
}

append_script_if_exists() {
    local config_path="$1"
    local script_key="$2"
    local script_path="$3"

    [[ -f "$script_path" ]] || return 0
    printf '  %s: %s\n' "$script_key" "$script_path" >> "$config_path"
}

append_scripts_section() {
    local config_path="$1"
    shift

    local has_scripts=0
    local script_path
    for script_path in "$@"; do
        if [[ -f "$script_path" ]]; then
            has_scripts=1
            break
        fi
    done

    [[ "$has_scripts" -eq 1 ]] || return 0
    echo "scripts:" >> "$config_path"
}

append_contents() {
    local config_path="$1"
    local source_dir="$2"

    local path
    local base
    local has_contents=0

    echo "contents:" >> "$config_path"
    for path in "$source_dir"/* "$source_dir"/.[!.]* "$source_dir"/..?*; do
        [[ -e "$path" || -L "$path" ]] || continue
        base=$(basename "$path")
        has_contents=1
        printf '  - src: %s\n' "$path" >> "$config_path"
        printf '    dst: /%s\n' "$base" >> "$config_path"
        if [[ -d "$path" && ! -L "$path" ]]; then
            printf '    type: tree\n' >> "$config_path"
        fi
    done

    if [[ "$has_contents" -eq 0 ]]; then
        echo "Error: no package contents found in $source_dir" >&2
        exit 1
    fi
}

write_nfpm_header() {
    local config_path="$1"
    local package_name="$2"
    local arch="$3"
    local description="$4"
    local source_dir="$5"

    cat > "$config_path" << EOF
name: $package_name
arch: $arch
platform: linux
version: $VERSION
release: "1"
version_schema: none
section: utils
priority: optional
maintainer: $MAINTAINER
description: $description
vendor: $VENDOR
homepage: $URL
license: $LICENSE
mtime: $NFPM_MTIME
EOF

    append_contents "$config_path" "$source_dir"
}

build_nfpm_package() {
    local config_path="$1"
    local packager="$2"
    local target_path="$3"

    nfpm package \
        --config "$config_path" \
        --packager "$packager" \
        --target "$target_path"
    normalize_package "$target_path"
    generate_blockmap "$target_path"
}

echo "Building Alma Lite packages for v$VERSION ($PKG_ARCH / $DEB_ARCH)"
echo "Source: $BASE_PATH (arch: $DEB_ARCH)"
echo "Update repo: ${REPO_OWNER}/${REPO_NAME}"
echo "SOURCE_DATE_EPOCH: $SOURCE_DATE_EPOCH ($(format_epoch))"
echo "nFPM mtime: $NFPM_MTIME"
echo ""

mkdir -p dist

# Strip debug symbols from bundled Node.js runtime and unstripped native addons.
./scripts/strip-binaries.sh "$BASE_PATH"

# Point app-update.yml to this repository's GitHub Releases (alma-native nupdate reads url/channel/product).
echo "Updating app-update.yml..."
cat > "$BASE_PATH/app-update.yml" << EOF
provider: generic
url: https://github.com/${REPO_OWNER}/${REPO_NAME}/releases/latest/download
channel: latest
product: alma-native
EOF

# Create pacman-specific desktop/icon cache hook scripts (pacman owns /usr/bin/alma directly).
cat > extracted/pacman-postinst.sh << 'EOF'
#!/bin/sh
if command -v update-mime-database >/dev/null 2>&1; then update-mime-database /usr/share/mime || true; fi
if command -v update-desktop-database >/dev/null 2>&1; then update-desktop-database /usr/share/applications || true; fi
if command -v gtk-update-icon-cache >/dev/null 2>&1; then gtk-update-icon-cache -q -t -f /usr/share/icons/hicolor || true; fi
EOF
chmod +x extracted/pacman-postinst.sh

# Normalize timestamps after all content mutations.
echo "Normalizing file timestamps..."
normalize_timestamps extracted/data extracted/DEBIAN extracted/pacman-postinst.sh
echo "  ✓ Timestamps normalized to $(format_epoch)"
echo ""

# Common metadata
DESCRIPTION="Elegant AI Provider Orchestration (built from source; uses system bun, uv, rtk, and lark-cli)"
VENDOR="Alma"
MAINTAINER="安容 <HystericalDragons@proton.me>"
LICENSE="MIT"
URL="https://github.com/yetone/alma"

PACMAN_PKG="dist/alma-desktop-lite-${VERSION}-1-${PKG_ARCH}.pkg.tar.zst"
RPM_PKG="dist/alma-${VERSION}-linux-${PKG_ARCH}.rpm"
DEB_PKG="dist/alma-${VERSION}-linux-${DEB_ARCH}.deb"

# =============================================================================
# 1. Pacman (Arch Linux, Manjaro, etc.) — named alma-desktop-lite
# =============================================================================
echo "[1/3] Building Pacman package (alma-desktop-lite)..."
set_package_type "$BASE_PATH" pacman
write_nfpm_header extracted/nfpm-archlinux.yaml \
    alma-desktop-lite \
    "$PKG_ARCH" \
    "$DESCRIPTION" \
    extracted/data
cat >> extracted/nfpm-archlinux.yaml << EOF
  - src: /opt/alma/alma
    dst: /usr/bin/alma
    type: symlink
EOF
append_yaml_list extracted/nfpm-archlinux.yaml depends \
    "gtk3" \
    "webkit2gtk-4.1"
append_yaml_list extracted/nfpm-archlinux.yaml suggests \
    "bun: JavaScript/TypeScript runtime for plugins, skills, and local TTS worker" \
    "uv: Python package and environment manager for skills" \
    "rtk: CLI proxy for LLM token compression" \
    "lark-cli: Feishu/Lark integration CLI" \
    "herdr-core: Terminal multiplexer and coding-agent session daemon for Herdr integration" \
    "xdotool: X11 input automation helper for Linux Computer Use" \
    "wmctrl: X11 window listing helper for Linux Computer Use" \
    "grim: Wayland screenshot helper for wlroots compositors (Sway/Hyprland/niri)" \
    "wtype: Wayland virtual keyboard helper for wlroots compositors" \
    "ydotool: Generic Wayland input helper for Linux Computer Use"
append_yaml_list extracted/nfpm-archlinux.yaml conflicts \
    "alma-system" \
    "alma-desktop" \
    "alma-desktop-bin" \
    "alma-appimage"
append_yaml_list extracted/nfpm-archlinux.yaml replaces \
    "alma-system" \
    "alma-desktop" \
    "alma-desktop-bin" \
    "alma-appimage"
cat >> extracted/nfpm-archlinux.yaml << EOF
archlinux:
  packager: $MAINTAINER
EOF
append_scripts_section extracted/nfpm-archlinux.yaml extracted/pacman-postinst.sh
append_script_if_exists extracted/nfpm-archlinux.yaml postinstall extracted/pacman-postinst.sh
append_script_if_exists extracted/nfpm-archlinux.yaml postremove extracted/pacman-postinst.sh
build_nfpm_package extracted/nfpm-archlinux.yaml archlinux "$PACMAN_PKG"
echo "  ✓ Created: $PACMAN_PKG"
echo ""

# =============================================================================
# 2. RPM (Fedora, RHEL, openSUSE, etc.) — named alma
# =============================================================================
echo "[2/3] Building RPM package (alma)..."
set_package_type "$BASE_PATH" rpm
write_nfpm_header extracted/nfpm-rpm.yaml \
    alma \
    "$PKG_ARCH" \
    "$DESCRIPTION" \
    extracted/data
append_yaml_list extracted/nfpm-rpm.yaml depends \
    "gtk3" \
    "webkit2gtk4.1"
append_yaml_list extracted/nfpm-rpm.yaml suggests \
    "bun" \
    "uv" \
    "rtk" \
    "lark-cli" \
    "xdotool" \
    "grim" \
    "wtype" \
    "ydotool"
append_yaml_list extracted/nfpm-rpm.yaml conflicts \
    "alma-system"
append_yaml_list extracted/nfpm-rpm.yaml replaces \
    "alma-system"
cat >> extracted/nfpm-rpm.yaml << EOF
rpm:
  summary: $DESCRIPTION
  compression: zstd
EOF
append_scripts_section extracted/nfpm-rpm.yaml extracted/DEBIAN/postinst extracted/DEBIAN/postrm
append_script_if_exists extracted/nfpm-rpm.yaml postinstall extracted/DEBIAN/postinst
append_script_if_exists extracted/nfpm-rpm.yaml postremove extracted/DEBIAN/postrm
build_nfpm_package extracted/nfpm-rpm.yaml rpm "$RPM_PKG"
echo "  ✓ Created: $RPM_PKG"
echo ""

# =============================================================================
# 3. DEB (Debian, Ubuntu, etc.) — named alma
# =============================================================================
echo "[3/3] Building DEB package (alma)..."
set_package_type "$BASE_PATH" deb
write_nfpm_header extracted/nfpm-deb.yaml \
    alma \
    "$DEB_ARCH" \
    "$DESCRIPTION" \
    extracted/data
append_yaml_list extracted/nfpm-deb.yaml depends \
    "libgtk-3-0 | libgtk-3-0t64" \
    "libwebkit2gtk-4.1-0"
append_yaml_list extracted/nfpm-deb.yaml suggests \
    "bun" \
    "uv" \
    "rtk" \
    "lark-cli" \
    "xdotool" \
    "grim" \
    "wtype" \
    "ydotool"
append_yaml_list extracted/nfpm-deb.yaml conflicts \
    "alma-system"
append_yaml_list extracted/nfpm-deb.yaml replaces \
    "alma-system"
cat >> extracted/nfpm-deb.yaml << EOF
deb:
  compression: xz
EOF
append_scripts_section extracted/nfpm-deb.yaml extracted/DEBIAN/postinst extracted/DEBIAN/postrm
append_script_if_exists extracted/nfpm-deb.yaml postinstall extracted/DEBIAN/postinst
append_script_if_exists extracted/nfpm-deb.yaml postremove extracted/DEBIAN/postrm
build_nfpm_package extracted/nfpm-deb.yaml deb "$DEB_PKG"
echo "  ✓ Created: $DEB_PKG"
echo ""

# =============================================================================
# Summary
# =============================================================================
echo "==================================="
echo "Build complete!"
echo "==================================="
echo ""
ls -lh "$PACMAN_PKG" "$RPM_PKG" "$DEB_PKG" 2>/dev/null | awk '{print "  " $9, "(" $5 ")"}'
echo ""
echo "Total packages in dist/: $(ls -1 dist/*.{rpm,pkg.tar.zst,deb} 2>/dev/null | wc -l)"
echo "Total blockmaps in dist/: $(ls -1 dist/*.blockmap 2>/dev/null | wc -l)"
