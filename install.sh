#!/usr/bin/env bash
# Install SR Code from a GitHub release binary.
#
#   curl -fsSL https://raw.githubusercontent.com/srstack/sr-code/main/install.sh | bash
#
# What it does:
#   1. Downloads the latest release binary to ~/.local/bin/srcode (override with SRCODE_INSTALL_DIR)
#   2. Installs a user-level service (launchd on macOS, systemd on Linux)
#
# To uninstall:
#   srcode setup --remove
#   # macOS:  launchctl bootout gui/$(id -u) ~/Library/LaunchAgents/io.github.srstack.srcode.plist
#   # Linux:  systemctl --user disable --now srcode
#   rm ~/.local/bin/srcode

set -euo pipefail

REPO="srstack/sr-code"
INSTALL_DIR="${SRCODE_INSTALL_DIR:-${USHER_INSTALL_DIR:-$HOME/.local/bin}}"

# --- helpers ----------------------------------------------------------------

die()  { printf '\033[31merror:\033[0m %s\n' "$*" >&2; exit 1; }
info() { printf '\033[34m==>\033[0m %s\n' "$*"; }

need() {
  command -v "$1" >/dev/null 2>&1 || die "'$1' is required but not found"
}

# --- detect platform --------------------------------------------------------

detect_platform() {
  local os arch
  os="$(uname -s | tr '[:upper:]' '[:lower:]')"
  arch="$(uname -m)"

  case "$os" in
    darwin) ;;
    linux)  ;;
    *)      die "unsupported OS: $os" ;;
  esac

  case "$arch" in
    x86_64)       arch="amd64" ;;
    aarch64|arm64) arch="arm64" ;;
    *)            die "unsupported architecture: $arch" ;;
  esac

  PLATFORM="${os}-${arch}"
}

# --- download ---------------------------------------------------------------

download_binary() (
  need curl

  local url="https://github.com/${REPO}/releases/latest/download/srcode-${PLATFORM}"
  mkdir -p "$INSTALL_DIR"

  info "Downloading srcode-${PLATFORM} → ${INSTALL_DIR}/srcode"
  # Replace a running binary only after the download completes.
  local tmp
  tmp="$(mktemp "${INSTALL_DIR}/.srcode.XXXXXX")"
  trap 'rm -f "$tmp"' EXIT
  curl -fSL --progress-bar "$url" -o "$tmp"
  chmod 755 "$tmp"
  mv -f "$tmp" "${INSTALL_DIR}/srcode"
)

# --- ensure PATH ------------------------------------------------------------

ensure_path() {
  case ":${PATH}:" in
    *":${INSTALL_DIR}:"*) return ;;
  esac
  export PATH="${INSTALL_DIR}:${PATH}"

  local line="export PATH=\"${INSTALL_DIR}:\$PATH\""
  local rc=""
  case "${SHELL:-}" in
    */zsh)  rc="$HOME/.zshrc"   ;;
    */bash) rc="$HOME/.bashrc"  ;;
  esac
  if [ -z "$rc" ] || [ ! -f "$rc" ]; then
    for f in "$HOME/.bashrc" "$HOME/.bash_profile" "$HOME/.zshrc" "$HOME/.zprofile" "$HOME/.profile"; do
      [ -f "$f" ] && rc="$f" && break
    done
  fi
  if [ -n "$rc" ]; then
    grep -qF "$INSTALL_DIR" "$rc" 2>/dev/null || printf '\n%s\n' "$line" >> "$rc"
    info "Added ${INSTALL_DIR} to PATH in ${rc}"
  else
    info "Add to your shell profile: ${line}"
  fi
}

# --- service install --------------------------------------------------------

install_service_darwin() {
  local plist_dir="$HOME/Library/LaunchAgents"
  local plist="${plist_dir}/io.github.srstack.srcode.plist"
  local bin="${INSTALL_DIR}/srcode"

  mkdir -p "$plist_dir"

  local svc_path
  svc_path="$(service_path)"

  cat > "$plist" <<EOF
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN"
  "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key>
  <string>io.github.srstack.srcode</string>
  <key>ProgramArguments</key>
  <array>
    <string>${bin}</string>
    <string>serve</string>
  </array>
  <key>RunAtLoad</key>
  <true/>
  <key>KeepAlive</key>
  <true/>
  <key>StandardOutPath</key>
  <string>/tmp/srcode.log</string>
  <key>StandardErrorPath</key>
  <string>/tmp/srcode.err</string>
  <key>EnvironmentVariables</key>
  <dict>
    <key>PATH</key>
    <string>${svc_path}</string>
  </dict>
</dict>
</plist>
EOF

  launchctl bootout "gui/$(id -u)" "$plist" 2>/dev/null || true
  launchctl bootstrap "gui/$(id -u)" "$plist"
  info "LaunchAgent installed and started"
  info "  Logs: /tmp/srcode.log"
  info "  Stop: launchctl bootout gui/$(id -u) ${plist}"
}

service_path() {
  local svc_path="" cmd p
  for cmd in claude codex kimi dsh opencode2 agy kiro-cli pi tmux; do
    p="$(command -v "$cmd" 2>/dev/null || true)"
    [ -n "$p" ] && svc_path="${svc_path:+${svc_path}:}$(dirname "$p")"
  done
  printf '%s' "${svc_path:+${svc_path}:}${INSTALL_DIR}:/usr/bin:/bin"
}

install_service_linux() {
  local unit_dir="$HOME/.config/systemd/user"
  local unit="${unit_dir}/srcode.service"
  local bin="${INSTALL_DIR}/srcode"

  need systemctl
  local svc_path
  svc_path="$(service_path)"

  mkdir -p "$unit_dir"

  cat > "$unit" <<EOF
[Unit]
Description=SR Code — coding agent workspace
After=network.target

[Service]
Type=simple
ExecStart="${bin}" serve
Restart=on-failure
RestartSec=3
Environment="PATH=${svc_path}"

[Install]
WantedBy=default.target
EOF

  systemctl --user daemon-reload
  systemctl --user enable --now srcode
  if [ "$(loginctl show-user "$USER" --property=Linger 2>/dev/null)" != "Linger=yes" ]; then
    info "To keep srcode running after logout: sudo loginctl enable-linger $USER"
  fi
  info "systemd user service installed and started"
  info "  Logs: journalctl --user -u srcode -f"
  info "  Stop: systemctl --user disable --now srcode"
}

install_service() {
  case "$(uname -s)" in
    Darwin) install_service_darwin ;;
    Linux)  install_service_linux  ;;
  esac
}

# --- main -------------------------------------------------------------------

main() {
  detect_platform
  download_binary
  ensure_path

  # Preserve custom flags and avoid starting two servers on the same port.
  local service
  for service in "$HOME/.config/systemd/user/"{srcode,usher}.service \
                 "$HOME/Library/LaunchAgents/io.github."{srstack.srcode,nexustar.usher}.plist; do
    if [ -e "$service" ]; then
      info "Kept existing service $service. Check its executable path and restart it to use ${INSTALL_DIR}/srcode."
      return
    fi
  done
  install_service

  echo
  info "Done! srcode is running on http://127.0.0.1:7777"
  info "Set a password for remote access: srcode set-password"
}

main "$@"
