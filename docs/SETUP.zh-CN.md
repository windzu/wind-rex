# WindRex 多设备、中继服务器与手机端部署指南

[English](SETUP.md) · 简体中文 · [AI Agent 自动化配置手册](AGENT-SETUP.md)

本指南演示如何从零搭建一套完整的多设备 WindRex 环境：

- **1 台无状态中继服务器**（`windrex-relay`，部署在公网 VPS）
- **N 台远端主机**（Linux 服务器跑 `windrex-server`，以及 macOS / Windows 桌面端）
- **iPhone / iPad 真机**与**其他桌面客户端**，通过**一次扫码（Relay Fleet `#r=`）**自动发现并接入全部主机

如果你想直接把仓库交给 **AI Agent**（Claude Code、Codex、Antigravity、Devin 等）帮你自动完成配置，直接让它阅读 [`docs/AGENT-SETUP.md`](AGENT-SETUP.md)。

---

## 1. 角色、二进制与端口速查

WindRex 无需账号系统、无需中央协调服务器，由以下四个组件协作完成：

| 角色 | 二进制 / 应用 | 构建命令 | 职责 |
|---|---|---|---|
| **无状态中继（VPS）** | `windrex-relay` | `CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o build/windrex-relay ./cmd/windrex-relay` | 桥接内网主机与手机/桌面端，并提供带鉴权的主机发现接口（`GET /api/hosts`）；不落盘任何主机访问凭证。 |
| **Linux 无头主机** | `windrex-server` | `CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o build/windrex-server ./cmd/windrex-server` | 轻量（约 17 MB）持久化会话服务 + Rex API 网关 + 管理 CLI，零 X11/Wayland/GTK 依赖。 |
| **桌面端（macOS / Linux / Windows）** | WindRex 桌面应用 | `go tool mygo build -sign -`（或 `go tool mygo dev -background`） | 桌面客户端 + 内置本地会话服务。在 WindRex 启动的终端里，注入 `PATH` 的 CLI 垫片仍叫 `gorex`。 |
| **手机端（iOS / iPadOS）** | WindRex（`ios/GoRex.xcodeproj`） | `ios/scripts/build-ghostty-vt.sh` + `xcodegen generate` + Xcode | 原生 Ghostty Metal 终端、灵动岛实时活动、小组件、扫码配对、中继舰队自动同步。 |

### 防火墙与端口清单

| 机器 | 端口 | 方向 | 是否必需 | 用途 |
|---|---|---|---|---|
| **VPS（`windrex-relay`）** | `TCP 7443`（或 `443`） | 入站（公网） | **必需** | 主机出站隧道（`/relay/host`）、主机列表发现（`/api/hosts`）、手机与桌面端中继连接。 |
| **接入中继的主机（Linux / Mac）** | `TCP 7443`（占用时回退随机端口） | 仅局域网入站 | 推荐开启 | **同局域网自动直连升级（[`NET-011`](NET-011-lan-direct-upgrade.md)）**：和客户端在同一局域网时自动绕过 VPS 走 <15 ms 直连，离开局域网自动回退中继。无需暴露公网。 |
| **无中继直连主机** | `TCP 7443` | 入站（公网） | 仅直连模式需要 | 主机本身有公网 IP 或路由器端口映射时使用（`rexapi direct on`）。 |

### 前置依赖

- **Go `1.27.4+`**（可在自己的 Mac 上直接交叉编译 Linux `amd64`/`arm64` 二进制再拷贝到服务器）。
- **iOS 真机构建（仅 macOS 需要）**：完整版 Xcode（支持 iOS 26.0+）、`xcodegen >= 2.45.1`（`brew install xcodegen`）、以及用于真机签名的 Apple ID / Apple 开发者账号。（`ios/scripts/build-ghostty-vt.sh` 会自动下载经过 SHA-256 校验的 Zig `0.17.0`，无需手动安装 Zig。）

---

## 2. 第一步：在 VPS 部署无状态中继（`windrex-relay`）

先生成一份高强度的中继共享密钥（妥善保管，它同时用于主机注册鉴权、主机列表发现以及每个主机的 HMAC 舰队令牌派生）：

```sh
RELAY_SECRET="$(openssl rand -base64 32 | tr -d '=+/')"
echo "$RELAY_SECRET"
```

### 编译 `windrex-relay`

可以在 VPS 本地编译，也可以在 Mac 上交叉编译后上传到 VPS 的 `/usr/local/bin/windrex-relay`：

