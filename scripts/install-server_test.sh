#!/usr/bin/env bash
set -euo pipefail

# Self-contained regression tests for scripts/install-server.sh (Issue #90):
#   1. Installing with --systemd disables legacy gorex-server.service without
#      stopping/killing a running server and warns on split NO_PROXY/no_proxy.
#   2. Mismatched NO_PROXY vs lowercase no_proxy triggers a clear warning,
#      while matching values produce no warning.

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/.." && pwd)"
INSTALLER="${REPO_ROOT}/scripts/install-server.sh"

TMP_ROOT="$(mktemp -d)"
trap 'rm -rf "$TMP_ROOT"' EXIT

fail() {
  echo "FAIL: $*" >&2
  exit 1
}

assert_contains() {
  local haystack="$1"
  local needle="$2"
  local label="$3"
  if [[ "$haystack" != *"$needle"* ]]; then
    fail "${label}: expected output to contain '${needle}'\n--- actual ---\n${haystack}"
  fi
}

assert_not_contains() {
  local haystack="$1"
  local needle="$2"
  local label="$3"
  if [[ "$haystack" == *"$needle"* ]]; then
    fail "${label}: expected output NOT to contain '${needle}'\n--- actual ---\n${haystack}"
  fi
}

test_legacy_gorex_unit_disabled_without_stopping() {
  local work="${TMP_ROOT}/case1"
  local fake_home="${work}/home"
  local fake_bin="${work}/fakebin"
  local unit_dir="${fake_home}/.config/systemd/user"
  local stage="${work}/stage"
  local archive="${work}/windrex-server_test_linux_amd64.tar.gz"
  local sums="${work}/SHA256SUMS"
  local log="${work}/systemctl.log"

  mkdir -p "$fake_home" "$fake_bin" "$unit_dir" "${stage}/packaging/linux"
  cat > "${unit_dir}/gorex-server.service" <<'EOF'
[Unit]
Description=GoRex session server
[Service]
Environment=HTTP_PROXY=http://127.0.0.1:7890
Environment=NO_PROXY=localhost,100.64.0.0/10
ExecStart=/usr/local/bin/windrex-server -server
EOF

  # Build a minimal valid server archive with real unit templates.
  printf '#!/usr/bin/env bash\nexit 0\n' > "${stage}/windrex-server"
  chmod 0755 "${stage}/windrex-server"
  cp "${REPO_ROOT}/packaging/linux/windrex-server.user.service" "${stage}/packaging/linux/"
  cp "${REPO_ROOT}/packaging/linux/windrex-server.service" "${stage}/packaging/linux/"
  tar -czf "$archive" -C "$stage" windrex-server packaging/linux/windrex-server.user.service packaging/linux/windrex-server.service
  (cd "$work" && sha256sum "$(basename "$archive")" > "$sums")

  # Mock systemctl to record invocations and report gorex-server.service as active + enabled.
  cat > "${fake_bin}/systemctl" <<EOF
#!/usr/bin/env bash
echo "\$*" >> "${log}"
case "\$*" in
  *"is-enabled gorex-server.service"*) echo "enabled"; exit 0 ;;
  *"is-active gorex-server.service"*) echo "active"; exit 0 ;;
  *"disable gorex-server.service"*) exit 0 ;;
  *"daemon-reload"*) exit 0 ;;
  *) exit 0 ;;
esac
EOF
  chmod 0755 "${fake_bin}/systemctl"

  local out
  out="$(
    HOME="$fake_home" \
    XDG_CONFIG_HOME="${fake_home}/.config" \
    PATH="${fake_bin}:$PATH" \
    NO_PROXY="localhost,100.64.0.0/10" \
    no_proxy="localhost,100.64.0.0/10" \
    bash "$INSTALLER" \
      --user --systemd --no-upgrade \
      --archive "$archive" --checksums "$sums" 2>&1
  )"

  [ -f "${unit_dir}/windrex-server.service" ] || fail "windrex-server.service was not installed"
  local sc_calls
  sc_calls="$(cat "$log")"
  assert_contains "$sc_calls" "--user disable gorex-server.service" "legacy unit disable"
  assert_contains "$sc_calls" "--user daemon-reload" "systemd daemon-reload"
  assert_not_contains "$sc_calls" "stop" "must never stop running legacy server"
  assert_not_contains "$sc_calls" "restart" "must never restart running legacy server"
  assert_contains "$out" "Disabled legacy gorex-server.service" "migration notice"
  assert_contains "$out" "still active" "active legacy server notice"
  assert_contains "$out" "no_proxy" "legacy unit NO_PROXY/no_proxy warning"
  echo "PASS: test_legacy_gorex_unit_disabled_without_stopping"
}

test_proxy_case_split_warning() {
  local out_mismatch out_match
  out_mismatch="$(
    NO_PROXY="localhost,100.64.0.0/10" \
    no_proxy="localhost" \
    bash "$INSTALLER" --user --dry-run 2>&1
  )"
  assert_contains "$out_mismatch" "NO_PROXY and no_proxy differ" "mismatch warning"

  out_match="$(
    NO_PROXY="localhost,100.64.0.0/10" \
    no_proxy="localhost,100.64.0.0/10" \
    bash "$INSTALLER" --user --dry-run 2>&1
  )"
  assert_not_contains "$out_match" "NO_PROXY and no_proxy differ" "no warning when matched"
  echo "PASS: test_proxy_case_split_warning"
}

test_legacy_gorex_unit_disabled_without_stopping
test_proxy_case_split_warning
echo "ALL TESTS PASSED"
