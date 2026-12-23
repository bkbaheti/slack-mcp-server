#!/usr/bin/env bash
# Start a separate Chrome profile whose Slack sign-ins the server can use: it
# has device-bound sessions turned off (macOS only).
#
# Usage: scripts/token_browser.sh [--dry-run] [--help] [URL...]
#
# Without URLs it opens chrome://extensions and https://app.slack.com.
#
# Environment overrides:
#   APPLICATIONS_DIR  where to look for Google Chrome.app first
#                     (default: /Applications, then ~/Applications)
set -euo pipefail

PROFILE="$HOME/.config/slack-mcp/chrome-profile"
MANIFEST_NAME="com.slack_mcp.tokens.json"
SOURCE="$HOME/Library/Application Support/Google/Chrome/NativeMessagingHosts/$MANIFEST_NAME"
HOSTS_DIR="$PROFILE/NativeMessagingHosts"

die() { echo "error: $*" >&2; exit 1; }
usage() { sed -n '2,11p' "${BASH_SOURCE[0]}" | sed 's/^# \{0,1\}//'; }

DRY_RUN=0
urls=()
while [ $# -gt 0 ]; do
  case "$1" in
    --dry-run) DRY_RUN=1 ;;
    -h | --help) usage; exit 0 ;;
    -*) usage >&2; die "unknown argument: $1" ;;
    *) urls+=("$1") ;;
  esac
  shift
done
[ ${#urls[@]} -gt 0 ] || urls=(chrome://extensions https://app.slack.com)

[ "$(uname -s)" = "Darwin" ] || die "token-browser only supports macOS"
[ -f "$SOURCE" ] || die "$SOURCE not found. Run 'make install-token-helper' first."

app=""
for dir in "${APPLICATIONS_DIR:-/Applications}" "$HOME/Applications"; do
  if [ -d "$dir/Google Chrome.app" ]; then
    app="$dir/Google Chrome.app"
    break
  fi
done
[ -n "$app" ] || die "Google Chrome not found in /Applications or ~/Applications"

# Is this profile open already, and was it started with the feature off? Only
# the main browser process counts: helper processes have --type=.
running=0
procs="$(ps -axww -o command=)" || die "could not list the running processes"
off_re='--disable-features=([^ ]*,)?DeviceBoundSessions(,| |$)'
while IFS= read -r line; do
  case "$line " in
    *" --type="*) continue ;;
    *"/Contents/MacOS/Google Chrome "*) ;;
    *) continue ;;
  esac
  [[ "$line " == *" --user-data-dir=$PROFILE "* ]] || continue
  [[ $line =~ $off_re ]] ||
    die "this profile is already open with device-bound sessions on. Quit that Chrome window first (all windows of this profile), then run this again: Chrome ignores new flags while the profile is open."
  running=1
done <<<"$procs"

cmd=(open -na "$app" --args "--user-data-dir=$PROFILE")
if [ "$running" = 0 ]; then
  cmd+=("--disable-features=DeviceBoundSessions,EnableBoundSessionCredentials"
    --no-first-run --no-default-browser-check)
fi
cmd+=("${urls[@]}")

# show an argument as it would be typed in a shell
show() {
  case "$1" in
    *[!A-Za-z0-9_./:=,-]*) printf " '%s'" "$(printf '%s' "$1" | sed "s/'/'\\\\''/g")" ;;
    *) printf ' %s' "$1" ;;
  esac
}

if [ "$DRY_RUN" = 1 ]; then
  echo "[dry-run] would create $HOSTS_DIR and set mode 700 on $PROFILE"
  echo "[dry-run] would copy $SOURCE to $HOSTS_DIR/"
  printf '[dry-run] would run:'
  for a in "${cmd[@]}"; do show "$a"; done
  echo
  exit 0
fi

mkdir -p "$HOSTS_DIR"
chmod 700 "$PROFILE"
cp -f "$SOURCE" "$HOSTS_DIR/$MANIFEST_NAME"
"${cmd[@]}"

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cat <<STEPS
1. In the new window, sign in to each Slack workspace.
2. Check there is no dbd cookie (DevTools > Application > Cookies, .slack.com).
3. Once: chrome://extensions, Developer mode, Load unpacked, $root/extension
4. Press "Save and restart" in the extension.
STEPS