```sh
# 交叉编译 Linux amd64（ARM 架构 VPS 请改为 GOARCH=arm64）
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags "-s -w" \
  -o build/windrex-relay ./cmd/windrex-relay
```

### 选择一种 TLS 模式

#### 模式 A — 自签名 TLS + 证书指纹固定（最简单，裸 IP 或域名都可用）

无需域名和 Let's Encrypt，通过 `-hosts` 填入 VPS 的公网 IP 或域名写入证书 SAN：

```sh
/usr/local/bin/windrex-relay \
  -listen :7443 \
  -hosts relay.example.com \
  -secret "$RELAY_SECRET"
```

首次启动会在 `-data-dir`（默认 `~/.config/windrex-relay`）生成持久自签名 ECDSA 证书，并打印 43 位 SHA-256 指纹：

```text
windrex-relay listening on https://[::]:7443
host discovery: enabled at GET /api/hosts (requires Authorization: Bearer <secret>)
self-signed TLS cert pin: <RELAY_CERT_PIN>
connect a host with:
  gorex rexapi direct relay --url https://<your-public-host-or-ip>:7443 --pin <RELAY_CERT_PIN> --secret <secret> --name <host-name> --trust-relay
fleet discovery URL template:
  https://<your-public-host-or-ip>:7443/#r=<secret>&p=<RELAY_CERT_PIN>
```

记下 `<RELAY_CERT_PIN>`，后面每台主机接入中继时要填到 `--pin`。

#### 模式 B — 使用已有 CA 证书（Let's Encrypt 等）

```sh
/usr/local/bin/windrex-relay \
  -listen :7443 \
  -cert /etc/letsencrypt/live/relay.example.com/fullchain.pem \
  -key /etc/letsencrypt/live/relay.example.com/privkey.pem \
  -secret "$RELAY_SECRET"
```

使用 CA 证书时，后续主机注册可省略 `--pin`。

#### 模式 C — 放在 Caddy / Nginx 反向代理后面（`-http` 模式）

让 `windrex-relay` 只监听本机回环地址：

```sh
/usr/local/bin/windrex-relay \
  -listen 127.0.0.1:7443 \
  -http \
  -secret "$RELAY_SECRET"
```

Caddy 配置示例（原生支持 WebSocket）：

```caddyfile
relay.example.com {
    reverse_proxy 127.0.0.1:7443
}
```

Nginx 配置示例（必须开启 WebSocket Upgrade 与长超时）：

```nginx
server {
    listen 443 ssl http2;
    server_name relay.example.com;

    location / {
        proxy_pass http://127.0.0.1:7443;
        proxy_http_version 1.1;
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection "upgrade";
        proxy_set_header Host $host;
        proxy_read_timeout 3600s;
        proxy_send_timeout 3600s;
        proxy_buffering off;
    }
}
```

### 用 systemd 持久化运行 `windrex-relay`

仓库自带系统级（`packaging/linux/windrex-relay.service`）和用户级（`packaging/linux/windrex-relay.user.service`）模板。所有运行参数（`WINDREX_RELAY_LISTEN`、`WINDREX_RELAY_DATA_DIR`、`WINDREX_RELAY_HOSTS`、`WINDREX_RELAY_CERT`、`WINDREX_RELAY_KEY`、`WINDREX_RELAY_HTTP`、`WINDREX_RELAY_SECRET`）都可直接通过环境变量文件配置，无需再创建 systemd `ExecStart` drop-in 覆盖文件。

系统级部署示例如下：

```sh
sudo useradd --system --no-create-home --shell /usr/sbin/nologin windrex-relay || true
sudo install -m 0755 build/windrex-relay /usr/local/bin/windrex-relay
sudo install -m 0644 packaging/linux/windrex-relay.service /etc/systemd/system/windrex-relay.service

# 将配置与共享密钥写入仅 root 可读的环境变量文件（模式 A 自签名示例）
sudo install -m 0600 /dev/null /etc/default/windrex-relay
sudo tee /etc/default/windrex-relay >/dev/null <<EOF
WINDREX_RELAY_LISTEN=:7443
WINDREX_RELAY_HOSTS=relay.example.com
WINDREX_RELAY_SECRET=${RELAY_SECRET}
EOF

sudo systemctl daemon-reload
sudo systemctl enable --now windrex-relay
sudo journalctl -u windrex-relay -n 20 --no-pager
```

其他 TLS 模式只需修改 `/etc/default/windrex-relay`（模板默认已设 `WINDREX_RELAY_DATA_DIR=/var/lib/windrex-relay`）：

