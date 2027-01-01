# Alma Lite

[Alma](https://github.com/yetone/alma)（`alma-native`，MIT 开源协议）的自动化 Linux 源码构建与打包项目：直接基于上游源码应用源码级补丁构建，不打包冗余的第三方 CLI 二进制（改为使用宿主系统工具），并在 Linux 全格式（**DEB**、**RPM**、**Pacman**）启用应用内自动更新。

## 概览

上游官方发布的 `alma-native` 在 `/opt/alma/alma-server/` 中内置了多个独立的第三方 CLI 工具以及冗余构建期/非 Linux 资产。本仓库每 6 小时检查上游 `yetone/alma` 新版本 tag，在源码上应用补丁（`patches/*.patch`），在 **x86_64**（`amd64`）与 **aarch64**（`arm64`）原生环境从源码编译，并打包为可复现的 **Pacman**、**RPM**（`zstd`）和 **DEB**（`xz`）包，解压体积减少约 **239 MB**：

- **跳过内置第三方二进制**（构建时传 `almapack -vendor none`，改为通过系统 `PATH` 查找，约 166 MB）：
  - `bun`（约 89 MB）
  - `uv`（约 38 MB）
  - `lark-cli`（约 25 MB）
  - `rtk`（约 14 MB）
- **Linux Computer Use**（`resources/computer-use/`）：
  - 内置独立的 Go Unix-socket 适配器 `alma-computer-use`（`linux-computer-use/`）以及经过 SHA256 校验的 [`agent-sh/computer-use-linux`](https://github.com/agent-sh/computer-use-linux) 二进制（`computer-use-linux`、`computer-use-linux-indicator`、`computer-use-linux-cosmic`，`amd64` 解压约 20 MB、`arm64` 约 18 MB）
  - 支持 KDE Plasma、GNOME Wayland、wlroots（Sway / Hyprland / niri）与 X11，提供 AT-SPI 无障碍树、后台优先输入与诚实前台回退、按应用审批、操作日志及点击穿透指示浮层
- **源码级补丁（`patches/*.patch`）**：
  - `001-system-path-fallback.patch`：同时修复 Node.js 后端（`electron/bunPath.ts`、`electron/tools/rtkBridge.ts`、`electron/tools/shellManager.ts`）与 Go 后端（`server-go/internal/server/g22_bun.go`、`g28_bash.go`），在未内置工具时自动从 `PATH` 及常见系统目录（`/usr/bin`、`/usr/local/bin`、`~/.bun/bin`、`~/.local/bin`、`~/.cargo/bin`）查找 `bun` 和 `rtk`
  - `002-cli-wrapper-system-bun.patch`：修改 `desktop-native/internal/sidecar/fa6_cli.go`，在未内置 `bun` 时生成直接查找宿主 `bun`（缺失时回退内置 Node.js）的 `~/.local/bin/alma` 包装脚本，不再需要往 `resources/bun/bun` 塞假 shim
  - `003-linux-auto-update.patch`：扩展 `desktop-native/internal/nupdate`，在原有 DEB/RPM 更新器基础上新增原生 **Pacman** 自动更新支持（通过 `pkexec`/`gksudo`/`kdesudo`/`beesu` 执行 `pacman -U --noconfirm`，支持 `.pkg.tar.zst` 清单匹配与 zstd/xz/gzip 魔数校验）
  - `004-slim-bundled-assets.patch`：扩展 `almapack`，将 `libonnxruntime.so.1`（约 21 MB）与 `resources/cli/tui.mjs`（约 3.5 MB）改为相对软链去重，并清理构建期 C++ 源码与非 Linux 资产（`@fugood/whisper.node` 源码、`jieba-wasm` 非 Node 目标、`node-pty` Windows ConPTY 与源码、`@types`、macOS/Windows `AppIcons`，约 32 MB）
  - `005-linux-computer-use.patch`：在 Node.js 与 Go 服务端（`computerUseManager.ts`、`computer-use.ts`、`computer-use-register.ts`、`g22_paths.go`、`driver.go`）、`computer-use` 与 `herdr` `alma-computer-use` 技能、`alma cu` CLI 以及 `desktop-native` **设置 → Computer Use** 页面启用 Linux Computer Use（活动记录器与 `/ws/screen` 仍保持原有 Linux 实现）
  - `006-analytics-opt-in.patch`：默认关闭匿名数据统计，可在**设置 → 通用**中手动开启。保留已保存的开关状态。
- **构建期与后处理优化**：
  - 在 x86_64 上编译带 AVX2 加速的 `@fugood/whisper.node`（与官方语音听写速度一致，不支持 AVX2 的 CPU 自动回退通用版本）
  - 对内置 Node.js 运行时与未裁剪的原生插件执行 `strip --strip-unneeded`（约 17 MB）
  - 源码构建默认不注入 PostHog 统计密钥（关闭遥测）
- **保留的内置运行时**：
  - `alma-server/runtime/alma-server`（Node.js 运行时）予以保留，因为内置的 `better-sqlite3` 等原生扩展强绑定其 Node ABI。

### 包格式与命名

| 发行版 | 格式 | 包名 | 硬依赖 |
|---|---|---|---|
| Arch Linux / Manjaro | Pacman (`.pkg.tar.zst`) | `alma-desktop-lite` | `gtk3`、`webkit2gtk-4.1` |
| Fedora / RHEL / openSUSE | RPM (`.rpm`) | `alma` | `gtk3`、`webkit2gtk4.1` |
| Debian / Ubuntu | DEB (`.deb`) | `alma` | `libgtk-3-0 \| libgtk-3-0t64`、`libwebkit2gtk-4.1-0` |

> **为什么 Arch Linux 上包名为 `alma-desktop-lite`？** AUR 中的 `alma`（制作 Arch Live USB 的同名工具）与 `alma-desktop`（官方二进制重打包）均已被占用。`alma-desktop-lite` 已声明对 `alma-system`、`alma-desktop`、`alma-desktop-bin` 和 `alma-appimage` 的 `conflicts`/`replaces`。

### 支持架构

- **x86_64（`amd64`）** — 在 `ubuntu-latest` 上从 `yetone/alma` 源码原生构建。
- **aarch64（`arm64`）** — 在 `ubuntu-26.04-arm` 上从 `yetone/alma` 源码原生构建。

## 安装

### Arch Linux

```bash
# 可选：安装你需要的系统工具
sudo pacman -S bun uv

wget https://github.com/xchacha20-poly1305/alma-lite/releases/latest/download/alma-desktop-lite-VERSION-1-x86_64.pkg.tar.zst
sudo pacman -U alma-desktop-lite-VERSION-1-x86_64.pkg.tar.zst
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

4 个未内置工具在所有包格式中均声明为可选依赖（Arch 为 `optdepends`，RPM/DEB 为 `Suggests`），不会强迫已通过 `~/.bun/bin`、`~/.local/bin`、`~/.cargo/bin` 安装的用户重复安装：

- **`bun`** — 插件、技能与本地 TTS worker 所需的 JS/TS 运行时
- **`uv`** — 技能所需的 Python 包与环境管理工具
- **`rtk`** — LLM token 压缩代理 CLI
- **`lark-cli`** — 飞书 / Lark 集成 CLI
- **`herdr-core`**（Arch Linux `optdepends`）— Herdr 集成所需的终端复用与编码代理会话守护进程
- **`xdotool`**、**`wmctrl`**（Arch）、**`grim`**、**`wtype`**、**`ydotool`** — Linux Computer Use 的可选桌面辅助工具（X11 / wlroots / 通用 Wayland 后端）

Node.js 与 Go 服务端均已打补丁支持从 `PATH` 和常见系统目录查找 `bun` 与 `rtk`（`uv` 和 `lark-cli` 上游已原生支持 `PATH` 回退）；`~/.local/bin/alma` 也会优先使用宿主 `bun`，未安装时自动回退到内置 Node.js 运行 `resources/cli/alma`。

## Linux Computer Use

Alma Lite 在 `/opt/alma/resources/computer-use/` 下内置完整的 **Linux Computer Use** 支持：

- **`alma-computer-use`** — 独立守护进程，构建需要 Go 1.25.5 或更高版本。对外使用 Alma 原生 Unix-socket NDJSON 协议，对内使用 [`mcp-go`](https://github.com/mark3labs/mcp-go) 通过标准输入输出与常驻的 `computer-use-linux mcp` 子进程通信。
- **`computer-use-linux`**、**`computer-use-linux-indicator`**、**`computer-use-linux-cosmic`** — 来自 [`agent-sh/computer-use-linux`](https://github.com/agent-sh/computer-use-linux)（MIT 许可证）的预编译二进制。每次构建在 `scripts/fetch-computer-use-linux.sh` 指定的 `0.7.x` 系列内选择补丁版本号最高的稳定版。CI 为两个架构统一解析一次版本，安装时使用 GitHub Releases API 返回的 SHA256 摘要校验下载文件、缓存和本地副本。

本地构建需要已登录的 `gh` 和 `jq`。如需复用同一批二进制文件，可保存 `./scripts/fetch-computer-use-linux.sh --resolve` 输出的 JSON，再通过环境变量 `COMPUTER_USE_LINUX_RELEASE` 传入其内容。

Linux MCP 自动启动已安装的桌面应用前会检查应用授权。只读查询可传入 `auto_launch: false`。使用 CLI 时，请先用 `alma cu launch_app <app_id>` 启动尚未运行的应用。操作元素时请复制最新快照中的完整引用，任一客户端读取新控件树后旧引用都会失效。如果无法确定窗口截图在桌面上的位置，请用 `coord_space: "screen"` 和桌面绝对像素坐标拖拽。

### 首次桌面配置

打开 **设置 → Computer Use**（或运行 `alma cu doctor` / `alma cu grant`）可查看 AT-SPI 无障碍与截图/输入就绪状态：

Linux 助手首次检查权限或操作桌面时，如果检测到当前桌面会话的 AT-SPI 已关闭，会自动尝试开启。每个助手进程只尝试一次。如果失败，可点击 **配置桌面环境** 或运行 `alma cu grant`。如果已打开的应用仍然没有无障碍树，请重启对应应用。

- **KDE Plasma Wayland**：首次触发门户键鼠操作时 KDE 会弹出一次 RemoteDesktop 授权确认；`alma-computer-use` 默认设置 `COMPUTER_USE_LINUX_PERSIST_REMOTE_DESKTOP=1` 以持久化授权，重启后无需反复确认。
- **GNOME Wayland**：点击 **Setup desktop** 会调用 `setup_accessibility` 与 `setup_window_targeting` 安装 GNOME Shell 窗口定位扩展。若提示 `requires_shell_reload`，注销并重新登录一次即可生效。
- **wlroots（Sway / Hyprland / niri）与 X11**：按需安装可选辅助工具（wlroots/Wayland：`grim`、`wtype`、`ydotool`；X11：`xdotool`、`wmctrl`）。

> **Wayland 焦点行为说明**：元素点击、`perform_action`、`set_value` 与 AT-SPI 编辑操作会在后台完成，不会抢占焦点。对于普通 Wayland 窗口上的像素点击、`type_text`、`press_key`、`scroll`，`alma-computer-use` 会先尝试后台投递；若当前桌面不支持后台路线，则自动回退到窗口聚焦投递，并返回 `focused_fallback: true` 与 `delivery_note` 如实说明焦点变化。

## 自动更新

本仓库构建的包将 `/opt/alma/app-update.yml` 指向 `xchacha20-poly1305/alma-lite` 的 GitHub Releases，并附带 `latest-linux.yml`、`latest-linux-arm64.yml` 及 `.blockmap` 文件：

```yaml
provider: generic
url: https://github.com/xchacha20-poly1305/alma-lite/releases/latest/download
channel: latest
product: alma-native
```

- **DEB / RPM / Pacman**：三种格式均已支持应用内自动更新（通过 `pkexec`/`gksudo`/`kdesudo`/`beesu` 调用 `dpkg`、`dnf`/`yum`/`zypper`/`rpm` 或 `pacman -U --noconfirm`），直接拉取本仓库源码构建的精简包。

如需切回官方更新源，编辑 `/opt/alma/app-update.yml` 为：

```yaml
provider: generic
url: 'https://updates.alma.now/'
channel: latest
product: alma-native
```

## 许可证

本构建打包仓库与上游 [Alma](https://github.com/yetone/alma) 均采用 **MIT 许可证**。
