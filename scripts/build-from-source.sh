#!/bin/bash
set -euo pipefail

# Build Alma directly from an upstream yetone/alma source checkout, applying
# alma-lite's source patches and packaging with almapack (-vendor none -skip-feed),
# then staging the built app tree into extracted/ for build-packages.sh.
#
# Usage: ./scripts/build-from-source.sh <upstream-repo-dir> [target-arch]
#   target-arch: amd64 | arm64 (defaults to host architecture)
#
# Environment variables:
#   REPO_OWNER           GitHub owner for app-update.yml (default: xchacha20-poly1305)
#   REPO_NAME            GitHub repo for app-update.yml (default: alma-lite)
#   ALMA_VERSION         Override version (default: package.json version)
#   ALMA_NODE            Node binary to bundle (default: node on PATH)
#   ALMA_FETCH_NODE      Fetch Node version from nodejs.org for cross-packaging
#   SKIP_WHISPER_AVX2    Set to 1 to skip building the Linux amd64 AVX2 whisper addon
#   SKIP_SELFTEST        Set to 1 to skip almapack -self-test on native builds

UPSTREAM_DIR="${1:?upstream yetone/alma repository directory required}"
UPSTREAM_DIR="$(cd "$UPSTREAM_DIR" && pwd)"

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"

REPO_OWNER="${REPO_OWNER:-xchacha20-poly1305}"
REPO_NAME="${REPO_NAME:-alma-lite}"

host_arch() {
    case "$(uname -m)" in
        x86_64) echo "amd64" ;;
        aarch64|arm64) echo "arm64" ;;
        *)
            echo "Error: unsupported host architecture: $(uname -m)" >&2
            exit 1
            ;;
    esac
}

HOST_ARCH="$(host_arch)"
TARGET_ARCH="${2:-$HOST_ARCH}"
case "$TARGET_ARCH" in
    amd64|arm64) ;;
    *)
        echo "Error: unsupported target architecture '$TARGET_ARCH' (expected amd64 or arm64)" >&2
        exit 1
        ;;
esac

VERSION="${ALMA_VERSION:-$(node -p "require('$UPSTREAM_DIR/package.json').version")}"
FEED_URL="https://github.com/${REPO_OWNER}/${REPO_NAME}/releases/latest/download"
PACK_OUT="$UPSTREAM_DIR/desktop-native/build/package"

echo "Building Alma Lite v${VERSION} from source"
echo "  Upstream:    $UPSTREAM_DIR"
echo "  Target:      linux/$TARGET_ARCH (host: linux/$HOST_ARCH)"
echo "  Update feed: $FEED_URL"
echo ""

# 1. Apply alma-lite source patches cleanly (idempotent).
"$SCRIPT_DIR/apply-source-patches.sh" "$UPSTREAM_DIR"

# 2. Install JS dependencies (skipping Electron native rebuilds; almapack installs
#    runtime native modules fresh for the bundled Node ABI) and apply upstream's
#    required postinstall patch (patch-ai-clone.mjs).
echo "Installing JS dependencies..."
(
    cd "$UPSTREAM_DIR"
    pnpm install --frozen-lockfile --ignore-scripts
    node scripts/patch-ai-clone.mjs
)

# 3. Build backend server bundle, workers, TUI, and CLI helpers.
echo "Building server, workers, TUI, and MCP helpers..."
(
    cd "$UPSTREAM_DIR"
    pnpm build:server
    pnpm build:tui
    pnpm exec vitest run electron/mcp-servers/approval-target.test.ts
    pnpm build:computer-use-mcp
)

# 4. On native linux/amd64, build the fast AVX2 whisper.node addon (same as official
#    upstream releases, with automatic runtime fallback to generic x86-64).
WHISPER_ENV=()
if [[ "$TARGET_ARCH" == "amd64" && "$HOST_ARCH" == "amd64" && "${SKIP_WHISPER_AVX2:-0}" != "1" ]]; then
    if [[ -n "${ALMA_WHISPER_BINARY:-}" && -f "$ALMA_WHISPER_BINARY" ]]; then
        echo "Using prebuilt ALMA_WHISPER_BINARY: $ALMA_WHISPER_BINARY"
        WHISPER_ENV+=("ALMA_WHISPER_BINARY=$ALMA_WHISPER_BINARY")
    elif [[ -x "$UPSTREAM_DIR/scripts/build-whisper-node-linux.sh" ]] && command -v cmake >/dev/null 2>&1; then
        WHISPER_OUT="$UPSTREAM_DIR/build/whisper-linux-x64-avx2.node"
        echo "Building AVX2 whisper.node for linux/amd64..."
        (
            cd "$UPSTREAM_DIR"
            bash scripts/build-whisper-node-linux.sh "$WHISPER_OUT"
        )
        WHISPER_ENV+=("ALMA_WHISPER_BINARY=$WHISPER_OUT")
    else
        echo "Warning: cmake or build-whisper-node-linux.sh unavailable; shipping prebuilt generic whisper.node" >&2
    fi
