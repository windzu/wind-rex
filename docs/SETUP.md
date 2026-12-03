# WindRex Multi-Device, Relay & Mobile Deployment Guide

English · [简体中文](SETUP.zh-CN.md) · [AI Agent Runbook](AGENT-SETUP.md)

This guide walks through setting up a complete multi-device WindRex environment from scratch:

- **1 stateless relay server** (`windrex-relay`) on a reachable VPS
- **N remote hosts** (Linux servers running `windrex-server` and/or macOS/Windows desktops)
- **iPhone / iPad** (built from source onto your own device) and **Desktop clients** connecting to **all hosts with a single QR scan**

If you want an AI coding/ops agent (Claude Code, Codex, Antigravity, Devin, etc.) to perform this setup for you, point it directly at [`docs/AGENT-SETUP.md`](AGENT-SETUP.md).

---

## 1. Roles, Binaries & Ports at a Glance

WindRex has no user accounts and no central coordination server. Four small components work together:

| Role | Binary / App | Build Command | Purpose |
|---|---|---|---|
| **Stateless Relay (VPS)** | `windrex-relay` | `CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o build/windrex-relay ./cmd/windrex-relay` | Bridges NAT'd hosts to mobile/desktop clients and serves authenticated host discovery (`GET /api/hosts`). Zero stored credentials or state. |
| **Headless Linux Host** | `windrex-server` | `CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o build/windrex-server ./cmd/windrex-server` | Lightweight (~17 MB) persistent session server + Rex API gateway + admin CLI. Zero X11/Wayland/GTK dependencies. |
| **Desktop App (macOS / Linux / Windows)** | WindRex app (`wind-rex`) | `go tool mygo build -sign -` (or `go tool mygo dev -background`) | Desktop client + built-in local session server. Inside terminals spawned by WindRex, the CLI shim on `PATH` is named `gorex`. |
| **Mobile Client (iOS / iPadOS)** | WindRex (`ios/GoRex.xcodeproj`) | `ios/scripts/build-ghostty-vt.sh` + `xcodegen generate` + Xcode | Native Ghostty Metal terminal, Live Activities, Widgets, QR pairing, Relay Fleet auto-sync. |

### Firewall & Port Matrix

| Machine | Port | Direction | Required? | Purpose |
|---|---|---|---|---|
| **VPS (`windrex-relay`)** | `TCP 7443` (or `443`) | Inbound | **Yes** | Host outbound tunnels (`/relay/host`), host discovery (`/api/hosts`), and client relay connections. |
| **Relay Host (Linux / Mac)** | `TCP 7443` (or random fallback port) | Inbound on LAN only | Recommended | Automatic **LAN Direct Upgrade** ([`NET-011`](NET-011-lan-direct-upgrade.md)): clients on the same office/home LAN bypass the VPS relay with sub-15 ms latency and fall back to the relay automatically when away. Never needs WAN exposure. |
| **Direct TLS Host (No Relay)** | `TCP 7443` | Inbound | Only if not using a relay | Direct TLS listener (`rexapi direct on`) when the host has a public IP or router port forward. |

### Prerequisites

- **Go `1.27.4+`** on any machine where you build Go binaries (or cross-compile Linux `amd64`/`arm64` binaries on your Mac with `GOOS=linux GOARCH=amd64 CGO_ENABLED=0`).
- **For iOS builds (macOS only)**: Full Xcode (iOS 26.0+ SDK), `xcodegen` (`>= 2.45.1`, install via `brew install xcodegen`), and an Apple ID / Apple Developer account for signing onto your iPhone. (`ios/scripts/build-ghostty-vt.sh` automatically downloads a SHA-256-verified Zig `0.17.0` toolchain—you do not need to install Zig manually.)

---

## 2. Step 1 — Deploy the Stateless Relay (`windrex-relay`) on a VPS

Generate one strong shared secret for your relay fleet (keep this secret private—it authorizes host registration, host discovery, and per-host HMAC fleet tokens):

```sh
RELAY_SECRET="$(openssl rand -base64 32 | tr -d '=+/')"
echo "$RELAY_SECRET"
```

