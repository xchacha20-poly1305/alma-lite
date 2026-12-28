# Agent Guidelines

This file applies to the whole repository.

## Repository Purpose

This repository builds open-source upstream Alma ([`yetone/alma`](https://github.com/yetone/alma), MIT License) directly from source on Linux with source-level patches (`patches/*.patch`), producing slimmed native **Pacman**, **RPM** (`zstd`), and **DEB** (`xz`) packages that rely on host-provided CLI tools (`bun`, `uv`, `rtk`, `lark-cli`) instead of bundled duplicates, enable Linux in-app auto-updates across all three package formats (including Pacman), and retain the bundled Node.js runtime (`alma-server/runtime/alma-server`) for `better-sqlite3` / native addon ABI compatibility.

The normal pipeline is:

1. Resolve the target upstream `v<version>` tag from `yetone/alma` and clone it into `upstream/` (`--depth=1 --branch v<version>`).
2. Run `scripts/test-source-patches.sh upstream` to verify `patches/*.patch` apply cleanly & idempotently and pass targeted Go unit tests in `desktop-native`, `server-go`, and `linux-computer-use`.
3. Run `scripts/build-from-source.sh upstream <amd64|arm64>` to install JS deps, build `server.mjs` / workers / `tui.mjs` / `alma-computer-use-mcp.mjs`, build AVX2 `whisper.node` (on native `amd64`), run `almapack -vendor none -skip-feed` (with `-self-test` on native builds), stage the built app into `extracted/`, compile `linux-computer-use/` (`alma-computer-use`), and fetch SHA256-verified `agent-sh/computer-use-linux` binaries (`scripts/fetch-computer-use-linux.sh`) into `extracted/data/opt/alma/resources/computer-use/`.
4. Run `scripts/build-packages.sh <version>` to strip unstripped ELF symbols (`scripts/strip-binaries.sh`) and build reproducible Pacman, RPM (`zstd`), and DEB (`xz`) packages + `.blockmap` files via `nfpm`.
5. Run `scripts/generate-latest-yml.sh` for release metadata (`latest-linux.yml` and `latest-linux-arm64.yml`).

Steps 1-4 run natively per architecture (`ubuntu-latest` for `amd64`, `ubuntu-26.04-arm` for `arm64`) in CI. Step 5 merges both architectures into `dist/` and emits `latest-linux.yml` for x86_64 and `latest-linux-arm64.yml` for aarch64.

Always verify source patch changes against a real `yetone/alma` checkout and its Go unit tests.

## Generated Files

- Treat `upstream/`, `extracted/`, `dist/`, `build/`, `.cache/`, downloaded `*.deb` files, `latest-linux*.yml`, and temporary logs as generated local state.
- Do not commit generated package artifacts or upstream checkouts unless the user explicitly asks.
- `scripts/build-from-source.sh` deletes and recreates `extracted/`; that is expected for local verification.

## Source Patch Rules

- Keep all upstream source mutations as clean unified diffs in `patches/NNN-*.patch` applied through `scripts/apply-source-patches.sh`.
- Current source patches:
  - `001-system-path-fallback.patch`: adds host `PATH` and standard directory fallback for `bun` and `rtk` in both the Node.js server (`electron/bunPath.ts`, `electron/tools/rtkBridge.ts`, `electron/tools/shellManager.ts`) and the Go server (`server-go/internal/server/g22_bun.go`, `g28_bash.go`), and decouples `resources/cli/alma` from `resources/bun/bun`.
  - `002-cli-wrapper-system-bun.patch`: updates `desktop-native/internal/sidecar/fa6_cli.go` so `~/.local/bin/alma` delegates to host `bun` (falling back to the bundled Node runtime) when `resources/bun/bun` is not bundled (`-vendor none`).
  - `003-linux-auto-update.patch`: adds native Pacman (`X4KindPacman`, `.pkg.tar.zst`, `pacman -U --noconfirm`) support to `desktop-native/internal/nupdate/` alongside DEB and RPM so in-app auto-updates work on Arch Linux as well as Debian/Fedora/openSUSE.
  - `004-slim-bundled-assets.patch`: extends `desktop-native/cmd/almapack/stage.go` to deduplicate `libonnxruntime.so.1` and `resources/cli/tui.mjs` via relative symlinks, and prune `@fugood/whisper.node` build-time C++ sources, `jieba-wasm` non-Node targets, Linux `node-pty` Windows ConPTY/sources, `@types`, and non-Linux `AppIcons`.
  - `005-linux-computer-use.patch`: enables Linux Computer Use across Node.js/Go helper resolution & platform gates (`computerUseManager.ts`, `computer-use.ts`, `computer-use-register.ts`, `g22_paths.go`, `driver.go`, keeping `g24_recorder.go` scoped to darwin), skills & CLI (`skillsManager.ts`, `offergate.go`, `SKILL.md`, `cu-skill.ts`, `skillinstall.go`, `bin/alma`), and `desktop-native` Settings UI (`winmac_gates.go`, `settings_computeruse.go`, i18n locales).
- Keep `linux-computer-use/` as a standalone Go module speaking Alma's Unix-socket NDJSON protocol. Use `github.com/mark3labs/mcp-go` for the stdio client connecting to `computer-use-linux mcp`.
- Pin only the `agent-sh/computer-use-linux` major.minor series in `scripts/fetch-computer-use-linux.sh`. Resolve the highest stable patch once per CI run and verify all `-gnu` assets against the SHA256 digests from the GitHub Releases API.
- Keep `scripts/apply-source-patches.sh` idempotent: detect unpatched, already-applied (`git apply --reverse --check`), and conflicting/partial states cleanly.
- Keep unit tests in every patch (`g22_bun_test.go`, `g28_bash_test.go`, `fa6_cli_test.go`, `x4_pkg_test.go`, `stage_prune_test.go`, plus Linux Computer Use tests) and run them via `scripts/test-source-patches.sh`.
- Keep `scripts/strip-binaries.sh` idempotent and arch-aware (`x86_64` / `aarch64`) for stripping `alma-server/runtime/alma-server` and unstripped native addons (`better_sqlite3.node`, `pty.node`, `onnxruntime_binding.node`, `sqlite-vec-linux-*/vec0.so`).

## Packaging Rules

- The supported packager is `nfpm`; do not reintroduce `fpm`.
- Unified single variant across all three formats (Pacman, RPM, DEB), installed under `/opt/alma`:
  - Pacman: package name `alma-desktop-lite` (avoids AUR collisions with `alma` and `alma-desktop`), owns `/usr/bin/alma -> /opt/alma/alma` symlink directly, `depends: [gtk3, webkit2gtk-4.1]`, `conflicts`/`replaces: [alma-system, alma-desktop, alma-desktop-bin, alma-appimage]`.
  - RPM: package name `alma`, `depends: [gtk3, webkit2gtk4.1]`, `conflicts`/`replaces: [alma-system]`.
  - DEB: package name `alma`, `depends: [libgtk-3-0 | libgtk-3-0t64, libwebkit2gtk-4.1-0]`, `conflicts`/`replaces: [alma-system]`.
- Package license metadata is `MIT` (matching upstream `yetone/alma`).
- All four unbundled tools (`bun`, `uv`, `rtk`, `lark-cli`) are optional (`suggests` in nfpm -> `optdepends` on Arch, `Suggests` on RPM/DEB). Do not make them hard dependencies. Arch (`alma-desktop-lite`) also lists `herdr-core` in `optdepends`. Optional Linux Computer Use desktop helpers (`xdotool`, `grim`, `wtype`, `ydotool`, plus `wmctrl` on Arch) are also `suggests` only.
- Keep `alma-server/runtime/alma-server` (Node.js) bundled unless native addon ABI compatibility (specifically `better-sqlite3`) is intentionally solved across target distros.
- Keep per-arch update manifests separate (`latest-linux.yml` for x86_64/amd64, `latest-linux-arm64.yml` for aarch64/arm64).
- For Arch packages with `nfpm`, keep explicit top-level `contents` entries. Do not map the entire tree to `dst: /`.

## Reproducibility

- Normalize timestamps after all content mutations, including stripping and generated maintainer scripts.
- Prefer `SOURCE_DATE_EPOCH` from the upstream tag commit timestamp in CI. Locally, `scripts/build-packages.sh` falls back to `git log -1 --format=%ct`.

## Verification

Common checks:

```bash
./scripts/test-source-patches.sh /path/to/yetone-alma
./scripts/build-from-source.sh /path/to/yetone-alma
SOURCE_DATE_EPOCH=<release-epoch> ./scripts/build-packages.sh <version>
./scripts/generate-latest-yml.sh <version> <release-date> <owner> <repo> "<notes>"
git diff --check
```

For source patch changes, at minimum run:

1. `./scripts/test-source-patches.sh <real-upstream-checkout>` (proves clean apply, idempotence, and Go unit tests pass)
2. `git diff --check`

## Documentation

- Keep `README.md` and `README_zh.md` aligned when user-visible package behavior changes.
- Release notes in `.github/workflows/package.yml` describe source build, unbundled tools, package names, and auto-update metadata. Update them when those contracts change.