- **模式 B（CA 证书）：** 将 `WINDREX_RELAY_HOSTS` 替换为 `WINDREX_RELAY_CERT=/etc/letsencrypt/live/relay.example.com/fullchain.pem` 与 `WINDREX_RELAY_KEY=/etc/letsencrypt/live/relay.example.com/privkey.pem`。
- **模式 C（Caddy / Nginx 反向代理）：** 设置 `WINDREX_RELAY_LISTEN=127.0.0.1:7443` 和 `WINDREX_RELAY_HTTP=true`（无需设置 `WINDREX_RELAY_HOSTS`）。
- **用户级服务：** 将 `packaging/linux/windrex-relay.user.service` 安装到 `~/.config/systemd/user/windrex-relay.service`，把相同环境变量写入 `~/.config/windrex-relay/env`。

### 验收第一步

验证中继的带鉴权主机发现接口可用（仅自签名模式 A 需要加 `-k`）：

```sh
curl -fsS -k -H "Authorization: Bearer ${RELAY_SECRET}" https://relay.example.com:7443/api/hosts
# 预期输出：{"hosts":[]}
```

---

## 3. 第二步：在每台主机安装并接入同一中继（Linux 服务器 / Mac）

在每台你想远程控制的机器（如 `dev-box-1`、`gpu-node-1`、`alice-mac`）上重复本步骤。

### 3A. Linux 无头服务器（`windrex-server`）

1. **构建并安装 `windrex-server`**：

   ```sh
   CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o build/windrex-server ./cmd/windrex-server
   mkdir -p ~/.local/lib/windrex ~/.local/bin
   install -m 0755 build/windrex-server ~/.local/lib/windrex/windrex-server
   ln -sf ~/.local/lib/windrex/windrex-server ~/.local/bin/windrex-server
   ```

   > **离线环境与 `libghostty-vt.so`：** 有外网的机器首次启动时会自动拉取 `libghostty-vt.so`；离线/受限服务器请按 `$(go list -m -f '{{.Dir}}' github.com/egoist/mygo)/plugins/terminal/mygo-plugin.json` 中锁定的 URL 与 SHA-256 提前下载 `libghostty-vt.so`，放到 `~/.local/lib/windrex/` 同目录，或设置 `MYGO_GHOSTTY_VT=/path/to/libghostty-vt.so`。
   >
   > 后续仓库发布 GitHub Releases 后，也可直接用 `scripts/install-server.sh --user --systemd`（或 `--system --systemd`）一键完成带 SHA-256 校验的安装与无损升级。

2. **配置用户级 systemd 持久运行**（退出 SSH、重启后会话服务自动拉起）：

   ```sh
   mkdir -p ~/.config/systemd/user
   install -m 0644 packaging/linux/windrex-server.user.service ~/.config/systemd/user/windrex-server.service
   systemctl --user daemon-reload
   systemctl --user enable --now windrex-server
   loginctl enable-linger "$USER"
   ```

   *（多用户共享主机请参考 `packaging/linux/windrex-server.service` 与 [`docs/REF-004-shared-server.md`](REF-004-shared-server.md)。）*

3. **把该主机接入中继舰队**：

   ```sh
   ~/.local/bin/windrex-server rexapi direct relay \
     --url https://relay.example.com:7443 \
     --pin "<RELAY_CERT_PIN>" \
     --secret "${RELAY_SECRET}" \
     --name "dev-box-1" \
     --trust-relay
   ```

   - 中继使用 CA 证书（模式 B / 模式 C）时省略 `--pin`。
   - `--name` 为这台机器指定清晰易辨的显示名称。
   - `--trust-relay` 开启**一码扫全舰队自动认证**（`NET-010`），之后手机/桌面端只需扫一次 `#r=` 舰队码即可自动连接所有开启该选项的主机，无需逐台扫码。
   - 默认开启 `--lan-direct=true`（`NET-011`）：主机会同时上报局域网私网 IP（`:7443`），当你的电脑/手机在同一局域网时自动走局域网直连，离开局域网自动走中继。如需关闭可加 `--lan-direct=false`。

4. **验收该主机**：

   ```sh
   ~/.local/bin/windrex-server server status
   ~/.local/bin/windrex-server rexapi direct status
   ```

   确认输出中包含 `direct: connected to relay`、`relay fleet auth: enabled`，以及局域网下的 `lan direct: <lan-ip>:7443`。

