#!/usr/bin/env bash
# Install the native messaging host for the "Slack MCP tokens" Chrome extension
# (macOS only).
#
# Usage: scripts/install_token_helper.sh [--dry-run] [--uninstall]
#
# Environment overrides:
#   NATIVE_MESSAGING_DIR  where Chrome looks for host manifests
#                         (default: ~/Library/Application Support/Google/Chrome/NativeMessagingHosts)
#   PYTHON3               the python3 the helper runs with (3.10 or later)
set -euo pipefail

# The ID that follows from "key" in extension/manifest.json.
EXTENSION_ID="fddjhcnpofjbifacgbbhjmjpgnobpmci"
HOST_NAME="com.slack_mcp.tokens"
NM_DIR="${NATIVE_MESSAGING_DIR:-$HOME/Library/Application Support/Google/Chrome/NativeMessagingHosts}"
MANIFEST="$NM_DIR/$HOST_NAME.json"
CONFIG_DIR="$HOME/.config/slack-mcp"
WRAPPER="$CONFIG_DIR/token-host"

die() { echo "error: $*" >&2; exit 1; }
usage() { sed -n '2,11p' "${BASH_SOURCE[0]}" | sed 's/^# \{0,1\}//'; }

DRY_RUN=0
UNINSTALL=0
while [ $# -gt 0 ]; do
  case "$1" in
    --dry-run) DRY_RUN=1 ;;
    --uninstall) UNINSTALL=1 ;;
    -h | --help) usage; exit 0 ;;
    *) usage >&2; die "unknown argument: $1" ;;
  esac
  shift
done

[ "$(uname -s)" = "Darwin" ] || die "install-token-helper only supports macOS"

if [ "$UNINSTALL" = 1 ]; then
  for f in "$MANIFEST" "$WRAPPER"; do
    if [ "$DRY_RUN" = 1 ]; then
      echo "[dry-run] rm -f $f"
    else
      rm -f "$f"
    fi
  done
  verb="Removed"
  [ "$DRY_RUN" = 1 ] && verb="Would remove"
  echo "$verb the token helper. Remove the extension in chrome://extensions too."
  exit 0
fi

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
host="$root/scripts/token_host.py"
[ -f "$host" ] || die "$host not found"

# Chrome starts the helper with a minimal PATH, so the wrapper needs the full
# path of a new enough python3.
find_python() {
  local c candidates
  if [ -n "${PYTHON3:-}" ]; then
    candidates=("$PYTHON3")
  else
    candidates=(/opt/homebrew/bin/python3 "$(command -v python3 || true)")
  fi
  for c in "${candidates[@]}"; do
    [ -n "$c" ] && [ -x "$c" ] || continue
    "$c" -c 'import sys; sys.exit(0 if sys.version_info >= (3, 10) else 1)' 2>/dev/null || continue
    case "$c" in
      /*) printf '%s' "$c" ;;
      *) printf '%s' "$PWD/$c" ;;
    esac
    return 0
  done
  return 1
}
python="$(find_python)" || die "python3 3.10 or later not found (brew install python)"

# quote a string for /bin/sh
sq() { printf "'%s'" "$(printf '%s' "$1" | sed "s/'/'\\\\''/g")"; }

wrapper_text() {
  printf '#!/bin/sh\n# Written by scripts/install_token_helper.sh\nexec %s -I %s "$@"\n' \
    "$(sq "$python")" "$(sq "$host")"
}

manifest_text() {
  "$python" -I -c '
import json, sys
name, path, ext = sys.argv[1:]
print(json.dumps({
    "name": name,
    "description": "Saves Slack browser tokens for the local Slack MCP server",
    "path": path,
    "type": "stdio",
    "allowed_origins": [f"chrome-extension://{ext}/"],
}, indent=2))
' "$HOST_NAME" "$WRAPPER" "$EXTENSION_ID"
}

if [ "$DRY_RUN" = 1 ]; then
  echo "[dry-run] would write $WRAPPER (mode 0700):"
  wrapper_text
  echo "[dry-run] would write $MANIFEST:"
  manifest_text
else
  mkdir -p "$CONFIG_DIR" "$NM_DIR"
  chmod 700 "$CONFIG_DIR"
  wrapper_text >"$WRAPPER"
  chmod 700 "$WRAPPER"
  manifest_text >"$MANIFEST"
  chmod 644 "$MANIFEST"
  echo "Installed the token helper ($MANIFEST)."
fi

cat <<STEPS

To load the extension in Chrome (once):
  1. Open chrome://extensions
  2. Turn on Developer mode (top right).
  3. Click "Load unpacked" and select $root/extension
STEPS
