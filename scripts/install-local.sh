#!/usr/bin/env bash
# Build slack-mcp-server and run it as a per-user launchd service (macOS only).
#
# Usage: scripts/install-local.sh [--show-key] [--dry-run] [--uninstall] [--unset NAME]...
#
# Settings: every variable in PASSTHROUGH below is written to the plist when it
# is set in your shell. When it is not set, the value in the existing plist is
# kept, so a rerun never drops a setting. To remove a kept value, rerun with
# --unset NAME (repeat it for several names).
#
# Environment overrides:
#   PREFIX             install dir for the binary   (default: $HOME/.local/bin)
#   CONFIG_FILE        workspaces JSON file         (default: $HOME/.config/slack-mcp/workspaces.json)
#   LAUNCH_AGENTS_DIR  where the plist goes         (default: $HOME/Library/LaunchAgents)
#   LOG_DIR            log folder                   (default: $HOME/Library/Logs/slack-mcp)
#   SLACK_MCP_PORT     listen port                  (default: 13080)
#   LAUNCHCTL          launchctl command to use     (default: launchctl)
set -euo pipefail

LABEL="local.slack-mcp"
PREFIX="${PREFIX:-$HOME/.local/bin}"
CONFIG_FILE="${CONFIG_FILE:-$HOME/.config/slack-mcp/workspaces.json}"
LAUNCH_AGENTS_DIR="${LAUNCH_AGENTS_DIR:-$HOME/Library/LaunchAgents}"
LOG_DIR="${LOG_DIR:-$HOME/Library/Logs/slack-mcp}"
PORT="${SLACK_MCP_PORT:-13080}"
LAUNCHCTL="${LAUNCHCTL:-launchctl}"

