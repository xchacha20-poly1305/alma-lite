# Agent Guidelines

This file applies to the whole repository.

## Repository Purpose

This repository repackages upstream Alma Linux (`alma-native`) releases into slimmed native packages that rely on host-provided CLI tools (`bun`, `uv`, `rtk`, `lark-cli`) instead of bundled duplicates, while retaining the bundled Node.js runtime (`alma-server/runtime/alma-server`) for `better-sqlite3` ABI compatibility.

The normal pipeline is:

1. Fetch upstream `latest-linux.yml` (and `latest-linux-arm64.yml`; arm64 is built only when it reports the same version).
2. Download and checksum the upstream amd64 DEB (and the arm64 DEB when available).
3. Run `scripts/extract-deb.sh` to create `extracted/`.
4. Run `scripts/apply-patches.sh` against the extracted Alma app (`extracted/data/$(cat extracted/APP_PATH)`).
5. Run `scripts/build-packages.sh <version>`.
6. Run `scripts/generate-latest-yml.sh` for release metadata (`latest-linux.yml` and `latest-linux-arm64.yml`).

Steps 3-5 run once per architecture against the same `extracted/` directory; `scripts/build-packages.sh` derives `x86_64`/`aarch64` and `amd64`/`arm64` from `extracted/DEBIAN/control`. Step 6 emits `latest-linux.yml` for x86_64 and `latest-linux-arm64.yml` for aarch64 based on which packages exist in `dist/`.

Prefer proving changes against the real upstream DEB whenever a failure comes from an upstream bundle change. Synthetic fixtures are useful guardrails, but they do not replace a real upstream `server.mjs` preflight.

## Generated Files

- Treat `extracted/`, `dist/`, downloaded `*.deb` files, `latest-linux*.yml`, and temporary logs as generated local state.
- Do not commit generated package artifacts unless the user explicitly asks.
- `scripts/extract-deb.sh` deletes and recreates `extracted/`; that is expected for local verification.

## Patch Pipeline Rules

- Keep all maintained upstream app mutations in `scripts/patches/NNN-*.sh` and run them through `scripts/apply-patches.sh`.
- Current patches:
  - `001-unbundle-cli-tools.sh`: removes bundled `uv`, `lark-cli`, and `rtk`, and replaces bundled `bun/bun` with a lightweight POSIX shell shim that delegates to host `bun` (and falls back to the bundled Node runtime for `resources/cli/alma` when host `bun` is absent) so `~/.local/bin/alma` and `alma`'s native CLI installer keep working.
  - `002-system-path-fallback.sh`: patches `alma-server/lib/server.mjs` so `bun` skips the shim in `resources/bun/bun` and resolves host `bun` from `process.env.PATH` / `~/.bun/bin` / `~/.local/bin` / `/usr/local/bin` / `/usr/bin`, and `rtk` falls back to `process.env.PATH` / `/usr/bin` (`uv` and `lark-cli` already search `PATH` upstream).
  - `003-slim-bundled-assets.sh`: strictly removes uncompressed `resources/web/*.wasm` (keeping `*.wasm.gz`), deduplicates `libonnxruntime.so.1` and `resources/cli/tui.mjs` via relative symlinks (after SHA-256 verification), and removes build-time/non-Linux assets (`@fugood/whisper.node` C++ sources, `jieba-wasm` non-Node targets, `node-pty` Windows ConPTY/sources, `@types`, and macOS/Windows `AppIcons`).
  - `004-strip-binaries.sh`: strictly strips (`--strip-unneeded`, arch-aware for x86_64/aarch64) `alma-server/runtime/alma-server` and unstripped native addons (`better_sqlite3.node`, `pty.node`, `onnxruntime_binding.node`, `sqlite-vec-linux-*/vec0.so`).
- Upstream Alma ships minified JavaScript in `alma-server/lib/server.mjs`. Do not key patches on one release's minified variable names. Match stable semantics and capture aliases by regex where needed.
- Patch scripts must detect all of these states explicitly: unpatched, already patched, duplicate marker, and partial patch.
- Keep patch scripts idempotent. A second run against the same extracted app must skip cleanly.
- When replacement text contains JavaScript syntax that is meaningful to Perl or the shell, pass it through environment variables and Perl `BEGIN` variables instead of fragile inline quoting.

## Packaging Rules

- The supported packager is `nfpm`; do not reintroduce `fpm`.
- Unified single variant across all three formats (Pacman, RPM, DEB), installed under `/opt/alma`:
  - Pacman: package name `alma-desktop` (avoids AUR collision with the unrelated `alma` live-USB tool), owns `/usr/bin/alma -> /opt/alma/alma` symlink directly, `depends: [gtk3, webkit2gtk-4.1]`, `conflicts`/`replaces: [alma-system, alma-desktop-bin, alma-appimage]`.
  - RPM: package name `alma`, `depends: [gtk3, webkit2gtk4.1]`, `conflicts`/`replaces: [alma-system]`.
  - DEB: package name `alma`, `depends: [libgtk-3-0 | libgtk-3-0t64, libwebkit2gtk-4.1-0]`, `conflicts`/`replaces: [alma-system]`.
- All four unbundled tools (`bun`, `uv`, `rtk`, `lark-cli`) are optional (`suggests` in nfpm -> `optdepends` on Arch, `Suggests` on RPM/DEB). Do not make them hard dependencies. Arch (`alma-desktop`) also lists `herdr-core` in `optdepends`.
- Keep `alma-server/runtime/alma-server` (Node.js) bundled unless native addon ABI compatibility (specifically `better-sqlite3`) is intentionally solved.
- Keep per-arch update manifests separate (`latest-linux.yml` for x86_64/amd64, `latest-linux-arm64.yml` for aarch64/arm64).
- For Arch packages with `nfpm`, keep explicit top-level `contents` entries. Do not map the entire tree to `dst: /`.

## Reproducibility

- Normalize timestamps after all content mutations, including patching and generated maintainer scripts.
- Prefer `SOURCE_DATE_EPOCH` from the upstream release date in CI. Locally, `scripts/build-packages.sh` falls back to `git log -1 --format=%ct`.

## Verification

Common checks:

```bash
bash scripts/test-patches.sh
./scripts/extract-deb.sh ./alma-<version>-linux-amd64.deb
./scripts/apply-patches.sh "extracted/data/$(cat extracted/APP_PATH)"
./scripts/apply-patches.sh "extracted/data/$(cat extracted/APP_PATH)"
SOURCE_DATE_EPOCH=<release-epoch> ./scripts/build-packages.sh <version>
./scripts/generate-latest-yml.sh <version> <release-date> <owner> <repo> "<notes>"
git diff --check
```

For patch drift fixes, at minimum run:

1. `bash scripts/test-patches.sh`
2. `./scripts/extract-deb.sh <real-upstream.deb>`
3. `./scripts/apply-patches.sh "extracted/data/$(cat extracted/APP_PATH)"`
4. The same `apply-patches.sh` command a second time to prove idempotence

## Documentation

- Keep `README.md` and `README_zh.md` aligned when user-visible package behavior changes.
- Release notes in `.github/workflows/package.yml` describe unbundled tools, package names, and auto-update metadata. Update them when those contracts change.