> **安全升级提示：** 切勿 `kill` 或 `systemctl restart` 运行中的会话服务，否则所有 Shell 进程都会退出。替换新二进制后执行 `windrex-server server upgrade`（或 `systemctl --user reload windrex-server`）即可原地无损移交全部 PTY。

### 3B. macOS 桌面主机

1. 构建并启动桌面端（会自动拉起本地会话服务）：

   ```sh
   go tool mygo build -sign -
   # 或开发模式后台运行（不抢占焦点）：
   go tool mygo dev -background
   ```

2. 在桌面端 **设置 › 服务端 › 直连 / 中继访问** 填写中继 URL、Pin（自签名时）、Secret、主机显示名称，并打开 **允许中继舰队访问（Allow Relay Fleet access）**；或者直接在 WindRex 终端里运行：

   ```sh
   gorex rexapi direct relay \
     --url https://relay.example.com:7443 \
     --pin "<RELAY_CERT_PIN>" \
     --secret "${RELAY_SECRET}" \
     --name "alice-mac" \
     --trust-relay
   ```

### 3C. 备选：无中继单机直连 TLS

如果主机本身有公网 IP 或家用路由器端口映射到 `:7443`，可跳过 `windrex-relay`，直接开启直连 TLS：

```sh
windrex-server rexapi direct on \
  --listen :7443 \
  --public https://203.0.113.10:7443 \
  --name "dev-box-1"
```

### 验收所有主机都已在中继上线

```sh
curl -fsS -k -H "Authorization: Bearer ${RELAY_SECRET}" https://relay.example.com:7443/api/hosts
```

返回 JSON 中应能看到所有已注册主机，且每台均带有 `"fleet_auth": true` 与你设置的 `"name"`。

---

## 4. 第三步：生成一张「中继舰队二维码（`#r=`）」

在**任意一台**已接入中继且开启 `--trust-relay` 的主机上执行：

```sh
windrex-server rexapi direct fleet-qr --label "My Lab"
# 或在桌面端内置终端执行：
gorex rexapi direct fleet-qr --label "My Lab"
```

也可以在 macOS 桌面端打开 **设置 › 服务端 › 直连 / 中继访问 → 连接 iPhone**，切换到 **中继舰队（Relay Fleet）** 标签页直接扫码。

生成的链接格式为：

```text
https://relay.example.com:7443/#r=<RELAY_SECRET>&p=<RELAY_CERT_PIN>&n=My+Lab
```

> **安全提示：** `#r=` 链接包含中继共享密钥，等同于整个舰队的访问凭证，请仅提供给你自己的设备。如果只想把某一台主机分享给设备，请用不带 `--fleet` 的 `rexapi direct qr` 生成单机 `#k=` 二维码。

---

## 5. 第四步：安装手机端并一码连接全部主机

### 5A. 从源码把 WindRex 装到你自己的 iPhone 真机

由于目前尚未发布公开 TestFlight，外部用户需在 Mac 上用 Xcode 自行签名装机：

1. **构建 `GhosttyVt.xcframework`**（会自动下载经 SHA-256 校验的 Zig `0.17.0`）：

   ```sh
   ios/scripts/build-ghostty-vt.sh
   ```

2. **修改为你自己的 Bundle ID 与 App Group**（原项目里的 `wiki.wind.windrex` 属于作者 Apple Team，不能直接用你的账号签名）。例如改为 `com.example.windrex`，需同步修改以下 4 处：

   | 文件 | 修改内容 |
   |---|---|
   | `ios/project.yml` | 将 `PRODUCT_BUNDLE_IDENTIFIER` 中的 `wiki.wind.windrex` → `com.example.windrex`、`wiki.wind.windrex.widgets` → `com.example.windrex.widgets`、`wiki.wind.windrex.tests` → `com.example.windrex.tests`。 |
   | `ios/GoRex/GoRex.entitlements` | 将 `group.wiki.wind.windrex` → `group.com.example.windrex`。 |
   | `ios/GoRexWidgets/GoRexWidgets.entitlements` | 将 `group.wiki.wind.windrex` → `group.com.example.windrex`。 |
   | `ios/Shared/WidgetSnapshot.swift` | 将 `static let group = "group.wiki.wind.windrex"` → `"group.com.example.windrex"`。 |

   > **如果你使用的是免费个人 Apple ID（非 99 美元付费开发者账号）：**
   > 免费账号无法签名 Push Notifications、iCloud KV Store 和 App Group。请再额外从 `ios/GoRex/GoRex.entitlements` 删除 `aps-environment`、`com.apple.developer.ubiquity-kvstore-identifier` 和 `com.apple.security.application-groups`，并在 `ios/project.yml` 去掉 `GoRexWidgets` 依赖/target 后再生成工程即可正常跑通核心终端与中继连接。付费开发者账号则可完整保留小组件、灵动岛与 iCloud 同步。
   >
   > 请仅在本地保留个人 Bundle ID 改动，不要提交到 PR。

