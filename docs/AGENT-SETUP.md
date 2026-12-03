# WindRex Agent Deployment & Multi-Device Setup Runbook

> **Audience:** AI coding and operations agents (Claude Code, Codex, Antigravity, Devin, OpenCode, etc.) helping a user deploy WindRex across a VPS relay, multiple Linux/macOS hosts, and iOS/desktop clients.
>
> **Scope note:** This runbook is for **deploying and configuring** WindRex for an end user. If you are **developing or submitting PRs** to the WindRex repository itself, read `AGENTS.md` instead.

Human-readable guides: [English (`docs/SETUP.md`)](SETUP.md) · [简体中文 (`docs/SETUP.zh-CN.md`)](SETUP.zh-CN.md).

---

## 0. Non-Negotiable Safety Guardrails

1. **Never kill a running session server (`windrex-server` / `gorex -server`) to upgrade it.** Killing it terminates every running shell and PTY. Always replace the binary and run `windrex-server server upgrade` (or `systemctl reload windrex-server`).
2. **Never commit, log publicly, or echo secrets into shared files.** Treat `WINDREX_RELAY_SECRET`, `#r=` Relay Fleet URLs, and `#k=` host pairing URLs as credentials. Store systemd secrets in `0600` env files (`/etc/default/windrex-relay` or `~/.config/windrex-relay/env`).
3. **Never pipe `curl` output directly into `sh` or `tar`.** Always verify SHA-256 digests (`scripts/install-server.sh` already enforces `SHA256SUMS`; `ios/scripts/build-ghostty-vt.sh` pins Zig's SHA-256).
4. **Never commit a user's personal iOS Bundle ID / Team / App Group edits** if working inside a git clone of this repository.
5. **Confirm destructive or system-wide actions** (opening firewall ports, editing `/etc/systemd/system`, modifying Nginx/Caddy configs) before running `sudo` on a user's machine.

---

## 1. Collect These Inputs From the User First

Ask the user for (or infer from their workspace/SSH config and confirm):

| Parameter | Variable | Example | Notes |
|---|---|---|---|
| Relay VPS SSH target & public endpoint | `VPS_SSH`, `RELAY_HOST`, `RELAY_PORT` | `ubuntu@203.0.113.10`, `relay.example.com`, `7443` | Omit relay entirely only if every host has a public IP (use Direct TLS instead). |
| Relay TLS mode | `TLS_MODE` | `self-signed` / `ca-cert` / `reverse-proxy` | Default to `self-signed` if no domain/proxy exists; `reverse-proxy` if Caddy/Nginx already owns `:443`. |
| Target hosts list | `HOSTS[]` (`ssh_alias`, `os/arch`, `display_name`, `systemd_mode`) | `dev-box-1` (`linux/amd64`, `user`), `gpu-node-1` (`linux/arm64`, `user`), `alice-mac` (`darwin/arm64`, desktop) | Choose unique, human-readable `display_name` values so the sidebar stays clear. |
| Whether to set up iPhone client | `SETUP_IOS`, `IOS_BUNDLE_PREFIX`, `PAID_APPLE_DEV` | `yes`, `com.example.windrex`, `yes` or `no` | Needed only if the user wants to build WindRex onto a physical iPhone from Xcode. |

Generate one high-entropy shared secret locally (do not ask the user to invent a weak password):

```sh
RELAY_SECRET="$(openssl rand -base64 32 | tr -d '=+/')"
```

---

## 2. Architecture Mental Model (For Planning)

- **Topology:** `iPhone / Desktop Clients` → (`LAN Direct :7443` when on same LAN, else `VPS windrex-relay :7443`) → `Host (windrex-server or Desktop app)`.
- **One-scan fleet discovery (`NET-010`):** Every host registers to the same `windrex-relay` with `--secret "$RELAY_SECRET" --name "<display_name>" --trust-relay`. Each host derives its own expected relay token via `HMAC-SHA256(RELAY_SECRET, "windrex-fleet-v1:" + host_id)`. The relay remains stateless and stores zero tokens. Scanning **one** `#r=` Relay Fleet QR on iPhone (or pasting it on Desktop) discovers and connects every `fleet_auth: true` host automatically.
- **Automatic LAN direct upgrade (`NET-011`):** By default (`--lan-direct=true`), each relay host also binds a local pinned Direct TLS listener on `:7443` and advertises its RFC1918 LAN IPs to the relay. Clients race LAN direct first (200 ms head start) and fall back to the relay transparently when off-LAN.
- **CLI naming:** Standalone headless Linux server binary is `windrex-server`; inside desktop-spawned terminals, the `PATH` shim is `gorex`. Both support identical `rexapi direct ...` subcommands.

---

## 3. Step-by-Step Execution Plan With Deterministic Checks

### Phase A — Build Binaries (Local Cross-Compile Preferred)

Check `go version` (requires Go `1.27.4+`). Cross-compile from the repo root so remote VPS/Linux boxes do not need Go installed:

```sh
# 1. Build windrex-relay for the VPS architecture (amd64 or arm64)
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags "-s -w" \
  -o build/windrex-relay-linux-amd64 ./cmd/windrex-relay

# 2. Build windrex-server for each Linux host architecture you need
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags "-s -w" \
  -o build/windrex-server-linux-amd64 ./cmd/windrex-server
```

**Verify Phase A:**

```sh
file build/windrex-relay-linux-amd64 build/windrex-server-linux-amd64
# Both must report ELF 64-bit executables for the target arch.
```

---

### Phase B — Deploy & Verify `windrex-relay` on the VPS

1. Copy `build/windrex-relay-linux-<arch>` and `packaging/linux/windrex-relay.service` to the VPS.
2. Install binary, service user, and systemd unit:

```sh
# Run on VPS
sudo useradd --system --no-create-home --shell /usr/sbin/nologin windrex-relay || true
sudo install -m 0755 /tmp/windrex-relay /usr/local/bin/windrex-relay
sudo install -m 0644 /tmp/windrex-relay.service /etc/systemd/system/windrex-relay.service
```

3. Write the `0600` environment file `/etc/default/windrex-relay` based on `TLS_MODE` (no `ExecStart` drop-in override needed—`windrex-relay` reads `WINDREX_RELAY_*` directly, and the unit defaults `WINDREX_RELAY_DATA_DIR=/var/lib/windrex-relay`):
   - **`self-signed`**:
     ```sh
     sudo install -m 0600 /dev/null /etc/default/windrex-relay
     sudo tee /etc/default/windrex-relay >/dev/null <<EOF
     WINDREX_RELAY_LISTEN=:${RELAY_PORT}
     WINDREX_RELAY_HOSTS=${RELAY_HOST}
     WINDREX_RELAY_SECRET=${RELAY_SECRET}
     EOF
     ```
   - **`ca-cert`**: replace `WINDREX_RELAY_HOSTS=...` with `WINDREX_RELAY_CERT=<CERT_PATH>` and `WINDREX_RELAY_KEY=<KEY_PATH>`.
   - **`reverse-proxy`**: set `WINDREX_RELAY_LISTEN=127.0.0.1:7443` and `WINDREX_RELAY_HTTP=true` (omit `WINDREX_RELAY_HOSTS`), then configure Caddy (`reverse_proxy 127.0.0.1:7443`) or Nginx (with `proxy_http_version 1.1`, `Upgrade`, `Connection "upgrade"`, `proxy_buffering off`, `proxy_read_timeout 3600s`).
   - *(For a user-level systemd service, install `packaging/linux/windrex-relay.user.service` and put the same variables in `~/.config/windrex-relay/env`.)*

4. Start service and capture `RELAY_PIN` (only needed for `self-signed`):

```sh
sudo systemctl daemon-reload
sudo systemctl enable --now windrex-relay
sudo journalctl -u windrex-relay -n 25 --no-pager
```

Parse the 43-character pin from the log line `self-signed TLS cert pin: <RELAY_PIN>`.

5. **Verify Phase B (must pass before Phase C):**

```sh
# Add -k only when TLS_MODE=self-signed
curl -fsS -k -H "Authorization: Bearer ${RELAY_SECRET}" \
  "https://${RELAY_HOST}:${RELAY_PORT}/api/hosts"
# Expected HTTP 200 and JSON body: {"hosts":[]}
```

If this fails, check VPS firewall/security group for `TCP ${RELAY_PORT}` before continuing.

---

### Phase C — Install & Register Every Host (Loop Over `HOSTS[]`)

#### For each Linux Headless Host (`user` systemd mode, recommended for personal dev machines)

1. Copy `build/windrex-server-linux-<arch>` and `packaging/linux/windrex-server.user.service` to the host.
2. Install binary (if upgrading an existing installation, replace atomically and run `server upgrade` instead of restarting):

```sh
# Run on Linux host
mkdir -p ~/.local/lib/windrex ~/.local/bin ~/.config/systemd/user
install -m 0755 /tmp/windrex-server ~/.local/lib/windrex/windrex-server.new
mv -f ~/.local/lib/windrex/windrex-server.new ~/.local/lib/windrex/windrex-server
ln -sf ~/.local/lib/windrex/windrex-server ~/.local/bin/windrex-server
install -m 0644 /tmp/windrex-server.user.service ~/.config/systemd/user/windrex-server.service
systemctl --user daemon-reload

if ~/.local/bin/windrex-server server status >/dev/null 2>&1; then
  ~/.local/bin/windrex-server server upgrade
else
  systemctl --user enable --now windrex-server
fi
loginctl enable-linger "$USER" 2>/dev/null || true
```

*(If the host has no outbound internet to auto-fetch `libghostty-vt.so`, read its pinned URL & SHA-256 from `$(go list -m -f '{{.Dir}}' github.com/egoist/mygo)/plugins/terminal/mygo-plugin.json`, verify locally, and copy `libghostty-vt.so` into `~/.local/lib/windrex/`.)*

3. Register the host with the Relay Fleet:

```sh
# Omit --pin when TLS_MODE is ca-cert or reverse-proxy
~/.local/bin/windrex-server rexapi direct relay \
  --url "https://${RELAY_HOST}:${RELAY_PORT}" \
  --pin "${RELAY_PIN}" \
  --secret "${RELAY_SECRET}" \
  --name "${DISPLAY_NAME}" \
  --trust-relay
```

4. **Verify this host (must pass):**

```sh
~/.local/bin/windrex-server server status --json
~/.local/bin/windrex-server rexapi direct status
```

Assert:
- `server status --json` exits `0` and shows `"running": true`.
- `rexapi direct status` prints:
  - `direct: connected to relay`
  - `relay fleet auth: enabled`
  - `name: <DISPLAY_NAME>`

#### For each macOS Desktop Host

1. Build or launch the desktop app (`go tool mygo build -sign -` or `go tool mygo dev -background`).
2. Run the exact same `rexapi direct relay` command (using `gorex` inside a WindRex terminal, or the built app binary), or have the user enter the values in **Settings › Server › Direct / Relay Access** and toggle **Allow Relay Fleet access**.

#### Verify Full Fleet Visibility on the Relay

After all N hosts are registered:

```sh
curl -fsS -k -H "Authorization: Bearer ${RELAY_SECRET}" \
  "https://${RELAY_HOST}:${RELAY_PORT}/api/hosts"
```

Assert every expected host appears in `.hosts[]` with `"name": "<DISPLAY_NAME>"` and `"fleet_auth": true`.

---

### Phase D — Emit One Relay Fleet QR (`#r=`) & Hand Off to User

Run on any registered host:

```sh
windrex-server rexapi direct fleet-qr --label "My Fleet"
```

Deliver the printed QR code / `#r=` URL privately to the user:
- **Desktop client:** Open **Settings › Remote Hosts → Add Remote Host…**, paste the `#r=` URL, and click **Add All** under **Relay Fleets**.
- **iOS client:** Open **WindRex → Add Host → Scan QR Code** and scan the `#r=` QR once. All online hosts import automatically; future hosts sync via pull-to-refresh.

---

### Phase E — Optional: Help User Build WindRex onto Physical iPhone

Only run on macOS with Xcode and `xcodegen >= 2.45.1` installed.

1. Check tools:
   ```sh
   xcodebuild -version
   xcodegen --version   # must be >= 2.45.1
   ```
2. Build `GhosttyVt.xcframework`:
   ```sh
   ios/scripts/build-ghostty-vt.sh
   ```
3. Patch personal signing identifiers locally (do **not** commit):
   - `ios/project.yml`: replace `wiki.wind.windrex` → `${IOS_BUNDLE_PREFIX}`, `wiki.wind.windrex.widgets` → `${IOS_BUNDLE_PREFIX}.widgets`, `wiki.wind.windrex.tests` → `${IOS_BUNDLE_PREFIX}.tests`.
   - `ios/GoRex/GoRex.entitlements`, `ios/GoRexWidgets/GoRexWidgets.entitlements`, and `ios/Shared/WidgetSnapshot.swift`: replace `group.wiki.wind.windrex` → `group.${IOS_BUNDLE_PREFIX}`.
   - **If `PAID_APPLE_DEV=no` (free Personal Apple ID):** remove `aps-environment`, `com.apple.developer.ubiquity-kvstore-identifier`, and `com.apple.security.application-groups` from `ios/GoRex/GoRex.entitlements`, and remove the `GoRexWidgets` dependency and target from `ios/project.yml`.
4. Generate Xcode project and verify build:
   ```sh
   cd ios && xcodegen generate
   # Smoke-check simulator compile before opening Xcode for device signing:
   xcodebuild -scheme GoRex -destination 'generic/platform=iOS Simulator' CODE_SIGNING_ALLOWED=NO build
   open GoRex.xcodeproj
   ```
5. Instruct the user to select their **Team** under **Signing & Capabilities** in Xcode and run the `GoRex` scheme on their plugged-in iPhone.

---

## 4. Agent Troubleshooting Decision Tree

| Observed Failure | Check | Action |
|---|---|---|
| `curl .../api/hosts` returns `404` | Relay started without `-secret` / `WINDREX_RELAY_SECRET` | Set `WINDREX_RELAY_SECRET` in `/etc/default/windrex-relay` and restart `windrex-relay`. |
| `curl .../api/hosts` returns `401` | Secret mismatch | Confirm exact `RELAY_SECRET` without trailing newline/quotes. |
| `rexapi direct status` shows TLS/pin error | Compare relay startup `self-signed TLS cert pin:` vs host `--pin` | Verify `-hosts` (or `WINDREX_RELAY_HOSTS`) contains the exact hostname/IP in `--url` and re-run `rexapi direct relay --pin <pin> ...`. |
| Host visible in `/api/hosts` without `"fleet_auth": true` | `rexapi direct status` shows `relay fleet auth: disabled` | Re-run `rexapi direct relay ... --trust-relay` on that host. |
| Host not upgrading to LAN Direct on same subnet | Check `lan direct:` in `rexapi direct status` | Confirm host firewall allows LAN `TCP 7443`, host NIC is not filtered as virtual tunnel, and `--lan-direct=false` was not set. |
| `server upgrade` refuses identical binary | `windrex-server server status` | If intentionally re-execing same mtime binary, pass `--force`; never kill the server. |
| Single-host Direct TLS needed instead of relay | Host has public IP / port forward | Run `windrex-server rexapi direct on --listen :7443 --public https://<PUBLIC_IP>:7443 --name <NAME>` and hand the user the printed `#k=` QR. |