fi

# 5. Run almapack with -vendor none (omits bun, uv, rtk, lark-cli), -skip-feed
#    (skip throwaway zip/deb/rpm packaging since build-packages.sh uses nfpm),
#    and our update feed URL.
ALMAPACK_ARGS=(
    -repo "$UPSTREAM_DIR"
    -target "linux/$TARGET_ARCH"
    -version "$VERSION"
    -vendor none
    -feed-url "$FEED_URL"
    -skip-feed
    -out "$PACK_OUT"
)

if [[ -n "${ALMA_FETCH_NODE:-}" ]]; then
    ALMAPACK_ARGS+=(-fetch-node "$ALMA_FETCH_NODE")
elif [[ -n "${ALMA_NODE:-}" ]]; then
    ALMAPACK_ARGS+=(-node "$ALMA_NODE")
else
    # Resolve the real Node.js ELF binary via process.execPath rather than
    # LookPath("node"), because managers such as pnpm/setup place a multicall
    # shim on PATH that breaks once almapack renames it to runtime/alma-server.
    REAL_NODE="$(node -p 'process.execPath')"
    if [[ ! -x "$REAL_NODE" ]]; then
        echo "Error: failed to resolve real Node.js binary via process.execPath: '${REAL_NODE:-empty}'" >&2
        exit 1
    fi
    echo "Resolved real Node.js binary: $REAL_NODE"
    ALMAPACK_ARGS+=(-node "$REAL_NODE")
fi

if [[ "$TARGET_ARCH" == "$HOST_ARCH" && "${SKIP_SELFTEST:-0}" != "1" ]]; then
    ALMAPACK_ARGS+=(-self-test)
fi

echo "Running almapack..."
rm -rf "$PACK_OUT"
(
    cd "$UPSTREAM_DIR/desktop-native"
    # Prevent sharp from attempting to compile against a host-installed libvips
    # instead of bundling its portable prebuilt @img/sharp-linux-* binary.
    export SHARP_IGNORE_GLOBAL_LIBVIPS=1
    env "${WHISPER_ENV[@]}" go run ./cmd/almapack "${ALMAPACK_ARGS[@]}"
)

APP_DIR="$PACK_OUT/app/linux-${TARGET_ARCH}"
if [[ ! -f "$APP_DIR/alma" || ! -f "$APP_DIR/alma-server/lib/server.mjs" || ! -f "$APP_DIR/alma-server/runtime/alma-server" ]]; then
    echo "Error: expected almapack output missing in $APP_DIR" >&2
    ls -la "$APP_DIR" >&2 || true
    exit 1
fi

echo ""
echo "Staging built app into $REPO_ROOT/extracted/..."
STAGE_ROOT="$REPO_ROOT/extracted"
rm -rf "$STAGE_ROOT"
mkdir -p \
    "$STAGE_ROOT/DEBIAN" \
    "$STAGE_ROOT/data/opt/alma" \
    "$STAGE_ROOT/data/opt/Alma" \
    "$STAGE_ROOT/data/usr/share/applications" \
    "$STAGE_ROOT/data/usr/share/icons/hicolor/256x256/apps" \
    "$STAGE_ROOT/data/usr/share/icons/hicolor/512x512/apps"