3. **生成 Xcode 工程并运行到 iPhone**：

   ```sh
   cd ios && xcodegen generate
   open GoRex.xcodeproj
   ```

   在 Xcode 中选中 `GoRex`（以及保留了的 `GoRexWidgets`）→ **Signing & Capabilities** → 选择你自己的 **Team**，顶部选择已连接的 iPhone，按 **⌘R** 安装运行（首次运行需在 iPhone **设置 › 通用 › VPN 与设备管理** 中信任开发者证书）。

### 5B. 手机端一次扫码导入全部主机

1. 打开 iPhone 上的 **WindRex** → 点击 **添加主机（Add Host）** → **扫描二维码（Scan QR Code）**（或粘贴 `#r=` 链接）。
2. 扫描第三步生成的 **中继舰队（`#r=`）** 二维码。
3. App 会校验中继证书指纹、把密钥存入系统 Keychain，并**自动发现且导入所有在线主机**（`dev-box-1`、`gpu-node-1`、`alice-mac`……）。
4. 以后每当你往同一中继新加一台服务器，在手机主机列表**下拉刷新**即可自动同步出现，无需再次扫码。

### 5C. 另一台桌面端（macOS / Linux / Windows）接入

1. 打开 **设置 › 远程主机 → 添加远程主机…**。
2. 粘贴第三步的 `#r=` 中继舰队链接（或单机 `#k=` 链接）。
3. 在 **中继舰队（Relay Fleets）** 列表中点击单台 **添加** 或 **全部添加**。同一局域网下会自动走局域网直连，切到外网自动走中继。

### 5D. 可选 Web 客户端（`web/`）

```sh
cd web && npm ci && npm run dev
```

打开本地地址后在 **设置 › 主机** 中添加主机网关地址即可。

---

## 6. 常见问题排查

| 现象 | 排查命令 | 解决方法 |
|---|---|---|
| 主机 `rexapi direct status` 显示 `connected: false` | VPS 上看 `journalctl -u windrex-relay -n 30`；主机上看 `rexapi direct status` | 检查 VPS 安全组/防火墙是否放行 `TCP 7443`、`--secret` 是否与 `WINDREX_RELAY_SECRET` 一致、`--pin` 是否匹配当前证书指纹。 |
| 报错 `Invalid relay TLS certificate pin` 或证书域名不匹配 | 查看 `windrex-relay` 启动日志中的 `self-signed TLS cert pin:` | 确保启动自签名中继时设置了 `-hosts`（或 `WINDREX_RELAY_HOSTS`）为公网 IP 或域名，且 `--pin` / `#p=` 为完整的 43 位指纹；如需重新生成 SAN，删掉 `-data-dir`（或 `WINDREX_RELAY_DATA_DIR`）下旧证书后重启。 |
| `GET /api/hosts` 返回 `404` 或提示发现功能未开启 | `curl -k -i https://relay.example.com:7443/api/hosts` | 给 `windrex-relay` 设置 `-secret` 或 `WINDREX_RELAY_SECRET`（未设置密钥时自动关闭发现接口）。 |
| 主机出现在舰队列表中但显示 **需要单机二维码** | 检查 `GET /api/hosts` 返回中该主机的 `fleet_auth` | 在该主机重新执行 `rexapi direct relay ... --trust-relay`（或桌面端打开 **允许中继舰队访问**）。 |
| 挂在 Nginx 后隧道秒断或返回 `400`/`426` | 查看 Nginx error log | 确认配置了 `proxy_http_version 1.1`、`Upgrade`、`Connection "upgrade"`、`proxy_buffering off` 与长超时（`proxy_read_timeout 3600s`）。 |
| 在公司/家里同局域网却始终走中继不走直连 | 主机上查 `rexapi direct status` 中的 `lan direct:` | 确认主机防火墙放行了局域网对 `TCP 7443` 的入站访问，且未设置 `--lan-direct=false`。 |
| 离线 Linux 主机启动 `windrex-server` 提示缺少 `libghostty-vt.so` | `windrex-server server status` | 将 `libghostty-vt.so` 放到 `windrex-server` 同目录，或设置环境变量 `MYGO_GHOSTTY_VT`。 |