### Build `windrex-relay`

Either build directly on the VPS, or cross-compile from your Mac and copy `build/windrex-relay` to `/usr/local/bin/windrex-relay`:

```sh
# Cross-compile for Linux amd64 (use GOARCH=arm64 for ARM VPS)
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags "-s -w" \
  -o build/windrex-relay ./cmd/windrex-relay
```

### Choose a TLS Mode

#### Mode A — Self-Signed TLS with Certificate Pinning (Simplest, Works with Bare IP or Domain)

No domain or Let's Encrypt setup required. Pass `-hosts` with your VPS public IP or domain so it is embedded in the certificate SAN:

```sh
/usr/local/bin/windrex-relay \
  -listen :7443 \
  -hosts relay.example.com \
  -secret "$RELAY_SECRET"
```

On first launch, `windrex-relay` creates a persistent self-signed ECDSA certificate under `-data-dir` (default `~/.config/windrex-relay`) and prints its 43-character SHA-256 pin:

```text
windrex-relay listening on https://[::]:7443
host discovery: enabled at GET /api/hosts (requires Authorization: Bearer <secret>)
self-signed TLS cert pin: <RELAY_CERT_PIN>
connect a host with:
  gorex rexapi direct relay --url https://<your-public-host-or-ip>:7443 --pin <RELAY_CERT_PIN> --secret <secret> --name <host-name> --trust-relay
fleet discovery URL template:
  https://<your-public-host-or-ip>:7443/#r=<secret>&p=<RELAY_CERT_PIN>
```

Save `<RELAY_CERT_PIN>`—you will pass it as `--pin` on each host.

#### Mode B — CA-Signed Certificate (Let's Encrypt / ZeroSSL)

```sh
/usr/local/bin/windrex-relay \
  -listen :7443 \
  -cert /etc/letsencrypt/live/relay.example.com/fullchain.pem \
  -key /etc/letsencrypt/live/relay.example.com/privkey.pem \
  -secret "$RELAY_SECRET"
```

With a CA-signed certificate, omit `--pin` when registering hosts.

#### Mode C — Behind Caddy or Nginx Reverse Proxy (`-http` Mode)

Run `windrex-relay` on loopback only:

```sh
/usr/local/bin/windrex-relay \
  -listen 127.0.0.1:7443 \
  -http \
  -secret "$RELAY_SECRET"
```

Caddy example (WebSocket upgrades work automatically):

```caddyfile
relay.example.com {
    reverse_proxy 127.0.0.1:7443
}
```

Nginx example (WebSocket headers and long read timeout are required):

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

### Persist `windrex-relay` with systemd

Templates live in `packaging/linux/windrex-relay.service` (system) and `packaging/linux/windrex-relay.user.service` (user). All operational options (`WINDREX_RELAY_LISTEN`, `WINDREX_RELAY_DATA_DIR`, `WINDREX_RELAY_HOSTS`, `WINDREX_RELAY_CERT`, `WINDREX_RELAY_KEY`, `WINDREX_RELAY_HTTP`, `WINDREX_RELAY_SECRET`) can be set directly in the environment file—no systemd `ExecStart` drop-in override is needed.

For a system service:

