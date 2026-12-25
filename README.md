# Alma Lite

Automated Linux source-build & packaging for [Alma](https://github.com/yetone/alma) (`alma-native`, MIT License) that builds directly from upstream source with source-level patches, omits redundant bundled CLI binaries so Alma uses your host system tools instead, and enables Linux in-app auto-updates across **DEB**, **RPM**, and **Pacman**.

## Overview

Upstream Alma (`alma-native`) bundles several standalone third-party CLI tools and redundant build/non-Linux assets inside `/opt/alma/alma-server/`. This repository checks upstream `yetone/alma` tags every 6 hours, applies clean source patches (`patches/*.patch`), builds natively from source on **x86_64** (`amd64`) and **aarch64** (`arm64`), and packages reproducible **Pacman**, **RPM** (`zstd`), and **DEB** (`xz`) packages (~239 MB smaller unpacked):

- **Omitted bundled binaries** (built via `almapack -vendor none`, using host system `PATH` instead, ~166 MB):
  - `bun` (~89 MB)
  - `uv` (~38 MB)
  - `lark-cli` (~25 MB)
  - `rtk` (~14 MB)
- **Source-level patches (`patches/*.patch`)**:
  - `001-system-path-fallback.patch`: teaches both the Node.js backend (`electron/bunPath.ts`, `electron/tools/rtkBridge.ts`, `electron/tools/shellManager.ts`) and the Go server (`server-go/internal/server/g22_bun.go`, `g28_bash.go`) to resolve host `bun` and `rtk` from `PATH` and standard system directories (`/usr/bin`, `/usr/local/bin`, `~/.bun/bin`, `~/.local/bin`, `~/.cargo/bin`)
  - `002-cli-wrapper-system-bun.patch`: teaches `desktop-native/internal/sidecar/fa6_cli.go` to generate a host-delegating `~/.local/bin/alma` wrapper (host `bun` → fallback to bundled Node.js runtime) when bundled `bun` is absent, eliminating the need for a shim in `resources/bun/bun`
  - `003-linux-auto-update.patch`: extends `desktop-native/internal/nupdate` with native **Pacman** (`pacman -U --noconfirm` via `pkexec`/`gksudo`/`kdesudo`/`beesu`, `.pkg.tar.zst` manifest matching & zstd/xz/gzip magic checks) alongside existing DEB and RPM updaters
  - `004-slim-bundled-assets.patch`: extends `almapack` to deduplicate `libonnxruntime.so.1` (~21 MB) and `resources/cli/tui.mjs` (~3.5 MB) via relative symlinks, and prune build-time C++ sources & non-Linux assets (`@fugood/whisper.node` sources, `jieba-wasm` non-Node targets, `node-pty` Windows ConPTY/sources, `@types`, and macOS/Windows `AppIcons`, ~32 MB)
- **Post-build optimizations**:
  - Builds the AVX2-accelerated `@fugood/whisper.node` addon on x86_64 (matching upstream dictation speed, with automatic generic x86-64 fallback)
  - Strips debug info and unneeded symbols from the bundled Node.js runtime and native addons (~17 MB)
  - Builds without PostHog analytics keys (telemetry off by default)
- **Retained bundled runtime**:
  - `alma-server/runtime/alma-server` (Node.js runtime) is intentionally kept because `better-sqlite3` and other native addons are compiled against its Node ABI.

### Package Formats & Naming

| Distribution | Format | Package Name | Hard Dependencies |
|---|---|---|---|
| Arch Linux / Manjaro | Pacman (`.pkg.tar.zst`) | `alma-desktop` | `gtk3`, `webkit2gtk-4.1` |
| Fedora / RHEL / openSUSE | RPM (`.rpm`) | `alma` | `gtk3`, `webkit2gtk4.1` |
| Debian / Ubuntu | DEB (`.deb`) | `alma` | `libgtk-3-0 \| libgtk-3-0t64`, `libwebkit2gtk-4.1-0` |

> **Why `alma-desktop` on Arch Linux?** The package name `alma` is already used on the AUR by an unrelated Arch Linux live-USB tool. `alma-desktop` declares `conflicts`/`replaces` for `alma-system`, `alma-desktop-bin`, and `alma-appimage`.

### Architectures

- **x86_64 (`amd64`)** — Built natively from `yetone/alma` source on `ubuntu-latest`.
- **aarch64 (`arm64`)** — Built natively from `yetone/alma` source on `ubuntu-26.04-arm`.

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

Both the Node.js and Go servers resolve `bun` and `rtk` from `PATH` and standard system directories (`uv` and `lark-cli` already search `PATH` upstream). `~/.local/bin/alma` (written by Alma's native CLI installer) delegates to host `bun` and falls back to the bundled Node.js runtime for `resources/cli/alma` if `bun` is not installed.

## Auto-Update

Packages built by this repository point `/opt/alma/app-update.yml` at `xchacha20-poly1305/alma-lite` GitHub Releases (with matching `latest-linux.yml`, `latest-linux-arm64.yml`, and `.blockmap` files):

```yaml
provider: generic
url: https://github.com/xchacha20-poly1305/alma-lite/releases/latest/download
channel: latest
product: alma-native
```

- **DEB / RPM / Pacman**: In-app auto-updates are enabled across all three formats (via `pkexec`/`gksudo`/`kdesudo`/`beesu` using `dpkg`, `dnf`/`yum`/`zypper`/`rpm`, or `pacman -U --noconfirm`) and download slimmed source-built packages from this repository.

To switch to upstream official updates, edit `/opt/alma/app-update.yml`:

```yaml
provider: generic
url: 'https://updates.alma.now/'
channel: latest
product: alma-native
```

## How It Works

1. **Scheduled Check** — GitHub Actions checks `yetone/alma` for new `v*` release tags every 6 hours.
2. **Clone & Patch** — Clones `yetone/alma` at `v<version>`, applies `patches/*.patch`, and runs targeted Go unit tests (`scripts/test-source-patches.sh`).
3. **Native Matrix Source Build** — Builds natively in parallel on `ubuntu-latest` (`amd64`) and `ubuntu-26.04-arm` (`arm64`) using `scripts/build-from-source.sh` (`pnpm build:server`, `build:tui`, `build:computer-use-mcp`, AVX2 `whisper.node` on x86_64, `almapack -vendor none -self-test`).
4. **Strip & Package** — Strips unstripped ELF symbols (`scripts/strip-binaries.sh`) and builds reproducible Pacman, RPM (`zstd`), and DEB (`xz`) packages with `nfpm` using `SOURCE_DATE_EPOCH` from the upstream tag commit timestamp, plus `.blockmap` files and `latest-linux*.yml`.
5. **Release & Retention** — Publishes to GitHub Releases and retains downloadable assets for the newest 50 releases.

## Development

### Local Build

```bash
# 1. Clone upstream yetone/alma at the target version
git clone --depth=1 --branch vVERSION https://github.com/yetone/alma.git upstream

# 2. Verify source patches & run targeted Go unit tests
./scripts/test-source-patches.sh upstream

# 3. Build from source and stage into extracted/
./scripts/build-from-source.sh upstream

# 4. Build Pacman, RPM, and DEB packages
export SOURCE_DATE_EPOCH=$(git -C upstream show -s --format=%ct HEAD)
./scripts/build-packages.sh VERSION

# 5. Generate update manifests
./scripts/generate-latest-yml.sh VERSION "$(git -C upstream show -s --format=%cI HEAD)" xchacha20-poly1305 alma-lite
```

## License

Both this packaging repository and upstream [Alma](https://github.com/yetone/alma) are licensed under the **MIT License**.
