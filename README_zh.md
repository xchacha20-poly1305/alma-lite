# Alma Lite

[Alma](https://alma.now)（`alma-native`）的自动化 Linux 重打包项目：移除上游内置的冗余第三方 CLI 二进制，改为使用系统已安装的工具。

## 概览

上游新版 `alma-native` 在 `/opt/alma/alma-server/` 中内置了多个独立的第三方 CLI 工具以及大量冗余资产与调试符号。本仓库每 8 小时自动检查上游更新，将其重新打包为原生的 **Pacman**、**RPM**（`zstd`）和 **DEB**（`xz`）包，总计可减少约 **363 MB** 解压体积：

- 移除的内置二进制（改为通过系统 `PATH` 查找，约 166 MB）：
  - `bun`（约 89 MB）
  - `uv`（约 38 MB）
  - `lark-cli`（约 25 MB）
  - `rtk`（约 14 MB）
- 冗余资产清理、去重与符号裁剪（约 197 MB）：
  - `resources/web/*.wasm`：移除未压缩的 `.wasm`，保留 `.wasm.gz`（约 124 MB；`server.mjs` 会直接以 `Content-Encoding: gzip` 向浏览器返回 `.wasm.gz`）
  - `libonnxruntime.so.1`（约 21 MB）与 `resources/cli/tui.mjs`（约 3.5 MB）改为相对软链去重
  - 移除构建期源码与非 Linux 资产（`@fugood/whisper.node` 的 C++ 源码、`jieba-wasm` 非 Node 目标、`node-pty` Windows ConPTY 与源码、`@types` 类型声明、macOS/Windows `AppIcons`，约 32 MB）
  - 对内置 Node.js 运行时与未裁剪的原生插件执行 `strip --strip-unneeded`（约 17 MB）
- 保留的内置运行时：
  - `alma-server/runtime/alma-server`（Node.js 运行时）予以保留，因为内置的 `better-sqlite3` 原生扩展强绑定其 Node ABI。

### 包格式与命名

| 发行版 | 格式 | 包名 | 硬依赖 |
|---|---|---|---|
| Arch Linux / Manjaro | Pacman (`.pkg.tar.zst`) | `alma-desktop` | `gtk3`、`webkit2gtk-4.1` |
| Fedora / RHEL / openSUSE | RPM (`.rpm`) | `alma` | `gtk3`、`webkit2gtk4.1` |
| Debian / Ubuntu | DEB (`.deb`) | `alma` | `libgtk-3-0 \| libgtk-3-0t64`、`libwebkit2gtk-4.1-0` |

> **为什么 Arch Linux 上包名为 `alma-desktop`？** AUR 中的 `alma` 已被一个制作 Arch Live USB 的同名工具占用。`alma-desktop` 已声明对 `alma-system`、`alma-desktop-bin` 和 `alma-appimage` 的 `conflicts`/`replaces`。

### 支持架构

- **x86_64（`amd64`）** — 基于上游 `amd64` DEB 构建。
- **aarch64（`arm64`）** — 当上游发布同版本 `arm64` DEB 时同步构建。

## 安装

### Arch Linux

```bash
# 可选：安装你需要的系统工具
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

## 可选系统工具

4 个被移除的工具在所有包格式中均声明为可选依赖（Arch 为 `optdepends`，RPM/DEB 为 `Suggests`），不会强迫已通过 `~/.bun/bin`、`~/.local/bin`、`~/.cargo/bin` 安装的用户重复安装：

- **`bun`** — 插件、技能与本地 TTS worker 所需的 JS/TS 运行时
- **`uv`** — 技能所需的 Python 包与环境管理工具
- **`rtk`** — LLM token 压缩代理 CLI
- **`lark-cli`** — 飞书 / Lark 集成 CLI
- **`herdr-core`**（Arch Linux `optdepends`）— Herdr 集成所需的终端复用与编码代理会话守护进程

构建阶段会对 `alma-server/lib/server.mjs` 打补丁，使 `bun` 和 `rtk` 自动查找系统 `PATH` 与 `/usr/bin`（`uv` 和 `lark-cli` 上游已原生支持 `PATH` 回退）。同时在 `alma-server/resources/bun/bun` 保留一个极简 POSIX Shell 包装脚本，使 Alma CLI 包装器（`~/.local/bin/alma`）自动转发到系统 `bun`，并在未安装 `bun` 时回退使用内置 Node.js 运行 `resources/cli/alma`。

## 自动更新

本仓库构建的包会将 `/opt/alma/app-update.yml` 指向 `xchacha20-poly1305/alma-lite` 的 GitHub Releases，并附带 `latest-linux.yml`、`latest-linux-arm64.yml` 及 `.blockmap` 文件：

```yaml
provider: generic
url: https://github.com/xchacha20-poly1305/alma-lite/releases/latest/download
channel: latest
product: alma-native
```

- **DEB / RPM**：应用内自动更新会拉取本仓库的去重包，不会被上游完整包覆盖。
- **Pacman**：上游 `alma-native` 内置的 Go 更新器（`nupdate`）仅识别 `deb` 和 `rpm` 的 `package-type`，不支持 `pacman`，因此 Arch Linux 下界面会提示不支持自动更新，请通过 GitHub Releases 或包管理器更新。

如需切回官方更新源，编辑 `/opt/alma/app-update.yml` 为：

```yaml
provider: generic
url: 'https://updates.alma.now/'
channel: latest
product: alma-native
```

## 许可证

本打包脚本仓库采用 MIT 许可证。Alma 本体为闭源软件，如本项目侵犯了您的权益，请联系我们删除。