for entry in "$APP_DIR"/*; do
    base="$(basename "$entry")"
    case "$base" in
        *.deb|*.tar.gz|*.zip|*.blockmap|*.rpm|*.AppImage|*.sha256|*.desktop|*.png|PKGBUILD|.SRCINFO|install.sh)
            continue
            ;;
    esac
    cp -a "$entry" "$STAGE_ROOT/data/opt/alma/$base"
done

# Compat symlink for upgrades from Electron Alma (/opt/Alma/alma -> /opt/alma/alma).
ln -s /opt/alma/alma "$STAGE_ROOT/data/opt/Alma/alma"

# Desktop entry (ensure %U and Open-With + alma:// MIME types).
cat > "$STAGE_ROOT/data/usr/share/applications/alma.desktop" << 'EOF'
[Desktop Entry]
Name=Alma
Comment=AI agent harness and GUI client for herdr
Exec=/opt/alma/alma %U
Icon=alma
Type=Application
Categories=Utility;Development;
MimeType=inode/directory;text/plain;x-scheme-handler/alma;
StartupWMClass=alma
EOF

if [[ -f "$APP_DIR/alma-256x256.png" ]]; then
    cp -a "$APP_DIR/alma-256x256.png" "$STAGE_ROOT/data/usr/share/icons/hicolor/256x256/apps/alma.png"
fi
if [[ -f "$APP_DIR/alma-512x512.png" ]]; then
    cp -a "$APP_DIR/alma-512x512.png" "$STAGE_ROOT/data/usr/share/icons/hicolor/512x512/apps/alma.png"
fi

# DEB/RPM maintainer scripts matching upstream almapack z1DebControl.
cat > "$STAGE_ROOT/DEBIAN/postinst" << 'EOF'
#!/bin/sh
if command -v update-mime-database >/dev/null 2>&1; then update-mime-database /usr/share/mime || true; fi
if command -v update-desktop-database >/dev/null 2>&1; then update-desktop-database /usr/share/applications || true; fi
if command -v gtk-update-icon-cache >/dev/null 2>&1; then gtk-update-icon-cache -q -t -f /usr/share/icons/hicolor || true; fi
if command -v update-alternatives >/dev/null 2>&1; then update-alternatives --remove alma /opt/Alma/alma >/dev/null 2>&1 || true; fi
if command -v alternatives >/dev/null 2>&1; then alternatives --remove alma /opt/Alma/alma >/dev/null 2>&1 || true; fi
if [ -L /usr/bin/alma ] || [ ! -e /usr/bin/alma ]; then ln -sf /opt/alma/alma /usr/bin/alma; fi
if [ -d /opt/Alma ]; then find /opt/Alma -mindepth 1 -depth -type d -empty -delete 2>/dev/null || true; fi
EOF

cat > "$STAGE_ROOT/DEBIAN/postrm" << 'EOF'
#!/bin/sh
if command -v update-mime-database >/dev/null 2>&1; then update-mime-database /usr/share/mime || true; fi
if command -v update-desktop-database >/dev/null 2>&1; then update-desktop-database /usr/share/applications || true; fi
if command -v gtk-update-icon-cache >/dev/null 2>&1; then gtk-update-icon-cache -q -t -f /usr/share/icons/hicolor || true; fi
case "$1" in remove|purge|0) if [ "$(readlink /usr/bin/alma 2>/dev/null)" = /opt/alma/alma ]; then rm -f /usr/bin/alma; fi ;; esac
EOF
chmod +x "$STAGE_ROOT/DEBIAN/postinst" "$STAGE_ROOT/DEBIAN/postrm"

echo "opt/alma" > "$STAGE_ROOT/APP_PATH"
echo "$TARGET_ARCH" > "$STAGE_ROOT/ARCH"

# 6. Build and stage Linux Computer Use adapter + verified computer-use-linux backend.
CU_DEST="$STAGE_ROOT/data/opt/alma/resources/computer-use"
echo "Building alma-computer-use adapter (linux/$TARGET_ARCH)..."
mkdir -p "$CU_DEST"
(
    cd "$REPO_ROOT/linux-computer-use"
    CGO_ENABLED=0 GOOS=linux GOARCH="$TARGET_ARCH" go build -trimpath -ldflags "-s -w" \
        -o "$CU_DEST/alma-computer-use" ./cmd/alma-computer-use
)

echo "Staging computer-use-linux binaries (linux/$TARGET_ARCH)..."
"$SCRIPT_DIR/fetch-computer-use-linux.sh" "$TARGET_ARCH" "$CU_DEST"

for cu_bin in alma-computer-use computer-use-linux computer-use-linux-indicator computer-use-linux-cosmic; do
    if [[ ! -x "$CU_DEST/$cu_bin" ]]; then
        echo "Error: expected executable missing in $CU_DEST/$cu_bin" >&2
        ls -la "$CU_DEST" >&2 || true
        exit 1
    fi
done

echo "✓ Source build staged in $STAGE_ROOT/ (ready for scripts/build-packages.sh $VERSION)"
