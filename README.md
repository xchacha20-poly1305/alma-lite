# Alma Lite

Automated Linux repackaging for [Alma](https://alma.now) (`alma-native`) that removes redundant bundled CLI binaries so Alma uses your system-installed tools instead.

## Overview

Upstream Alma (`alma-native`) bundles several standalone third-party CLI tools and redundant runtime/build assets inside `/opt/alma/alma-server/`. This repository repackages upstream Linux releases every 8 hours into native **Pacman**, **RPM** (`zstd`), and **DEB** (`xz`) packages (~363 MB smaller unpacked):

- Removed bundled binaries (use host system `PATH` instead, ~166 MB):
  - `bun` (~89 MB)
  - `uv` (~38 MB)
  - `lark-cli` (~25 MB)
  - `rtk` (~14 MB)
- Slimmed redundant bundled assets & symbols (~197 MB):
  - `resources/web/*.wasm`: removes the uncompressed `.wasm` while keeping `.wasm.gz` (~124 MB; `server.mjs` serves `.wasm.gz` directly with `Content-Encoding: gzip` to browsers)
  - Deduplicates `libonnxruntime.so.1` (~21 MB) and `resources/cli/tui.mjs` (~3.5 MB) via relative symlinks
  - Removes build-time C++ sources and non-Linux assets (`@fugood/whisper.node` sources, `jieba-wasm` non-Node targets, `node-pty` Windows ConPTY/sources, `@types`, and macOS/Windows `AppIcons`, ~32 MB)
  - Strips debug info and unneeded symbols from the bundled Node.js runtime and native addons (~17 MB)
- Retained bundled runtime:
  - `alma-server/runtime/alma-server` (Node.js runtime) is intentionally kept because `better-sqlite3` is compiled against its Node ABI.

### Package Formats & Naming

| Distribution | Format | Package Name | Hard Dependencies |
|---|---|---|---|
| Arch Linux / Manjaro | Pacman (`.pkg.tar.zst`) | `alma-desktop` | `gtk3`, `webkit2gtk-4.1` |
| Fedora / RHEL / openSUSE | RPM (`.rpm`) | `alma` | `gtk3`, `webkit2gtk4.1` |
| Debian / Ubuntu | DEB (`.deb`) | `alma` | `libgtk-3-0 \| libgtk-3-0t64`, `libwebkit2gtk-4.1-0` |

> **Why `alma-desktop` on Arch Linux?** The package name `alma` is already used on the AUR by an unrelated Arch Linux live-USB tool. `alma-desktop` declares `conflicts`/`replaces` for `alma-system`, `alma-desktop-bin`, and `alma-appimage`.

### Architectures

- **x86_64 (`amd64`)** — Built from the upstream `amd64` DEB.
- **aarch64 (`arm64`)** — Built from the upstream `arm64` DEB whenever upstream publishes one for the same version.

## Installation

### Arch Linux

```bash
# Optional: install system tools you use
sudo pacman -S bun uv

wget https://github.com/xchacha20-poly1305/alma-lite/releases/latest/download/alma-desktop-VERSION-1-x86_64.pkg.tar.zst
sudo pacman -U alma-desktop-VERSION-1-x86_64.pkg.tar.zst
```

### Fedora / RHEL / openSUSE

```bash
wget https://github.com/xchacha20-poly1305/alma-lite/releases/latest/download/alma-VERSION-linux-x86_64.rpm
sudo dnf install ./alma-VERSION-linux-x86_64.rpm
```

### Debian / Ubuntu

```bash
wget https://github.com/xchacha20-poly1305/alma-lite/releases/latest/download/alma-VERSION-linux-amd64.deb
sudo apt install ./alma-VERSION-linux-amd64.deb
```

## Optional System Tools

All four unbundled tools are declared as optional dependencies (`optdepends` on Arch, `Suggests` on RPM/DEB) so you are never forced to install distro duplicates if you manage them in `~/.bun/bin`, `~/.local/bin`, or `~/.cargo/bin`:

- **`bun`** — JavaScript/TypeScript runtime for plugins, skills, and local TTS worker
- **`uv`** — Python package and environment manager for skills
- **`rtk`** — CLI proxy for LLM token compression
- **`lark-cli`** — Feishu/Lark integration CLI
- **`herdr-core`** *(Arch Linux `optdepends`)* — Terminal multiplexer and coding-agent session daemon for Herdr integration

`alma-server/lib/server.mjs` is patched at build time so both `bun` and `rtk` resolve from `PATH` and `/usr/bin` (`uv` and `lark-cli` already search `PATH` upstream). A tiny POSIX shell shim is kept at `alma-server/resources/bun/bun` so `~/.local/bin/alma` (written by Alma's CLI installer) delegates to host `bun` and falls back to the bundled Node.js runtime for `resources/cli/alma` if `bun` is not installed.

## Auto-Update

Packages built by this repository rewrite `/opt/alma/app-update.yml` to point at `xchacha20-poly1305/alma-lite` GitHub Releases (with matching `latest-linux.yml`, `latest-linux-arm64.yml`, and `.blockmap` files):

```yaml
provider: generic
url: https://github.com/xchacha20-poly1305/alma-lite/releases/latest/download
channel: latest
product: alma-native
```

- **DEB / RPM**: In-app auto-updates download slimmed packages from this repository instead of overwriting with the upstream bundled build.
- **Pacman**: Upstream `alma-native`'s built-in Go updater (`nupdate`) only recognizes `deb` and `rpm` in `package-type` and does not support `pacman`, so the UI reports auto-update as unsupported on Arch Linux; update via GitHub Releases or your package manager.

To switch back to upstream updates, edit `/opt/alma/app-update.yml`:

```yaml
provider: generic
url: 'https://updates.alma.now/'
channel: latest
product: alma-native
```

## How It Works

1. **Scheduled Check** — GitHub Actions checks `https://updates.alma.now/latest-linux.yml` (and `latest-linux-arm64.yml`) every 8 hours.
2. **Download & Verify** — Downloads the upstream DEB and verifies its SHA-512 checksum.
3. **Extract & Patch** — Runs `scripts/extract-deb.sh` and `scripts/apply-patches.sh` (removes bundled `bun`, `uv`, `lark-cli`, `rtk` and patches `server.mjs` for `PATH` fallback).
4. **Repackage** — Builds reproducible Pacman, RPM, and DEB packages with `nfpm` using `SOURCE_DATE_EPOCH` from the upstream release date, generates `.blockmap` files, and emits `latest-linux*.yml`.
5. **Release & Retention** — Publishes to GitHub Releases and retains downloadable assets for the newest 50 releases.

## Development

### Local Build

```bash
# 1. Run patch unit tests
bash scripts/test-patches.sh

# 2. Extract an upstream DEB
./scripts/extract-deb.sh ./alma-VERSION-linux-amd64.deb

# 3. Build Pacman, RPM, and DEB packages
export SOURCE_DATE_EPOCH=$(date -d "2026-01-01" +%s)
./scripts/build-packages.sh VERSION

# 4. Generate update manifests
./scripts/generate-latest-yml.sh VERSION 2026-01-01T00:00:00Z xchacha20-poly1305 alma-lite
```

## License

This packaging repository is licensed under the MIT License. Alma itself is proprietary software; if this project violates your rights, please contact us to remove it.