```sh
sudo useradd --system --no-create-home --shell /usr/sbin/nologin windrex-relay || true
sudo install -m 0755 build/windrex-relay /usr/local/bin/windrex-relay
sudo install -m 0644 packaging/linux/windrex-relay.service /etc/systemd/system/windrex-relay.service

# Configure the relay in a root-readable env file (Mode A self-signed example)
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

Adjust `/etc/default/windrex-relay` for the other TLS modes (the unit already sets `WINDREX_RELAY_DATA_DIR=/var/lib/windrex-relay` by default):

- **Mode B (CA-signed cert):** replace `WINDREX_RELAY_HOSTS` with `WINDREX_RELAY_CERT=/etc/letsencrypt/live/relay.example.com/fullchain.pem` and `WINDREX_RELAY_KEY=/etc/letsencrypt/live/relay.example.com/privkey.pem`.
- **Mode C (behind Caddy / Nginx):** set `WINDREX_RELAY_LISTEN=127.0.0.1:7443` and `WINDREX_RELAY_HTTP=true` (and omit `WINDREX_RELAY_HOSTS`).
- **User service:** install `packaging/linux/windrex-relay.user.service` to `~/.config/systemd/user/windrex-relay.service` and put the same variables in `~/.config/windrex-relay/env`.

### Verify Step 1

Check that the relay responds to authenticated host discovery (add `-k` only for self-signed Mode A):

```sh
curl -fsS -k -H "Authorization: Bearer ${RELAY_SECRET}" https://relay.example.com:7443/api/hosts
# Expected: {"hosts":[]}
```

---

## 3. Step 2 — Set Up & Register Your Hosts (Linux Servers & Macs)

Repeat this step on every machine you want to control (`dev-box-1`, `gpu-node-1`, `alice-mac`, etc.).

### 3A. Linux Headless Host (`windrex-server`)

1. **Build and install `windrex-server`**:

   ```sh
   CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o build/windrex-server ./cmd/windrex-server
   mkdir -p ~/.local/lib/windrex ~/.local/bin
   install -m 0755 build/windrex-server ~/.local/lib/windrex/windrex-server
   ln -sf ~/.local/lib/windrex/windrex-server ~/.local/bin/windrex-server
   ```

   > **Offline hosts & `libghostty-vt.so`:** On hosts with internet access, `windrex-server` fetches `libghostty-vt.so` on first start. For air-gapped or restricted hosts, place the SHA-256-verified `libghostty-vt.so` (URL and digest pinned in `$(go list -m -f '{{.Dir}}' github.com/egoist/mygo)/plugins/terminal/mygo-plugin.json`) next to `windrex-server` in `~/.local/lib/windrex/`, or set `MYGO_GHOSTTY_VT=/path/to/libghostty-vt.so`.
   >
   > Once GitHub Releases are published, you can also install/upgrade with one checksum-verified command: `scripts/install-server.sh --user --systemd` (or `--system --systemd`).

2. **Start as a persistent user systemd service** (keeps shells alive across SSH disconnects and reboots):

   ```sh
   mkdir -p ~/.config/systemd/user
   install -m 0644 packaging/linux/windrex-server.user.service ~/.config/systemd/user/windrex-server.service
   systemctl --user daemon-reload
   systemctl --user enable --now windrex-server
   loginctl enable-linger "$USER"
   ```

   *(For a multi-user shared system unit, see `packaging/linux/windrex-server.service` and [`docs/REF-004-shared-server.md`](REF-004-shared-server.md).)*

3. **Register this host to your Relay Fleet**:

   ```sh
   ~/.local/bin/windrex-server rexapi direct relay \
     --url https://relay.example.com:7443 \
     --pin "<RELAY_CERT_PIN>" \
     --secret "${RELAY_SECRET}" \
     --name "dev-box-1" \
     --trust-relay
   ```

   - Omit `--pin` if your relay uses a CA-signed certificate (Mode B or Mode C).
   - `--name` sets a clear display name shown on Desktop and iOS.
   - `--trust-relay` enables **one-scan Relay Fleet auto-connect** (`NET-010`) so any device with your `#r=` fleet QR can connect automatically without scanning this host individually.
   - `--lan-direct=true` is enabled by default (`NET-011`): this host also advertises its private LAN IP on `:7443` so clients on the same LAN automatically upgrade to direct TLS while seamlessly falling back to the relay elsewhere. Pass `--lan-direct=false` only if you want to disable LAN direct upgrade.

4. **Verify this host**:

   ```sh
   ~/.local/bin/windrex-server server status
   ~/.local/bin/windrex-server rexapi direct status
   ```

   Confirm `direct: connected to relay`, `relay fleet auth: enabled`, and (if on a LAN) `lan direct: <lan-ip>:7443`.

> **Upgrading a running Linux host safely:** Never `kill` or `systemctl restart` a running server—that kills all shells. Replace the binary and run `windrex-server server upgrade` (or `systemctl --user reload windrex-server`), which hands off every live PTY in place.

