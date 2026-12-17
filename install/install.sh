#!/bin/sh
# Batiyao AI Engine installer for Linux and macOS:
#
#   curl -fsSL https://batiyao.com/engine/install.sh | sh
#   curl -fsSL https://batiyao.com/engine/install.sh | sh -s -- http://127.0.0.1:9100/mcp
#   curl -fsSL https://batiyao.com/engine/install.sh | sh -s -- -- python3 my_server.py
#
# Downloads the latest release, checks its checksum and that Batiyao signed it, gives this machine
# its Batiyao identity (you approve it in your browser), enrols the tools of
# your MCP server if you name one (checked against Batiyao's published spec),
# and runs the engine in the background. See
# https://developer.batiyao.com/ai-engine for the MCP interface.
set -eu

REPO="batiyao-app/AI-Engine"
BASE="https://github.com/$REPO/releases/latest/download"

say() { printf '%s\n' "$*"; }
fail() { printf 'Batiyao AI Engine: %s\n' "$*" >&2; exit 1; }

os=$(uname -s | tr '[:upper:]' '[:lower:]')
case "$os" in linux|darwin) ;; *) fail "this installer is for Linux and macOS; on Windows use: irm https://batiyao.com/engine/install.ps1 | iex" ;; esac
case "$(uname -m)" in
  x86_64|amd64) arch=amd64 ;;
  aarch64|arm64) arch=arm64 ;;
  *) fail "unsupported processor $(uname -m)" ;;
esac
command -v curl >/dev/null 2>&1 || fail "curl is needed"

bin="batiyao-engine-$os-$arch"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
say "Downloading $bin..."
curl -fsSL -o "$tmp/$bin" "$BASE/$bin"
curl -fsSL -o "$tmp/SHA256SUMS" "$BASE/SHA256SUMS"
want=$(grep " $bin\$" "$tmp/SHA256SUMS" | awk '{print $1}')
[ -n "$want" ] || fail "no checksum for $bin in the release"
if command -v sha256sum >/dev/null 2>&1; then got=$(sha256sum "$tmp/$bin" | awk '{print $1}'); else got=$(shasum -a 256 "$tmp/$bin" | awk '{print $1}'); fi
[ "$got" = "$want" ] || fail "checksum does not match; not installing"
# Only builds Batiyao signed: its list holds every build whose release
# signature verified against Batiyao's release key.
signed=$(curl -fsSL https://api.batiyao.com/api/v1/engine/releases) || fail "couldn't reach Batiyao to check the build; try again in a minute"
printf '%s' "$signed" | grep -q "\"$bin\":\"$got\"" || fail "this build isn't one Batiyao signed; not installing (a new release may not be signed yet: try again later)"

if [ "$(id -u)" = "0" ]; then dest=/usr/local/bin; else dest="$HOME/.local/bin"; mkdir -p "$dest"; fi
install -m 755 "$tmp/$bin" "$dest/batiyao-engine"
engine="$dest/batiyao-engine"
if [ "$os" = "darwin" ]; then home="$HOME/Library/Application Support/batiyao-engine"; else home="${XDG_CONFIG_HOME:-$HOME/.config}/batiyao-engine"; fi
export BATIYAO_ENGINE_HOME="$home"
say "Installed $("$engine" version)"

"$engine" enrol
if [ "$#" -gt 0 ]; then
  "$engine" add "$@" || say "Your MCP server's tools did not all pass; fix them and run: $engine add $*"
fi
if ! "$engine" list 2>/dev/null | grep -q '^  '; then
  say ""
  say "No tools enrolled yet. Add your MCP server, then start the engine:"
  say "  BATIYAO_ENGINE_HOME=\"$home\" $engine add http://127.0.0.1:<port>/mcp      (or: add -- <command>)"
  say "  then run this installer again, or: BATIYAO_ENGINE_HOME=\"$home\" $engine run"
  exit 0
fi

if [ "$os" = "linux" ] && command -v systemctl >/dev/null 2>&1; then
  if [ "$(id -u)" = "0" ]; then unit=/etc/systemd/system/batiyao-engine.service; ctl="systemctl"; want_by=multi-user.target
  else unit="$HOME/.config/systemd/user/batiyao-engine.service"; ctl="systemctl --user"; want_by=default.target; mkdir -p "$(dirname "$unit")"; fi
  cat > "$unit" <<UNIT
[Unit]
Description=Batiyao AI Engine
After=network-online.target
Wants=network-online.target

[Service]
Environment=BATIYAO_ENGINE_HOME=$home
EnvironmentFile=-$home/env
ExecStart=$engine run
Restart=always
RestartSec=5
# A stopping engine finishes the requests it has (up to 20 minutes) first.
TimeoutStopSec=1260

[Install]
WantedBy=$want_by
UNIT
  $ctl daemon-reload
  $ctl enable batiyao-engine
  if $ctl is-active --quiet batiyao-engine; then say "Restarting the engine; it finishes any request it is working on first."; fi
  $ctl restart batiyao-engine
  say "Running in the background (systemd: batiyao-engine)."
  [ "$(id -u)" = "0" ] || say "To keep it running after you log out: loginctl enable-linger $(id -un)"
elif [ "$os" = "darwin" ]; then
  plist="$HOME/Library/LaunchAgents/com.batiyao.engine.plist"
  mkdir -p "$(dirname "$plist")"
  cat > "$plist" <<PLIST
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
  <key>Label</key><string>com.batiyao.engine</string>
  <key>ProgramArguments</key><array><string>$engine</string><string>run</string></array>
  <key>EnvironmentVariables</key><dict><key>BATIYAO_ENGINE_HOME</key><string>$home</string></dict>
  <key>RunAtLoad</key><true/>
  <key>KeepAlive</key><true/>
  <key>ExitTimeOut</key><integer>1260</integer>
</dict></plist>
PLIST
  launchctl unload "$plist" 2>/dev/null || true
  launchctl load "$plist"
  say "Running in the background (launchd: com.batiyao.engine)."
else
  say "Start it with: BATIYAO_ENGINE_HOME=\"$home\" $engine run"
fi
