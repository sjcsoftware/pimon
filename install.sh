#!/usr/bin/env bash
# PiMon installer — installs, updates, reconfigures or removes PiMon.
#
#   curl -fsSL https://raw.githubusercontent.com/sjcsoftware/pimon/main/install.sh | sudo bash
#
# Everything is asked interactively. For unattended installs set
# PIMON_PORT, PIMON_FILES, PIMON_USER and PIMON_PASS (and PIMON_YES=1).
set -euo pipefail

REPO="sjcsoftware/pimon"
BIN=/usr/local/bin/pimon
STATE=/var/lib/pimon
UNIT=/etc/systemd/system/pimon.service
GO_VERSION=1.22.12

if [ -t 1 ]; then
  B=$'\e[1m' D=$'\e[2m' R=$'\e[31m' G=$'\e[32m' Y=$'\e[33m' C=$'\e[36m' N=$'\e[0m'
else
  B='' D='' R='' G='' Y='' C='' N=''
fi
say()  { printf '%s\n' "$*"; }
info() { printf '%s==>%s %s\n' "$C" "$N" "$*"; }
ok()   { printf '%s ✓%s  %s\n' "$G" "$N" "$*"; }
warn() { printf '%s !%s  %s\n' "$Y" "$N" "$*" >&2; }
die()  { printf '%s ✗%s  %s\n' "$R" "$N" "$*" >&2; exit 1; }

# Prompts read from the terminal so the script also works when piped into bash.
TTY=/dev/tty
have_tty() { [ -r "$TTY" ] && { : <"$TTY"; } 2>/dev/null; }

ask() { # ask VAR "Question" default
  local __v="$1" q="$2" def="${3:-}" __ans=""
  if [ "${PIMON_YES:-}" = 1 ] || ! have_tty; then printf -v "$__v" '%s' "$def"; return; fi
  if [ -n "$def" ]; then printf '%s?%s %s %s[%s]%s ' "$B" "$N" "$q" "$D" "$def" "$N" >"$TTY"
  else printf '%s?%s %s ' "$B" "$N" "$q" >"$TTY"; fi
  IFS= read -r __ans <"$TTY" || true
  printf -v "$__v" "%s" "${__ans:-$def}"
}

confirm() { # confirm "Question" Y|N
  local reply
  ask reply "$1 $([ "${2:-Y}" = Y ] && echo '(Y/n)' || echo '(y/N)')" ""
  reply="${reply:-${2:-Y}}"
  [[ "$reply" =~ ^[Yy] ]]
}

ask_secret() { # ask_secret VAR "Question"
  local __v="$1" a b
  have_tty || die "no terminal for the password prompt; set PIMON_PASS"
  while :; do
    printf '%s?%s %s ' "$B" "$N" "$2" >"$TTY"; IFS= read -rs a <"$TTY"; printf '\n' >"$TTY"
    if [ "${#a}" -lt 4 ]; then warn "use at least 4 characters"; continue; fi
    printf '%s?%s Repeat password: ' "$B" "$N" >"$TTY"; IFS= read -rs b <"$TTY"; printf '\n' >"$TTY"
    [ "$a" = "$b" ] && break
    warn "passwords do not match, try again"
  done
  printf -v "$__v" '%s' "$a"
}

# ---------------------------------------------------------------- checks
[ "$(uname -s)" = Linux ] || die "PiMon runs on Linux only"
[ "$(id -u)" -eq 0 ] || die "run as root, e.g.  curl -fsSL https://raw.githubusercontent.com/$REPO/main/install.sh | sudo bash"
command -v systemctl >/dev/null && [ -d /run/systemd/system ] || die "systemd is required"
command -v curl >/dev/null || die "curl is required"

case "$(uname -m)" in
  aarch64|arm64) ARCH=arm64 ;;
  x86_64|amd64)  ARCH=amd64 ;;
  armv7l|armv7*|armv6l) ARCH=arm ;;
  *) die "unsupported CPU architecture: $(uname -m)" ;;
esac

TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT

current_port() {
  [ -f "$UNIT" ] || return 0
  sed -n 's/.*-listen [^ ]*:\([0-9]\+\).*/\1/p' "$UNIT" 2>/dev/null | head -n1 || true
}

current_files() {
  [ -f "$UNIT" ] || return 0
  sed -n 's/.*-files \([^ ]*\).*/\1/p' "$UNIT" 2>/dev/null | head -n1 || true
}

default_files() { # the invoking user's home, else the whole filesystem
  local h=""
  [ -n "${SUDO_USER:-}" ] && [ "$SUDO_USER" != root ] && h="$(getent passwd "$SUDO_USER" | cut -d: -f6)"
  [ -n "$h" ] && [ -d "$h" ] && echo "$h" || echo /
}

port_busy() { # port_busy PORT -> true if something other than pimon listens
  command -v ss >/dev/null || return 1
  ss -Hltnp "sport = :$1" 2>/dev/null | grep -v '"pimon"' | grep -q .
}

# ---------------------------------------------------------------- binary
fetch_release() {
  local base="https://github.com/$REPO/releases/latest/download" f="pimon-linux-$ARCH"
  curl -fsSL --retry 2 -o "$TMP/pimon" "$base/$f" 2>/dev/null || return 1
  if curl -fsSL -o "$TMP/SHA256SUMS" "$base/SHA256SUMS" 2>/dev/null; then
    (cd "$TMP" && grep " $f\$" SHA256SUMS | sed "s/$f\$/pimon/" | sha256sum -c --quiet -) \
      || die "checksum mismatch for the downloaded binary"
  fi
  chmod +x "$TMP/pimon"
  "$TMP/pimon" -h >/dev/null 2>&1 || "$TMP/pimon" --help 2>&1 | grep -q PiMon || return 1
}

go_ok() { # go_ok GOBIN -> go >= 1.22
  local v; v="$("$1" env GOVERSION 2>/dev/null)" || return 1
  v="${v#go}"; local maj="${v%%.*}" min; min="${v#*.}"; min="${min%%.*}"
  [ "$maj" -gt 1 ] || { [ "$maj" -eq 1 ] && [ "$min" -ge 22 ]; }
}

build_source() {
  local src="$1" gobin=""
  for g in "$(command -v go 2>/dev/null || true)" /usr/local/go/bin/go /usr/lib/go/bin/go; do
    if [ -n "$g" ] && [ -x "$g" ] && go_ok "$g"; then gobin="$g"; break; fi
  done
  if [ -z "$gobin" ]; then
    local garch="$ARCH"; [ "$ARCH" = arm ] && garch=armv6l
    info "Downloading a temporary Go $GO_VERSION toolchain (removed afterwards)"
    curl -fsSL "https://go.dev/dl/go$GO_VERSION.linux-$garch.tar.gz" | tar -xz -C "$TMP" \
      || die "could not download Go"
    gobin="$TMP/go/bin/go"
  fi
  info "Building PiMon from source"
  local ver="source"
  if command -v git >/dev/null && git -c safe.directory='*' -C "$src" rev-parse --short HEAD >/dev/null 2>&1; then
    ver="$(git -c safe.directory='*' -C "$src" describe --tags --always --dirty 2>/dev/null || echo source)"
  fi
  (cd "$src" && CGO_ENABLED=0 GOFLAGS=-trimpath GOCACHE="$TMP/gocache" GOPATH="$TMP/gopath" \
     "$gobin" build -ldflags "-s -w -X main.version=$ver" -o "$TMP/pimon" .) || die "build failed"
}

get_binary() {
  # Running from a checkout (./install.sh): build the local source.
  local here=""
  if [ -n "${BASH_SOURCE[0]:-}" ] && [ -f "${BASH_SOURCE[0]}" ]; then
    here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
  fi
  if [ -n "$here" ] && [ -f "$here/go.mod" ] && grep -q "$REPO" "$here/go.mod"; then
    build_source "$here"
  elif fetch_release; then
    ok "Downloaded the latest release for linux/$ARCH"
  else
    info "No prebuilt release available, fetching source"
    mkdir -p "$TMP/src"
    curl -fsSL "https://github.com/$REPO/archive/refs/heads/main.tar.gz" | tar -xz -C "$TMP/src" --strip-components=1 \
      || die "could not download the source"
    build_source "$TMP/src"
  fi
}