### 3B. macOS Desktop Host

1. Build and start the desktop app (which automatically starts its local session server):

   ```sh
   go tool mygo build -sign -
   # Or run in dev mode without stealing focus:
   go tool mygo dev -background
   ```

2. Either configure Relay Fleet in **Settings › Server › Direct / Relay Access** (enter Relay URL, Pin if self-signed, Secret, Display Name, and turn on **Allow Relay Fleet access**), or run the CLI inside a WindRex terminal:

   ```sh
   gorex rexapi direct relay \
     --url https://relay.example.com:7443 \
     --pin "<RELAY_CERT_PIN>" \
     --secret "${RELAY_SECRET}" \
     --name "alice-mac" \
     --trust-relay
   ```

### 3C. Alternative — Single Host Without a Relay (Direct TLS)

If a host already has a public IP or router port forward to `:7443`, you can skip `windrex-relay` entirely:

```sh
windrex-server rexapi direct on \
  --listen :7443 \
  --public https://203.0.113.10:7443 \
  --name "dev-box-1"
```

### Verify All Hosts Are Online on the Relay

```sh
curl -fsS -k -H "Authorization: Bearer ${RELAY_SECRET}" https://relay.example.com:7443/api/hosts
```

You should see every registered host with `"fleet_auth": true` and its configured `"name"`.

---

## 4. Step 3 — Generate One Relay Fleet QR (`#r=`)

Run on **any** host connected to the relay (with `--trust-relay`):

```sh
windrex-server rexapi direct fleet-qr --label "My Lab"
# Or inside a desktop terminal:
gorex rexapi direct fleet-qr --label "My Lab"
```

Or on macOS Desktop: open **Settings › Server › Direct / Relay Access → Connect iPhone**, and select the **Relay Fleet** tab.

This prints a single `#r=` URL and QR code:

```text
https://relay.example.com:7443/#r=<RELAY_SECRET>&p=<RELAY_CERT_PIN>&n=My+Lab
```

> **Security note:** The `#r=` URL contains your relay fleet secret. Treat it like a password and share it only with your own devices. (If you want to grant access to just one host instead of the whole fleet, run `rexapi direct qr` without `--fleet` to emit a single-host `#k=` QR code.)

---

## 5. Step 4 — Build & Connect iPhone / iPad and Desktop Clients

### 5A. Build & Install WindRex on Your Physical iPhone (From Source)

Because public TestFlight builds are not yet published, build onto your own iPhone via Xcode on a Mac:

1. **Build `GhosttyVt.xcframework`** (downloads verified Zig `0.17.0` automatically):

   ```sh
   ios/scripts/build-ghostty-vt.sh
   ```