# Resolve to absolute paths before the script changes directory.
for _v in PREFIX CONFIG_FILE LAUNCH_AGENTS_DIR LOG_DIR; do
  case "${!_v}" in
    /*) ;;
    *) printf -v "$_v" '%s' "$PWD/${!_v}" ;;
  esac
done
BINARY_NAME="slack-mcp-server"
BIN="$PREFIX/$BINARY_NAME"
PLIST="$LAUNCH_AGENTS_DIR/$LABEL.plist"
LOG_FILE="$LOG_DIR/server.log"
DOMAIN="gui/$(id -u)"

SHOW_KEY=0
DRY_RUN=0
UNINSTALL=0
UNSET_NAMES=" "

# Variables that go from your shell into the service. A variable that is not
# set in the shell keeps its value from the existing plist.
PASSTHROUGH=(
  SLACK_MCP_ADD_MESSAGE_TOOL SLACK_MCP_ATTACHMENT_TOOL SLACK_MCP_FILES_UPLOAD_TOOL
  SLACK_MCP_DELETE_MESSAGE_TOOL SLACK_MCP_DRAFTS_TOOL SLACK_MCP_ADD_MESSAGE_MARK
  SLACK_MCP_ADD_MESSAGE_UNFURLING SLACK_MCP_REACTION_TOOL SLACK_MCP_MARK_TOOL
  SLACK_MCP_ENABLED_TOOLS SLACK_MCP_FILES_UPLOAD_DENY_EXTENSIONS
  SLACK_MCP_FILES_UPLOAD_MAX_BYTES SLACK_MCP_APPROVALS_FILE SLACK_MCP_LOG_LEVEL
  SLACK_MCP_CACHE_TTL SLACK_MCP_USER_AGENT SLACK_MCP_CUSTOM_TLS
)

is_passthrough() {
  local v
  for v in "${PASSTHROUGH[@]}"; do
    [ "$v" = "$1" ] && return 0
  done
  return 1
}

die() { echo "error: $*" >&2; exit 1; }

usage() {
  sed -n '2,18p' "${BASH_SOURCE[0]}" | sed 's/^# \{0,1\}//'
}

add_unset() {
  [ -n "$1" ] || die "--unset needs a variable name"
  is_passthrough "$1" || die "--unset: $1 is not a setting this script keeps (${PASSTHROUGH[*]})"
  UNSET_NAMES="$UNSET_NAMES$1 "
}

while [ $# -gt 0 ]; do
  case "$1" in
    --show-key) SHOW_KEY=1 ;;
    --dry-run) DRY_RUN=1 ;;
    --uninstall) UNINSTALL=1 ;;
    --unset)
      [ $# -ge 2 ] || die "--unset needs a variable name"
      shift
      add_unset "$1"
      ;;
    --unset=*) add_unset "${1#--unset=}" ;;
    -h | --help) usage; exit 0 ;;
    *) usage >&2; die "unknown argument: $1" ;;
  esac
  shift
done

[ "$(uname -s)" = "Darwin" ] || die "install-local only supports macOS (launchd)"

# run executes a command, or only prints it with --dry-run.
run() {
  if [ "$DRY_RUN" = 1 ]; then
    echo "[dry-run] $*"
  else
    "$@"
  fi
}

is_loaded() {
  "$LAUNCHCTL" print "$DOMAIN/$LABEL" >/dev/null 2>&1
}

xml_escape() {
  local s="$1"
  s="${s//&/&amp;}"
  s="${s//</&lt;}"
  s="${s//>/&gt;}"
  printf '%s' "$s"
}

if [ "$UNINSTALL" = 1 ]; then
  if is_loaded; then
    run "$LAUNCHCTL" bootout "$DOMAIN/$LABEL"
  else
    echo "service $LABEL is not loaded"
  fi
  if [ -e "$PLIST" ]; then
    run rm -f "$PLIST"
  fi
  verb="Uninstalled"
  [ "$DRY_RUN" = 1 ] && verb="Would uninstall"
  echo "$verb $LABEL. The binary ($BIN) and $CONFIG_FILE were left in place."
  exit 0
fi

# --- validate the workspaces file -------------------------------------------
print_format() {
  cat >&2 <<'FMT'

Expected format (save it with mode 0600: chmod 600 <file>):
{
  "default_workspace": "pro",
  "workspaces": [
    { "name": "hw",  "xoxc_token": "xoxc-...", "xoxd_token": "xoxd-..." },
    { "name": "pro", "xoxp_token": "xoxp-..." }
  ]
}
FMT
}

if [ ! -f "$CONFIG_FILE" ]; then
  echo "error: workspaces file not found: $CONFIG_FILE" >&2
  print_format
  exit 1
fi
mode="$(stat -f '%Lp' "$CONFIG_FILE")"
if [ "$mode" != "600" ] && [ "$mode" != "400" ]; then
  echo "error: $CONFIG_FILE has mode $mode; it holds tokens, run: chmod 600 $CONFIG_FILE" >&2
  exit 1
fi
count="$(plutil -extract workspaces raw -o - "$CONFIG_FILE" 2>/dev/null || true)"
case "$count" in
  '' | *[!0-9]*)
    echo "error: $CONFIG_FILE is not valid JSON with a \"workspaces\" array" >&2
    print_format
    exit 1
    ;;
esac
if [ "$count" -lt 1 ]; then
  echo "error: \"workspaces\" in $CONFIG_FILE is empty" >&2
  print_format
  exit 1
fi

# --- API key ----------------------------------------------------------------
API_KEY=""
KEY_NEW=0
if [ -f "$PLIST" ]; then
  API_KEY="$(/usr/libexec/PlistBuddy -c 'Print :EnvironmentVariables:SLACK_MCP_API_KEY' "$PLIST" 2>/dev/null || true)"
fi
if [ -z "$API_KEY" ]; then
  API_KEY="$(openssl rand -base64 32 | tr '+/' '-_' | tr -d '=\n')"
  KEY_NEW=1
fi

# --- build ------------------------------------------------------------------
# Same ldflags as `make build`, without its clean/tidy/format steps.
build() {
  local pkg commit version when flags
  pkg="$(go list -m)"
  commit="$(git rev-parse HEAD)"
  version="$(git describe --tags --always --dirty)"
  when="$(date -u '+%Y-%m-%dT%H:%M:%SZ')"
  flags="-s -w"
  flags+=" -X '$pkg/pkg/version.CommitHash=$commit'"
  flags+=" -X '$pkg/pkg/version.Version=$version'"
  flags+=" -X '$pkg/pkg/version.BuildTime=$when'"
  flags+=" -X '$pkg/pkg/version.BinaryName=$BINARY_NAME'"
  mkdir -p "$PREFIX"
  go build -ldflags "$flags" -o "$BIN" ./cmd/slack-mcp-server
}

cd "$(dirname "${BASH_SOURCE[0]}")/.."
if [ "$DRY_RUN" = 1 ]; then
  echo "[dry-run] go build -ldflags <same as make build> -o $BIN ./cmd/slack-mcp-server"
else
  build
fi

# --- plist ------------------------------------------------------------------
env_entry() { # name value
  printf '    <key>%s</key>\n    <string>%s</string>\n' "$1" "$(xml_escape "$2")"
}

# passthrough_value prints the value of a setting: from the shell when set
# there, else the one in the existing plist, unless it was named in --unset.
passthrough_value() { # name
  if [ -n "${!1:-}" ]; then
    printf '%s' "${!1}"
  elif [ -f "$PLIST" ] && [[ "$UNSET_NAMES" != *" $1 "* ]]; then
    /usr/libexec/PlistBuddy -c "Print :EnvironmentVariables:$1" "$PLIST" 2>/dev/null || true
  fi
}

render_plist() { # api-key-to-embed
  cat <<PLIST_HEAD
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key>
  <string>$LABEL</string>
  <key>ProgramArguments</key>
  <array>
    <string>$(xml_escape "$BIN")</string>
    <string>--transport</string>
    <string>http</string>
  </array>
  <key>EnvironmentVariables</key>
  <dict>
$(env_entry SLACK_MCP_WORKSPACES_FILE "$CONFIG_FILE")
$(env_entry SLACK_MCP_HOST 127.0.0.1)
$(env_entry SLACK_MCP_PORT "$PORT")
$(env_entry SLACK_MCP_API_KEY "$1")
PLIST_HEAD
  local v val
  for v in "${PASSTHROUGH[@]}"; do
    val="$(passthrough_value "$v")"
    if [ -n "$val" ]; then
      env_entry "$v" "$val"
    fi
  done
  cat <<PLIST_TAIL
  </dict>
  <key>RunAtLoad</key>
  <true/>
  <key>KeepAlive</key>
  <true/>
  <key>StandardOutPath</key>
  <string>$(xml_escape "$LOG_FILE")</string>
  <key>StandardErrorPath</key>
  <string>$(xml_escape "$LOG_FILE")</string>
</dict>
</plist>
PLIST_TAIL
}

CHANGED=1
if [ "$DRY_RUN" = 1 ]; then
  echo "[dry-run] would write $PLIST (mode 0600) with this content (API key hidden):"
  render_plist "<hidden>"
  if [ "$KEY_NEW" = 0 ] && [ -f "$PLIST" ] && [ "$(render_plist "$API_KEY")" = "$(cat "$PLIST")" ]; then
    CHANGED=0
  fi
  echo "[dry-run] would create $LOG_DIR (mode 0700) and $LOG_FILE (mode 0600)"
else
  (umask 077; mkdir -p "$LOG_DIR" "$LAUNCH_AGENTS_DIR")
  chmod 700 "$LOG_DIR"
  (umask 077; : >>"$LOG_FILE")
  chmod 600 "$LOG_FILE"
  new="$(mktemp "$LAUNCH_AGENTS_DIR/.$LABEL.XXXXXX")"
  chmod 600 "$new"
  render_plist "$API_KEY" >"$new"
  if [ -f "$PLIST" ] && cmp -s "$new" "$PLIST"; then
    CHANGED=0
    rm -f "$new"
  else
    mv "$new" "$PLIST"
  fi
  chmod 600 "$PLIST"
fi

# bootout can return before launchd has dropped the job, and an immediate
# bootstrap then fails with "Input/output error". Wait, then retry once.
bootstrap_with_retry() {
  if [ "$DRY_RUN" = 1 ]; then
    echo "[dry-run] $LAUNCHCTL bootstrap $DOMAIN $PLIST"
    return 0
  fi
  if "$LAUNCHCTL" bootstrap "$DOMAIN" "$PLIST"; then
    return 0
  fi
  sleep "${BOOTSTRAP_RETRY_DELAY:-2}"
  if "$LAUNCHCTL" bootstrap "$DOMAIN" "$PLIST"; then
    return 0
  fi
  die "launchctl bootstrap failed twice. The new plist is written; load it manually with: launchctl bootstrap $DOMAIN $PLIST"
}

reload() {
  run "$LAUNCHCTL" bootout "$DOMAIN/$LABEL"
  if [ "$DRY_RUN" != 1 ]; then
    local i
    for ((i = 0; i < ${BOOTOUT_POLLS:-100}; i++)); do
      is_loaded || break
      sleep 0.1
    done
    if is_loaded; then
      die "service $LABEL is still loaded after bootout; run: launchctl bootout $DOMAIN/$LABEL, then rerun"
    fi
  fi
  bootstrap_with_retry
}

# --- (re)start --------------------------------------------------------------
if is_loaded; then
  if [ "$CHANGED" = 1 ]; then
    # kickstart alone does not reload the plist environment.
    reload
  else
    run "$LAUNCHCTL" kickstart -k "$DOMAIN/$LABEL"
  fi
else
  bootstrap_with_retry
fi

# --- how to connect ---------------------------------------------------------
echo
echo "Installed $LABEL (binary: $BIN, logs: $LOG_FILE)."
echo "Claude Code config entry (mcpServers):"
if [ "$SHOW_KEY" = 1 ] && [ "$DRY_RUN" = 1 ] && [ "$KEY_NEW" = 1 ]; then
  shown="<would be generated on install>"
elif [ "$SHOW_KEY" = 1 ]; then
  shown="$API_KEY"
else
  shown="<API key>"
fi
cat <<ENTRY
  "slack": {
    "type": "http",
    "url": "http://127.0.0.1:$PORT/mcp",
    "headers": { "Authorization": "Bearer $shown" }
  }
ENTRY
if [ "$SHOW_KEY" != 1 ]; then
  echo "The API key is the SLACK_MCP_API_KEY value in $PLIST (mode 0600); rerun with --show-key to print it."
fi