# ---------------------------------------------------------------- service
write_unit() {
  # The Files folder is writable so files can be copied in from the browser
  # (never when it is / or off). "-" keeps the unit starting if it disappears.
  local rw="$STATE"
  case "$2" in off|/) ;; *) rw="$rw -$2" ;; esac
  cat >"$UNIT" <<EOF
[Unit]
Description=PiMon system monitor
Documentation=https://github.com/$REPO
After=network-online.target docker.service tailscaled.service
Wants=network-online.target

[Service]
Type=simple
ExecStart=$BIN -listen :$1 -state $STATE -files $2
Restart=on-failure
RestartSec=3
# Root is needed to read container cgroups/netns and to start/stop units and
# containers; the filesystem is otherwise read-only to PiMon (apart from its
# state and the Files folder).
User=root
NoNewPrivileges=yes
ProtectSystem=strict
ProtectHome=read-only
ReadWritePaths=$rw
PrivateTmp=yes
ProtectKernelModules=yes
ProtectKernelLogs=yes
ProtectClock=yes
ProtectHostname=yes
RestrictSUIDSGID=yes
RestrictRealtime=yes
LockPersonality=yes
RestrictAddressFamilies=AF_UNIX AF_INET AF_INET6 AF_NETLINK
Nice=5
CPUWeight=50
MemoryMax=128M

[Install]
WantedBy=multi-user.target
EOF
}

wait_ready() {
  local _
  for _ in $(seq 1 20); do
    curl -fsS -o /dev/null "http://127.0.0.1:$1/api/me" 2>/dev/null && return 0
    sleep 0.5
  done
  return 1
}

