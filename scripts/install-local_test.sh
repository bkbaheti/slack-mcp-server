#!/usr/bin/env bash
# Tests scripts/install-local.sh against a temp dir and a fake launchctl.
# shellcheck disable=SC2030,SC2031
# It never touches the real launchd or ~/Library.
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

fail() { echo "FAIL: $*" >&2; exit 1; }

# Fake launchctl: records calls; "print" succeeds only if $tmp/loaded exists.
# $tmp/linger holds N: after bootout, "print" still succeeds N more times.
# $tmp/failboot: the next bootstrap fails once.
cat >"$tmp/launchctl" <<'FAKE'
#!/usr/bin/env bash
echo "$*" >>"$LAUNCHCTL_LOG"
case "$1" in
  print)
    [ -e "$LAUNCHCTL_STATE" ] && exit 0
    n="$(cat "$LAUNCHCTL_STATE.linger" 2>/dev/null || echo 0)"
    if [ "$n" -gt 0 ]; then echo $((n - 1)) >"$LAUNCHCTL_STATE.linger"; exit 0; fi
    exit 1 ;;
  bootstrap)
    if [ -e "$LAUNCHCTL_STATE.failboot" ]; then rm -f "$LAUNCHCTL_STATE.failboot"; exit 5; fi
    touch "$LAUNCHCTL_STATE" ;;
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

# 4a. dry-run on a fresh machine: nothing written, no key printed even with --show-key
echo '{"workspaces":[{"name":"a","xoxp_token":"xoxp-SECRET"}]}' >"$CONFIG_FILE"
out="$("$script" --dry-run --show-key)"
[ ! -e "$plist" ] || fail "dry-run wrote plist"
[ ! -e "$LOG_DIR" ] || fail "dry-run made log dir"
echo "$out" | grep -q "would be generated" || fail "dry-run --show-key wording"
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

# 4. dry-run on a loaded, unchanged service: touches nothing, shows kickstart, hides key
before="$(cat "$plist")"
: >"$LAUNCHCTL_LOG"
out="$("$script" --dry-run)"
[ "$(cat "$plist")" = "$before" ] || fail "dry-run changed plist"
! grep -qv "^print " "$LAUNCHCTL_LOG" || fail "dry-run mutated launchd: $(cat "$LAUNCHCTL_LOG")"
echo "$out" | grep -q "kickstart -k" || fail "dry-run lacks kickstart for unchanged loaded service"
echo "$out" | grep -q "$key" && fail "dry-run printed key"
out="$("$script" --dry-run --uninstall)"
echo "$out" | grep -q "Would uninstall" || fail "dry-run uninstall wording"
[ -e "$plist" ] || fail "dry-run uninstall removed plist"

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

# 7a. bootout lingers for a few polls, and the first bootstrap fails once
echo 3 >"$LAUNCHCTL_STATE.linger"; touch "$LAUNCHCTL_STATE.failboot"; : >"$LAUNCHCTL_LOG"
BOOTSTRAP_RETRY_DELAY=0 SLACK_MCP_PORT=14001 "$script" >/dev/null
[ "$(grep -c '^bootstrap' "$LAUNCHCTL_LOG")" = 2 ] || fail "bootstrap not retried: $(cat "$LAUNCHCTL_LOG")"
[ -e "$LAUNCHCTL_STATE" ] || fail "service not loaded after retry"

# 7b. bootstrap fails twice: clear error
# every bootstrap fails
cat >"$tmp/launchctl-fail" <<'FAIL'
#!/usr/bin/env bash
[ "$1" = bootstrap ] && exit 5
exec "$LAUNCHCTL_REAL" "$@"
FAIL
chmod +x "$tmp/launchctl-fail"
if LAUNCHCTL_REAL="$tmp/launchctl" LAUNCHCTL="$tmp/launchctl-fail" BOOTSTRAP_RETRY_DELAY=0 SLACK_MCP_PORT=14002 "$script" >/dev/null 2>"$tmp/err"; then
  fail "double bootstrap failure accepted"
fi
grep -q "load it manually" "$tmp/err" || fail "manual-load hint missing"
"$script" >/dev/null  # recover to a loaded state

# 7c. paths with spaces and relative paths
sp="$tmp/with space"; mkdir -p "$sp"
cp "$CONFIG_FILE" "$sp/ws.json"; chmod 600 "$sp/ws.json"
(
  export PREFIX="$sp/bin" LAUNCH_AGENTS_DIR="$sp/agents" LOG_DIR="$sp/logs" CONFIG_FILE="$sp/ws.json"
  rm -f "$LAUNCHCTL_STATE"
  "$script" >/dev/null
  p2="$sp/agents/local.slack-mcp.plist"
  plutil -lint "$p2" >/dev/null || fail "plist with spaces invalid"
  [ "$(/usr/libexec/PlistBuddy -c 'Print :EnvironmentVariables:SLACK_MCP_WORKSPACES_FILE' "$p2")" = "$sp/ws.json" ] || fail "config path with spaces"
  [ -x "$sp/bin/slack-mcp-server" ] || fail "binary missing (spaces)"
)
(
  cd "$tmp"
  export PREFIX="relbin" LAUNCH_AGENTS_DIR="relagents" LOG_DIR="rellogs" CONFIG_FILE="workspaces.json"
  "$script" >/dev/null
  [ -x "$tmp/relbin/slack-mcp-server" ] || fail "relative PREFIX not resolved"
  grep -q "$tmp/workspaces.json" "$tmp/relagents/local.slack-mcp.plist" || fail "relative CONFIG_FILE not absolute"
)

# 8. uninstall
"$script" --uninstall >/dev/null
[ ! -e "$plist" ] || fail "plist remains"
[ -x "$PREFIX/slack-mcp-server" ] || fail "binary removed"
[ -f "$CONFIG_FILE" ] || fail "config removed"

echo "install-local tests passed"
