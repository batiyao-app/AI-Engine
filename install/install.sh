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

# batiyao-engine works in your Terminal right away: in this one through a
# folder already on its PATH where we may write, in new ones through a
# marked line in the shell's startup files (added once).
on_path() { case ":$PATH:" in *":$1:"*) return 0 ;; esac; return 1; }
cmd="$engine"; paste_line=""
if on_path "$dest"; then
  cmd=batiyao-engine
else
  for d in /opt/homebrew/bin /usr/local/bin; do
    if on_path "$d" && [ -d "$d" ] && [ -w "$d" ]; then
      ln -sf "$engine" "$d/batiyao-engine" && cmd=batiyao-engine && break
    fi
  done
  mark="# Batiyao AI Engine"
  add_line() { # file line
    [ -f "$1" ] && grep -qF "$mark" "$1" && return 0
    mkdir -p "$(dirname "$1")" && printf '\n%s %s\n' "$2" "$mark" >> "$1"
  }
  sh_line='export PATH="$HOME/.local/bin:$PATH"'
  case "${SHELL:-}" in */zsh) touch "$HOME/.zshrc" ;; */bash) touch "$HOME/.bashrc" ;; esac
  [ -f "$HOME/.zshrc" ] && add_line "$HOME/.zshrc" "$sh_line"
  [ "$os" = "darwin" ] && [ -f "$HOME/.zprofile" ] && add_line "$HOME/.zprofile" "$sh_line"
  [ -f "$HOME/.bashrc" ] && add_line "$HOME/.bashrc" "$sh_line"
  [ "$os" = "darwin" ] && case "${SHELL:-}" in */bash) touch "$HOME/.bash_profile" ;; esac
  [ -f "$HOME/.bash_profile" ] && add_line "$HOME/.bash_profile" "$sh_line"
  [ -f "$HOME/.profile" ] && add_line "$HOME/.profile" "$sh_line"
  case "${SHELL:-}" in */fish) add_line "$HOME/.config/fish/config.fish" 'fish_add_path $HOME/.local/bin' ;; esac
  [ "$cmd" = batiyao-engine ] || paste_line="$sh_line"
fi

"$engine" enrol
if [ "$#" -gt 0 ]; then
  "$engine" add "$@" || say "Your MCP server's tools did not all pass; fix them and run: $cmd add $*"
fi

# The background service, always: the engine waits for an identity and
# tools, and starts taking calls once they're there.
service_path="$dest:$PATH"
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
Environment="PATH=$service_path"
EnvironmentFile=-$home/env
ExecStart=$engine run
Restart=on-failure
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
  logfile="$HOME/Library/Logs/batiyao-engine.log"
  mkdir -p "$(dirname "$plist")" "$(dirname "$logfile")"
  xml() { printf '%s' "$1" | sed -e 's/&/\&amp;/g' -e 's/</\&lt;/g' -e 's/>/\&gt;/g'; }
  cat > "$plist" <<PLIST
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
  <key>Label</key><string>com.batiyao.engine</string>
  <key>ProgramArguments</key><array><string>$(xml "$engine")</string><string>run</string></array>
  <key>EnvironmentVariables</key><dict>
    <key>BATIYAO_ENGINE_HOME</key><string>$(xml "$home")</string>
    <key>PATH</key><string>$(xml "$service_path")</string>
  </dict>
  <key>RunAtLoad</key><true/>
  <key>KeepAlive</key><dict><key>SuccessfulExit</key><false/></dict>
  <key>ProcessType</key><string>Interactive</string>
  <key>StandardOutPath</key><string>$(xml "$logfile")</string>
  <key>StandardErrorPath</key><string>$(xml "$logfile")</string>
  <key>ExitTimeOut</key><integer>1260</integer>
</dict></plist>
PLIST
  launchctl unload "$plist" 2>/dev/null || true
  launchctl load "$plist"
  say "Running in the background (launchd: com.batiyao.engine; log: ~/Library/Logs/batiyao-engine.log)."
else
  say "Start it with: $cmd run"
fi

say ""
if [ -n "$paste_line" ]; then
  say "To use batiyao-engine in this Terminal now, paste this line (new Terminals have it already):"
  say "  $paste_line"
  say ""
fi
say "Next, connect your ChatGPT plan. First turn on device code sign-in at"
say "https://chatgpt.com/#settings/Security, then run:"
say "  $cmd add chatgpt --account codex --device-code"
say "See what's enrolled with: $cmd list"
