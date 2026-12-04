<p align="center">
  <img src="resources/icon.png" alt="WindRex 图标" width="96" height="96">
</p>

<h1 align="center">WindRex</h1>

<p align="center">
  <strong>跨 macOS、iOS、Linux、Windows 与 Web 的持久化远程终端与 Coding Agent 工作区。</strong>
</p>

<p align="center">
  <a href="README.md">English</a> · 简体中文 · <a href="docs/SETUP.zh-CN.md">多设备与中继部署指南</a> · <a href="docs/AGENT-SETUP.md">AI Agent 配置手册</a>
</p>

---

**WindRex** 将你的终端会话、分屏布局与 Coding Agent 持久运行在 Mac 或 Linux 主机上：在电脑前开启开发任务，离开工位后用 iPhone、iPad、另一台桌面设备或浏览器随时接入同一个会话，并在蜂窝网络下通过原生 TLS 获得低延迟的交互与秒级重连体验。

WindRex 基于 [GoRex](https://github.com/si-mods/gorex) `v0.56.1` 独立演进，保留对 Rex 协议的兼容，重点补齐了面向移动蜂窝网络的直连 TLS 与自托管无状态中继传输（[`NET-005`](docs/NET-005-direct-relay.md)）、紧凑项目导航，以及覆盖桌面、iOS 与 Web 的 WindRex 独立品牌体验。

## 典型使用场景

1. **在桌面开启任务**：在 Mac 或远程 Linux 主机上按项目组织终端分屏，运行 Shell、编辑器、构建日志与 Coding Agent（Claude Code、Codex、OpenCode、Pi 等）。
2. **离开电脑，任务不中断**：关闭桌面窗口或锁屏后，所有 Shell 与全屏 TUI 程序继续在后台会话服务中运行。
3. **手机端随时查看与接管**：通过 iOS **实时活动（灵动岛 / 锁屏）** 实时掌握任务进度与待确认提示，点开即可通过蜂窝网络直连恢复同一终端画面并继续输入。
4. **回到桌面无缝衔接**：所有分屏、工作目录、滚动历史与程序状态在各端保持一致。

## 核心特性

- **持久化会话服务与原地热升级** — 所有终端运行在后台会话服务（`-server`）中，由无头 `libghostty-vt` 维护完整屏幕与滚动缓冲。关闭窗口不中断任务，`vim` / `lazygit` / `htop` 等全屏程序重连后精准还原；使用 `server upgrade` 可在不中断任何 Shell 的情况下原地升级服务端（[`REF-006`](docs/REF-006-session-server.md)）。
- **直连 TLS 与无状态中继，专为蜂窝网络优化（`NET-005`）** — iOS 直接走系统原生 `URLSession` WebSocket + TLS 1.3（支持 CA 证书或自签名证书 SHA-256 指纹固定）与 256-bit Bearer Token 鉴权，支持公网/端口映射直连或自托管无状态 [`windrex-relay`](cmd/windrex-relay/main.go) 穿透内网。无需账号系统、不占用 iOS VPN 通道；切回前台 1.5 秒内完成存活探测并快速恢复，支持有序流水线写入以消除高 RTT 下的逐字卡顿（[`NET-005`](docs/NET-005-direct-relay.md)）。
- **Mac + iPhone 配对与主机在线状态** — 通过 **空间 → 主机 → 项目 → 标签页 → 分屏** 统一管理多主机工作区，桌面与 iOS 均提供紧凑项目列表与主机绿色在线状态指示，支持扫码配对、iOS **实时活动（Live Activities）** 及桌面 **小组件（Widgets）**（[`MOD-002`](docs/MOD-002-projects.md)、[`IOS-006`](docs/IOS-006-live-activities.md)、[`IOS-010`](docs/IOS-010-widgets.md)）。
- **面向 Coding Agent 的工作流** — 自动识别前台进程并解析 OSC 7501 状态协议（`working` / `blocked` / `done` / `error`）；支持 `gorex skill setup` 一键为 Claude Code、Codex、Antigravity CLI、Devin、OpenCode、Pi 注入技能与会话钩子；提供完整 CLI 编排命令（`ls` / `new` / `split` / `send` / `capture` / `wait` / `run`）、跨主机窗格 **Teleport**（[`DSK-003`](docs/DSK-003-teleport.md)）、Ghostty 主题配置兼容，以及本地 Markdown 便签窗格。

## 各端能力与当前状态

> **发布状态说明：** Linux 预构建 `windrex-server` 与 `windrex-relay` 二进制包（支持 `linux/amd64` 与 `linux/arm64`，内置 `libghostty-vt.so` 与 `SHA256SUMS` 校验）现已在 [GitHub Releases](https://github.com/windzu/wind-rex/releases) 正式发布，可直接通过 [`scripts/install-server.sh`](scripts/install-server.sh) 安装与原地热升级。签名 macOS `.dmg`、Windows 安装程序与公开 TestFlight 链接仍在筹备中，目前均可从源码本地构建与运行。

| 平台 | 角色 | 已支持能力 | 当前获取方式 |
|---|---|---|---|
| **macOS**（13.0+） | 桌面客户端 + 本地 Host | 持久标签与分屏、紧凑项目侧边栏、Ghostty 配置/主题、远程主机、Markdown 便签窗格、Teleport | 从源码构建（`go tool mygo dev` / `build`）· 签名 `.dmg` 待发布 |
| **iOS / iPadOS** | 移动端远程客户端 | 原生 Ghostty Metal 终端、蜂窝直连 TLS &amp; 中继、扫码配对、灵动岛实时活动、小组件、紧凑项目/会话列表 | 使用 Xcode 本地构建（`ios/GoRex.xcodeproj`）· TestFlight 分发接入中 |
| **Linux** | 无头 Host + 桌面端 | 持久会话服务（`-server`）、原地热升级、直连 TLS / 中继接入、systemd 共享服务、桌面 GUI | 已在 [GitHub Releases](https://github.com/windzu/wind-rex/releases) 发布 `windrex-server` 预构建包（`scripts/install-server.sh`）· 桌面 GUI 从源码构建 |
| **Windows**（10 1809+） | 桌面客户端 + 本地 Host | ConPTY 会话服务、自绘标题栏、远程主机、Ghostty 配置 | 从源码构建（`go tool mygo build`）· 安装程序待发布 |
| **Web（`web/`）** | 可选本地 / 自托管远程客户端 | 基于 `libghostty-vt` WASM 的多主机远程终端、分屏、主题设置，无需本地后台（已移除托管部署与 PWA 外壳，见 [`DSK-010`](docs/DSK-010-trim-browser-and-web.md)） | 本地运行（`npm run dev`）或自托管静态构建（`npm run build`） |
| **`windrex-relay`** | 自托管无状态中继服务 | 通过单条主机出站 TLS WebSocket 桥接内网主机与 iOS/远程客户端，不落盘任何凭证 | 已在 [GitHub Releases](https://github.com/windzu/wind-rex/releases) 发布 Linux 预构建包（`scripts/install-server.sh --with-relay`）或从源码构建 |

## 界面预览与架构总览

```mermaid
flowchart LR
    subgraph Clients["多端客户端（无需账号）"]
        IOS["iPhone / iPad<br/>原生 Ghostty Metal + 实时活动"]
        MAC["桌面客户端<br/>macOS / Linux / Windows"]
        WEB["Web 客户端 (web/)<br/>libghostty-vt WASM"]
    end

    subgraph Transport["原生 TLS 传输层 (NET-005)"]
        DIRECT["直连 TLS :7443<br/>Bearer Token + 证书指纹固定"]
        RELAY["自托管 windrex-relay<br/>无状态出站多路复用中继"]
    end

    subgraph Host["WindRex 主机（macOS / Linux / Windows）"]
        GW["Rex API 网关<br/>internal/rexapi"]
        SRV["持久化会话服务<br/>internal/rex + libghostty-vt"]
        SH["Shell 与 Coding Agents<br/>zsh, vim, Claude Code, Codex…"]
        GW <--> SRV <--> SH
    end

    IOS -->|蜂窝 / Wi-Fi 直连| DIRECT
    IOS -->|主机位于 NAT 后| RELAY
    MAC -->|直连 TLS / 中继| GW
    WEB -->|WebSocket| GW
    DIRECT --> GW
    RELAY <-->|出站 WSS 隧道| GW
```

| 客户端 | 核心界面元素 | 预览图状态 |
|---|---|---|
| **桌面端（macOS / Linux / Windows）** | 紧凑项目侧边栏、主机绿色在线状态点、终端与便签分屏卡片、命令面板（`⇧⌘P`）、浅色/深色 Ghostty 主题 | WindRex 真实界面截图（使用脱敏示例数据与 `GOREX_DEBUG` 截图钩子生成）将随首个正式发布版本一并补齐。 |
| **iOS / iPadOS** | 紧凑项目与会话列表、Metal 终端视图、增强快捷键栏、灵动岛与锁屏实时活动 | WindRex iOS 实机/模拟器截图将随首个 TestFlight 构建一并补齐。 |
| **Web（`web/`）** | 带连接状态点的多主机侧边栏、分屏终端、设置面板 | 可直接通过 `cd web && npm ci && npm run dev` 在本地预览。 |

## 快速上手与安装

> **配置多台设备、自建 VPS 中继和 iPhone 真机？**
> - **人类完整教程：** 请直接阅读 [`docs/SETUP.zh-CN.md`](docs/SETUP.zh-CN.md)（包含角色端口表、systemd 持久化、Caddy/Nginx 反代、一码扫全舰队、以及自己用 Xcode 签真机改 Bundle ID 的完整步骤）。
> - **交给 AI Agent 自动配置：** 让 Claude Code、Codex、Antigravity 等 Agent 直接读取 [`docs/AGENT-SETUP.md`](docs/AGENT-SETUP.md)。
> - **命令名说明：** Linux 无头服务端二进制为 `windrex-server`；在桌面端 WindRex 打开的终端里，注入到 `PATH` 的 CLI 垫片沿用 `gorex`（[`docs/REF-001-cli.md`](docs/REF-001-cli.md)），两者的 `rexapi direct ...` 子命令完全一致。

### 1. 启动一台主机（macOS 桌面端或 Linux 无头服务端）

iOS 和 Web 属于远程客户端，使用前需要先启动至少一台 WindRex 主机（你的 Mac 或远程 Linux 机器）。

**macOS / 桌面端（源码构建）：**

需要 Go 1.27.4+（MyGo 工具链已在 `go.mod` 中锁定版本）。

```sh
git clone https://github.com/windzu/wind-rex.git
cd wind-rex

# 开发模式启动（后台运行，代码变更自动重编译且不抢占窗口焦点）
go tool mygo dev -background

# 或构建独立桌面应用包
go tool mygo build -sign -
```

**Linux 无头会话服务（`windrex-server`，约 17 MB，零桌面 GUI 依赖，[`NET-006`](docs/NET-006-headless-server.md)）：**

```sh
git clone https://github.com/windzu/wind-rex.git
cd wind-rex
CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o build/windrex-server ./cmd/windrex-server

# 启动持久化会话服务（生产建议配合 packaging/linux/windrex-server*.service）
./build/windrex-server server start
./build/windrex-server server status
```

关于 systemd 用户/系统级持久化、离线主机 `libghostty-vt.so` 放置方式以及带 SHA-256 校验的 `scripts/install-server.sh`，请参阅 [`docs/SETUP.zh-CN.md`](docs/SETUP.zh-CN.md#3-第二步在每台主机安装并接入同一中继linux-服务器--mac) 与 [`docs/REF-004-shared-server.md`](docs/REF-004-shared-server.md)。

> **服务端升级提示：** 切勿通过 kill 进程或 `systemctl restart` 来升级运行中的会话服务。替换二进制后执行 `windrex-server server upgrade`（或 `systemctl reload windrex-server`）即可原地无损保留全部 Shell 进程与屏幕内容。

### 2. 接入一台或多台主机（中继舰队或直连 TLS）

如果有多台主机或主机位于 NAT 内网后，推荐使用 **方案 A（自托管中继舰队）**——支持**一码扫全舰队自动发现（[`NET-010`](docs/NET-010-relay-fleet-discovery.md)）**与**同局域网自动升级直连（[`NET-011`](docs/NET-011-lan-direct-upgrade.md)）**；只有单台公网主机时可使用 **方案 B（直连 TLS）**。

#### 方案 A — 自托管无状态中继舰队（`windrex-relay`，内网穿透与多主机推荐）

1. 在公网可达的 VPS 上编译并启动 `windrex-relay`（systemd、Let's Encrypt 证书与 Caddy/Nginx 反代配置见 [`docs/SETUP.zh-CN.md`](docs/SETUP.zh-CN.md#2-第一步在-vps-部署无状态中继windrex-relay)）：

   ```sh
   CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o build/windrex-relay ./cmd/windrex-relay
   ./build/windrex-relay \
     -listen :7443 \
     -hosts relay.example.com \
     -secret "replace-with-shared-secret"
   ```

   启动后会输出自签名证书的 SHA-256 指纹（若使用 CA 证书或反向代理，下一步省略 `--pin`）。

2. 在**每台**需要连接的主机（Linux `windrex-server` 或 macOS 桌面端 `gorex`）上加入同一中继，指定清晰的 `--name` 并开启 `--trust-relay`：

   ```sh
   ./build/windrex-server rexapi direct relay \
     --url https://relay.example.com:7443 \
     --pin "<relay-cert-pin>" \
     --secret "replace-with-shared-secret" \
     --name "dev-box-1" \
     --trust-relay
   ```

   默认同时开启 `--lan-direct=true`：客户端与主机处于同一局域网时会自动升级到局域网直连 TLS（&lt;15 ms），离开局域网自动回退中继（[`NET-011`](docs/NET-011-lan-direct-upgrade.md)）。

3. 在任意一台已接入中继的主机上生成**一张中继舰队二维码（`#r=`）**（或在桌面端打开 **设置 › 服务端 › 连接 iPhone → 中继舰队**）：

   ```sh
   ./build/windrex-server rexapi direct fleet-qr --label "My Lab"
   ```

#### 方案 B — 单主机直连 TLS（公网 IP / 路由器端口映射）

```sh
# 在 :7443 启动 TLS 监听，自动生成 256-bit Bearer Token 与自签名证书
# （也可通过 --cert 与 --key 指定 CA 签发证书），并打印单机 #k= 配对二维码：
./build/windrex-server rexapi direct on \
  --listen :7443 \
  --public https://203.0.113.10:7443 \
  --name "dev-box-1"
```

常用管理命令：

```sh
./build/windrex-server rexapi direct status     # 查看直连 / 中继 / 局域网直连状态
./build/windrex-server rexapi direct fleet-qr   # 打印一码扫全舰队二维码（#r=...）
./build/windrex-server rexapi direct qr         # 打印当前单机配对二维码（#k=...）
./build/windrex-server rexapi direct rotate     # 轮换当前主机的 256-bit 配对 Token
./build/windrex-server rexapi direct off        # 关闭直连 / 中继接入
```

此外，WindRex 同样保留了局域网配对（详见 [`docs/REF-005-rex-api.md`](docs/REF-005-rex-api.md)）；内置 Tailscale、Tailcat 与个人热点共享已按 [`docs/NET-009-remove-tailscale.md`](docs/NET-009-remove-tailscale.md) 在各端全面移除。

### 3. 在 iOS、桌面或 Web 端完成连接

- **iPhone / iPad**：使用自己的 Apple ID / 开发者账号将源码签名安装到真机（含修改 Bundle ID 与 App Group 的步骤）请看 [`docs/SETUP.zh-CN.md`](docs/SETUP.zh-CN.md#5a-从源码把-windrex-装到你自己的-iphone-真机)。安装后打开 **WindRex → 添加主机 → 扫描二维码**，扫描**中继舰队（`#r=`）**二维码即可自动发现并导入所有在线主机（后续新加主机下拉刷新自动同步），也支持单机 `#k=` 二维码。
- **桌面连远程主机**：打开 **设置 › 远程主机 → 添加远程主机…**，粘贴 `#r=` 中继舰队链接（在 **中继舰队** 列表点 **全部添加**）或单机 `#k=` 配对链接。
- **Web 端**：在 `web/` 下运行 `npm ci && npm run dev`，在浏览器中打开本地地址并在 **设置 › 主机** 中添加主机网关地址（或通过 `?host=<gateway-url>` 快速连接）。如需独立部署 Web 端，请在主机上配置 `WINDREX_WEB_ORIGIN`。

## 常用桌面快捷键

| macOS | Windows / Linux | 功能 |
|---|---|---|
| `⌘T` | `Ctrl+Shift+T` | 新建标签页 |
| `⌘D` / `⇧⌘D` | `Ctrl+Shift+D` / `Ctrl+Shift+E` | 向右 / 向下分屏 |
| `⌘W` / `⇧⌘W` | `Ctrl+Shift+W` | 关闭窗格 / 标签页 |
| `⇧⌘↩` | `Ctrl+Shift+Enter` | 缩放当前窗格 |
| `⌥⌘` + 方向键 | `Alt` + 方向键 | 切换焦点窗格 |
| `⌃⌘S` | `Ctrl+Shift+S` | 显示/隐藏侧边栏 |
| `⌘J` / `⇧⌘J` | `Ctrl+Shift+J` | 跳转到/列出需要处理的窗格 |
| `⇧⌘P` | `Ctrl+Shift+P` | 打开命令面板 |
| `⌘,` | `Ctrl+,` | 打开设置（外观、终端、主题、远程、网络） |
| `⌥⌘Q` | — | 退出并结束所有会话 |

WindRex 自动兼容 Ghostty 配置文件（字体、主题、调色板、光标样式、`minimum-contrast` 等），且应用内设置优先于配置文件（`terminal.minimumContrast` 默认为 `3`）。详见 [`docs/DSK-009-terminal-settings.md`](docs/DSK-009-terminal-settings.md)。

## 本地开发与分发

- **iOS 本地构建**：需要完整版 Xcode（含 iOS Simulator 运行时）与 XcodeGen 2.45.1+。在仓库根目录执行 `ios/scripts/build-ghostty-vt.sh`，随后在 `ios/` 下执行 `xcodegen generate`，在 `ios/GoRex.xcodeproj` 中使用 `GoRex` scheme 运行（安装后的应用名为 **WindRex**）。
- **桌面端本地开发**：使用 `go tool mygo dev -background` 或 `go tool mygo build`；纯服务端开发可用 `go build -o build/wind-rex .` 后运行 `-server`。
- **Web 端本地开发**：在 `web/` 目录执行 `npm ci && npm run dev`，使用 `npm run typecheck` 和 `npm test` 运行本地检查。
- **TestFlight 签名与分发配置**：Bundle ID（`wiki.wind.windrex`）、Widget Extension（`wiki.wind.windrex.widgets`）、App Group（`group.wiki.wind.windrex`）以及 GitHub Actions / 本地 `ios/scripts/upload` 签名环境变量说明详见 [README.md#distribution](README.md#distribution)。
- **提交前校验**：运行 `go run ./tools/verify` 执行与当前 diff 匹配的检查。

## 架构与文档索引

### 代码入口

| 路径 | 职责 |
|---|---|
| `main.go` | 桌面应用入口、CLI 子命令与 `-server` 服务端模式 |
| `cmd/windrex-server/main.go` | 独立 Linux 无头会话服务、Rex API 网关与管理 CLI（`NET-006`） |
| `cmd/windrex-relay/main.go` | 面向 NAT 主机的独立无状态 TLS 反向代理中继（`NET-005`、`NET-008`、`NET-010`） |
| `ios/GoRex/GoRexApp.swift` | iOS / iPadOS SwiftUI 应用、Ghostty Metal 终端、实时活动与小组件 |
| `internal/rex` | 持久化会话服务：PTY、无头 `libghostty-vt`、OSC 7501 状态解析、Unix Socket 协议 |
| `internal/rexapi` | Rex API 网关（revision 12）、直连 TLS 监听、出站中继客户端与多传输接入控制 |
| `internal/directrelay` | 二进制 WebSocket 流多路复用器（`OPEN`/`DATA`/`CLOSE`/`ACK`）、中继服务与自签名证书固定 |
| `web/src/main.ts` | 独立多主机 Web 客户端（基于编译为 WASM 的 `libghostty-vt`） |
| `locales/` | 英文（`en.json`）与简体中文（`zh-Hans.json`）界面文案 |

### 设计与参考文档

- **多设备部署与 Agent 配置**：[`SETUP.zh-CN.md`](docs/SETUP.zh-CN.md)（中文多设备、中继与 iPhone 部署指南）· [`SETUP.md`](docs/SETUP.md)（English Deployment Guide）· [`AGENT-SETUP.md`](docs/AGENT-SETUP.md)（面向 AI Agent 的自动化部署与组网手册）
- **网络与远程接入**：[`NET-005-direct-relay.md`](docs/NET-005-direct-relay.md)（直连 TLS 与无状态中继）· [`NET-006-headless-server.md`](docs/NET-006-headless-server.md)（Linux 无头服务端与 systemd）· [`NET-007-desktop-direct-client.md`](docs/NET-007-desktop-direct-client.md)（桌面直连/中继客户端）· [`NET-008-relay-discovery.md`](docs/NET-008-relay-discovery.md)（鉴权主机发现 `/api/hosts`）· [`NET-009-remove-tailscale.md`](docs/NET-009-remove-tailscale.md)（移除内置 Tailscale）· [`NET-010-relay-fleet-discovery.md`](docs/NET-010-relay-fleet-discovery.md)（一码扫全舰队 `#r=`）· [`NET-011-lan-direct-upgrade.md`](docs/NET-011-lan-direct-upgrade.md)（中继主机局域网自动直连升级）· [`REF-005-rex-api.md`](docs/REF-005-rex-api.md)（Rex API 网关与配对）· [`NET-003-push-relay.md`](docs/NET-003-push-relay.md)（实时活动推送中继）
- **会话服务与 CLI**：[`REF-006-session-server.md`](docs/REF-006-session-server.md)（无头终端与恢复机制）· [`REF-001-cli.md`](docs/REF-001-cli.md)（CLI 与 Agent 技能钩子）· [`REF-004-shared-server.md`](docs/REF-004-shared-server.md)（Linux systemd 共享服务）· [`REF-003-session-size.md`](docs/REF-003-session-size.md)（多端窗口尺寸协商）
- **工作区与客户端**：[`MOD-002-projects.md`](docs/MOD-002-projects.md)（空间、主机与项目）· [`MOD-001-osc-7501.md`](docs/MOD-001-osc-7501.md)（程序状态协议）· [`DSK-003-teleport.md`](docs/DSK-003-teleport.md)（跨主机 Teleport）· [`DSK-009-terminal-settings.md`](docs/DSK-009-terminal-settings.md)（Ghostty 与终端设置）· [`DSK-011-link-open-preview.md`](docs/DSK-011-link-open-preview.md)（侧边预览与远端 Markdown 资源）· [`REF-007-web-client.md`](docs/REF-007-web-client.md)（Web 客户端）
- **iOS 体验与界面规范**：[`IOS-006-live-activities.md`](docs/IOS-006-live-activities.md) · [`IOS-010-widgets.md`](docs/IOS-010-widgets.md) · [`IOS-012-background-and-network-changes.md`](docs/IOS-012-background-and-network-changes.md) · [`DESIGN.md`](DESIGN.md)

## 上游致谢

WindRex 衍生自 [GoRex](https://github.com/si-mods/gorex)（`v0.56.1`），基于 [MyGo](https://github.com/si-mods/mygo) 与 [Ghostty](https://ghostty.org/)（`libghostty-vt`）构建。
图标来自 [Lucide](https://lucide.dev)（ISC）与 [Simple Icons](https://simpleicons.org)（CC0）；内置字体为 [JetBrains Mono](https://www.jetbrains.com/lp/mono/)（OFL）。