2. **Configure your own Bundle ID & App Group** (required because `wiki.wind.windrex` is reserved by the upstream maintainer's Apple Team). Choose a unique prefix such as `com.example.windrex` and update:

   | File | What to change |
   |---|---|
   | `ios/project.yml` | Replace `PRODUCT_BUNDLE_IDENTIFIER`: `wiki.wind.windrex` → `com.example.windrex`, `wiki.wind.windrex.widgets` → `com.example.windrex.widgets`, `wiki.wind.windrex.tests` → `com.example.windrex.tests`. |
   | `ios/GoRex/GoRex.entitlements` | Change `group.wiki.wind.windrex` → `group.com.example.windrex`. |
   | `ios/GoRexWidgets/GoRexWidgets.entitlements` | Change `group.wiki.wind.windrex` → `group.com.example.windrex`. |
   | `ios/Shared/WidgetSnapshot.swift` | Change `static let group = "group.wiki.wind.windrex"` → `"group.com.example.windrex"`. |

   > **Using a free Personal Apple ID (non-paid developer account)?**
   > Free Apple IDs cannot sign Push Notifications, iCloud Key-Value Store, or App Groups. To run the core terminal app on a free account, also remove `aps-environment`, `com.apple.developer.ubiquity-kvstore-identifier`, and `com.apple.security.application-groups` from `ios/GoRex/GoRex.entitlements`, remove the `GoRexWidgets` dependency/target in `ios/project.yml`, and regenerate. Paid Apple Developer accounts ($99/year) keep Widgets, Live Activities, and iCloud sync intact.
   >
   > Keep personal Bundle ID changes local—do not commit them to pull requests.

3. **Generate the Xcode project and run on your iPhone**:

   ```sh
   cd ios && xcodegen generate
   open GoRex.xcodeproj
   ```

   In Xcode: select the `GoRex` target (and `GoRexWidgets` if kept) → **Signing & Capabilities** → pick your **Team**, select your plugged-in iPhone as the run destination, and press **⌘R**. The installed app appears as **WindRex** (on first launch, trust your developer certificate in **iOS Settings › General › VPN & Device Management**).

### 5B. Connect iPhone to All Hosts in One Scan

1. Open **WindRex** on iPhone → tap **Add Host** → **Scan QR Code** (or paste the `#r=` link).
2. Scan the **Relay Fleet** QR from Step 3.
3. WindRex verifies the relay certificate pin, saves the relay in Keychain, and **automatically discovers and imports all online hosts** (`dev-box-1`, `gpu-node-1`, `alice-mac`, …).
4. Whenever you add a new Linux server to the same relay later, simply **pull to refresh** in WindRex on iPhone to sync it automatically—no re-scanning required.

### 5C. Connect Another Desktop (macOS / Linux / Windows)

1. Open **Settings › Remote Hosts → Add Remote Host…**.
2. Paste the `#r=` Relay Fleet URL from Step 3 (or a single-host `#k=` URL).
3. Click **Add** per host or **Add All** under **Relay Fleets**. Each host connects over LAN direct when on the same local network and automatically falls back to your relay when away.

### 5D. Optional Web Client (`web/`)

```sh
cd web && npm ci && npm run dev
```

Open the printed local URL in a browser and add your host gateway URL in **Settings › Hosts**.

---

## 6. Troubleshooting & Quick Checks

| Symptom | Diagnostic Command | Fix |
|---|---|---|
| Host says `connected: false` in `rexapi direct status` | `journalctl -u windrex-relay -n 30` on VPS; `windrex-server rexapi direct status` on host | Check VPS firewall allows `TCP 7443`, check `--secret` matches `WINDREX_RELAY_SECRET`, and check `--pin` matches the relay's current certificate pin. |
| `Invalid relay TLS certificate pin` or TLS hostname error | Check `windrex-relay` startup log for `self-signed TLS cert pin:` | Ensure `-hosts` (or `WINDREX_RELAY_HOSTS`) includes the public IP or domain when generating the relay cert, and that `#p=` / `--pin` matches the 43-char pin exactly. Delete the old cert in `-data-dir` (or `WINDREX_RELAY_DATA_DIR`) if you need to regenerate SANs. |
| `GET /api/hosts` returns `404` or "Host discovery is disabled" | `curl -k -i https://relay.example.com:7443/api/hosts` | Set `-secret` or `WINDREX_RELAY_SECRET` on `windrex-relay`; discovery is disabled when the secret is empty. |
| Host appears in Relay Fleet as **Needs single-host QR** | Check `"fleet_auth"` in `GET /api/hosts` | Re-run `rexapi direct relay ... --trust-relay` on that host (or enable **Allow Relay Fleet access** in Desktop **Settings › Server**). |
| Behind Nginx, relay tunnel disconnects or fails with `400` / `426` | Check Nginx error log | Ensure `proxy_http_version 1.1`, `Upgrade`, `Connection "upgrade"`, `proxy_buffering off`, and a long `proxy_read_timeout` (e.g. `3600s`) are set. |
| Client always uses Relay instead of LAN Direct on office Wi-Fi | Check `lan direct:` in `rexapi direct status` on host | Ensure the host's firewall allows inbound `TCP 7443` from the local subnet, and that `--lan-direct=false` was not set. |
| `windrex-server` fails on offline Linux box with missing `libghostty-vt.so` | `windrex-server server status` | Copy `libghostty-vt.so` beside `windrex-server` or set `MYGO_GHOSTTY_VT=/path/to/libghostty-vt.so`. |