print_urls() {
  local port="$1" ip
  say ""
  say "${B}PiMon is running.${N}"
  for ip in $(ip -4 -o addr show scope global 2>/dev/null | awk '{print $2" "$4}' \
      | grep -Ev '^(docker|br-|veth|virbr|tailscale|wg|lxc|cni|flannel|zt)' | awk '{print $2}' | cut -d/ -f1); do
    say "  LAN        ${C}http://$ip:$port${N}   ${D}(no login)${N}"
  done
  if command -v tailscale >/dev/null && ip="$(tailscale ip -4 2>/dev/null | head -n1)" && [ -n "$ip" ]; then
    say "  Tailscale  ${C}http://$ip:$port${N}   ${D}(login required)${N}"
    local dns; dns="$(tailscale status --json 2>/dev/null | sed -n 's/.*"DNSName": *"\([^"]*\)\.".*/\1/p' | head -n1 || true)"
    [ -n "$dns" ] && say "             ${C}http://$dns:$port${N}"
  fi
  say ""
  say "${D}Manage: systemctl status pimon · journalctl -u pimon -f · re-run this script to update/uninstall${N}"
}

do_install() {
  local mode="$1" port files user pass setlogin=1 def_port def_files
  def_port="${PIMON_PORT:-$(current_port)}"; def_port="${def_port:-8420}"
  while :; do
    ask port "Port to serve PiMon on" "$def_port"
    [[ "$port" =~ ^[0-9]+$ ]] && [ "$port" -ge 1 ] && [ "$port" -le 65535 ] || { warn "invalid port"; [ "${PIMON_YES:-}" = 1 ] && exit 1; continue; }
    if port_busy "$port"; then warn "port $port is already in use"; [ "${PIMON_YES:-}" = 1 ] && exit 1; def_port=""; continue; fi
    break
  done

  def_files="${PIMON_FILES:-$(current_files)}"; def_files="${def_files:-$(default_files)}"
  say "${D}The Files page lets anyone who can open PiMon read files under this folder ('off' disables it).${N}"
  while :; do
    ask files "Folder the Files page can browse" "$def_files"
    files="${files%/}"; files="${files:-/}"
    if [ "$files" = off ] || { [[ "$files" =~ ^/[^[:space:]]*$ ]] && [ -d "$files" ]; }; then break; fi
    warn "use an existing absolute folder without spaces, or 'off'"
    [ "${PIMON_YES:-}" = 1 ] && exit 1
  done

  local olduser=""
  [ -f "$STATE/config.json" ] && olduser="$(sed -n 's/.*"admin_user": *"\([^"]*\)".*/\1/p' "$STATE/config.json" || true)"
  if [ -n "$olduser" ] && [ -z "${PIMON_PASS:-}" ]; then
    say "Login for Tailscale access is currently ${B}$olduser${N}."
    confirm "Keep it?" Y && setlogin=0
  fi
  if [ "$setlogin" = 1 ]; then
    say "${D}Devices on your LAN need no login. Access over Tailscale requires this login.${N}"
    ask user "Admin username" "${PIMON_USER:-${olduser:-admin}}"
    [[ "$user" =~ ^[A-Za-z0-9._@-]{1,64}$ ]] || die "invalid username"
    if [ -n "${PIMON_PASS:-}" ]; then pass="$PIMON_PASS"; else ask_secret pass "Admin password:"; fi
  fi

  say ""
  if [ "$mode" = reconfigure ] && [ -x "$BIN" ]; then cp "$BIN" "$TMP/pimon"; else get_binary; fi

  info "Installing"
  local was_active=0
  systemctl is-active --quiet pimon 2>/dev/null && was_active=1
  install -d -m 0700 "$STATE"
  install -m 0755 "$TMP/pimon" "$BIN"
  ok "$BIN ($("$BIN" -h 2>&1 | head -n1 | sed 's/ - .*//'))"
  if [ "$setlogin" = 1 ]; then
    printf '%s\n' "$pass" | "$BIN" passwd -state "$STATE" "$user" >/dev/null 2>&1 || die "could not save the login"
    ok "Login saved for $user"
  fi
  unset pass PIMON_PASS
  write_unit "$port" "$files"
  systemctl daemon-reload
  systemctl enable --quiet pimon
  if [ "$was_active" = 1 ]; then systemctl restart pimon; else systemctl start pimon; fi
  ok "systemd service pimon enabled and started"

  if wait_ready "$port"; then
    print_urls "$port"
  else
    systemctl --no-pager status pimon | tail -n 15 || true
    die "PiMon did not come up on port $port"
  fi
}

do_uninstall() {
  confirm "Remove PiMon?" N || exit 0
  systemctl disable --now pimon 2>/dev/null || true
  rm -f "$UNIT" "$BIN"
  systemctl daemon-reload
  ok "Service and binary removed"
  if [ -d "$STATE" ] && confirm "Also delete settings and login in $STATE?" N; then
    rm -rf "$STATE"; ok "Removed $STATE"
  fi
}

# ---------------------------------------------------------------- main
say ""
say "${B}PiMon${N} ${D}· lightweight home-server monitor${N}"
say ""

if [ "${1:-}" = "--uninstall" ] || [ "${1:-}" = "uninstall" ]; then
  do_uninstall; exit 0
fi

if [ -x "$BIN" ] || [ -f "$UNIT" ]; then
  say "PiMon is already installed $D($("$BIN" -h 2>&1 | head -n1 | sed 's/ - .*//' || true))$N."
  say "  1) Update / reinstall"
  say "  2) Change port or login"
  say "  3) Uninstall"
  say "  4) Quit"
  choice=1; ask choice "Choose" 1
  case "$choice" in
    1) do_install update ;;
    2) do_install reconfigure ;;
    3) do_uninstall ;;
    *) exit 0 ;;
  esac
else
  say "This will install PiMon as a systemd service ($BIN, state in $STATE)."
  confirm "Continue?" Y || exit 0
  do_install install
fi
