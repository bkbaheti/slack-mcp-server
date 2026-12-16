#!/usr/bin/env bash
# Tests scripts/install-local.sh against a temp dir and a fake launchctl.
# It never touches the real launchd or ~/Library.
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

fail() { echo "FAIL: $*" >&2; exit 1; }

# Fake launchctl: records calls; "print" succeeds only if $tmp/loaded exists.
cat >"$tmp/launchctl" <<'FAKE'
#!/usr/bin/env bash
echo "$*" >>"$LAUNCHCTL_LOG"
case "$1" in
  print) [ -e "$LAUNCHCTL_STATE" ] ;;
  bootstrap) touch "$LAUNCHCTL_STATE" ;;
  bootout) rm -f "$LAUNCHCTL_STATE" ;;
esac
FAKE
chmod +x "$tmp/launchctl"

export LAUNCHCTL="$tmp/launchctl" LAUNCHCTL_LOG="$tmp/calls.log" LAUNCHCTL_STATE="$tmp/loaded"
export PREFIX="$tmp/bin" LAUNCH_AGENTS_DIR="$tmp/agents" LOG_DIR="$tmp/logs" CONFIG_FILE="$tmp/workspaces.json"
export SLACK_MCP_ADD_MESSAGE_TOOL=true
: >"$LAUNCHCTL_LOG"
script="$root/scripts/install-local.sh"
plist="$LAUNCH_AGENTS_DIR/local.slack-mcp.plist"

# 1. missing config fails
if "$script" --dry-run >/dev/null 2>"$tmp/err"; then fail "missing config accepted"; fi
grep -q "not found" "$tmp/err" || fail "missing config message"

# 2. wrong mode fails
echo '{"workspaces":[{"name":"a","xoxp_token":"xoxp-SECRET"}]}' >"$CONFIG_FILE"
chmod 644 "$CONFIG_FILE"
if "$script" --dry-run >/dev/null 2>"$tmp/err"; then fail "mode 644 accepted"; fi
grep -q "chmod 600" "$tmp/err" || fail "mode message"

# 3. empty workspaces fails
echo '{"workspaces":[]}' >"$CONFIG_FILE"; chmod 600 "$CONFIG_FILE"
if "$script" --dry-run >/dev/null 2>&1; then fail "empty workspaces accepted"; fi
echo 'not json' >"$CONFIG_FILE"
if "$script" --dry-run >/dev/null 2>&1; then fail "bad json accepted"; fi

# 4. dry-run touches nothing and hides the key
echo '{"workspaces":[{"name":"a","xoxp_token":"xoxp-SECRET"}]}' >"$CONFIG_FILE"
out="$("$script" --dry-run)"
[ ! -e "$plist" ] || fail "dry-run wrote plist"
[ ! -e "$LOG_DIR" ] || fail "dry-run made log dir"
! grep -qv "^print " "$LAUNCHCTL_LOG" || fail "dry-run mutated launchd: $(cat "$LAUNCHCTL_LOG")"
echo "$out" | grep -q "SLACK_MCP_ADD_MESSAGE_TOOL" || fail "passthrough missing in dry-run"
echo "$out" | grep -q "xoxp-SECRET" && fail "token printed"
echo "$out" | grep -q "bootstrap" || fail "dry-run lacks bootstrap"

# 5. real install: plist 0600, dirs, bootstrap, plutil valid
"$script" >"$tmp/out"
[ "$(stat -f %Lp "$plist")" = 600 ] || fail "plist mode"
[ "$(stat -f %Lp "$LOG_DIR")" = 700 ] || fail "log dir mode"
[ "$(stat -f %Lp "$LOG_DIR/server.log")" = 600 ] || fail "log file mode"
[ -x "$PREFIX/slack-mcp-server" ] || fail "binary missing"
plutil -lint "$plist" >/dev/null || fail "plist invalid"
key="$(/usr/libexec/PlistBuddy -c 'Print :EnvironmentVariables:SLACK_MCP_API_KEY' "$plist")"
[ -n "$key" ] || fail "no key"
grep -q "$key" "$tmp/out" && fail "key printed without --show-key"
grep -q "bootstrap" "$LAUNCHCTL_LOG" || fail "no bootstrap"
/usr/libexec/PlistBuddy -c 'Print :EnvironmentVariables:SLACK_MCP_ADD_MESSAGE_TOOL' "$plist" | grep -q true || fail "passthrough"

# 6. rerun unchanged: key reused, kickstart
: >"$LAUNCHCTL_LOG"
"$script" --show-key >"$tmp/out"
key2="$(/usr/libexec/PlistBuddy -c 'Print :EnvironmentVariables:SLACK_MCP_API_KEY' "$plist")"
[ "$key" = "$key2" ] || fail "key not reused"
grep -q "$key" "$tmp/out" || fail "--show-key did not show key"
grep -q "kickstart -k" "$LAUNCHCTL_LOG" || fail "no kickstart: $(cat "$LAUNCHCTL_LOG")"

# 7. changed plist while loaded: bootout + bootstrap
: >"$LAUNCHCTL_LOG"
SLACK_MCP_PORT=14000 "$script" >/dev/null
grep -q bootout "$LAUNCHCTL_LOG" || fail "no bootout on change"
grep -q bootstrap "$LAUNCHCTL_LOG" || fail "no bootstrap on change"

# 8. uninstall
"$script" --uninstall >/dev/null
[ ! -e "$plist" ] || fail "plist remains"
[ -x "$PREFIX/slack-mcp-server" ] || fail "binary removed"
[ -f "$CONFIG_FILE" ] || fail "config removed"

echo "install-local tests passed"
