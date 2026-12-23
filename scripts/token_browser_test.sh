#!/usr/bin/env bash
# Tests scripts/token_browser.sh with a temp HOME and stubbed open, ps, pgrep
# and uname. It never touches the real ~/.config, and does not start Chrome.
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

fail() { echo "FAIL: $*" >&2; exit 1; }

export HOME="$tmp/home" APPLICATIONS_DIR="$tmp/Applications"
export OPEN_LOG="$tmp/open.log" PS_OUT="$tmp/ps.out" FAKE_UNAME=Darwin
mkdir -p "$HOME" "$APPLICATIONS_DIR/Google Chrome.app" "$tmp/bin"
: >"$PS_OUT"

# stubs: open records its arguments, one per line
# shellcheck disable=SC2016 # the stubs expand their variables when they run
{
cat >"$tmp/bin/open" <<'STUB'
#!/bin/sh
printf '%s\n' "$@" >>"$OPEN_LOG"
STUB
printf '#!/bin/sh\ncat "$PS_OUT"\n' >"$tmp/bin/ps"
printf '#!/bin/sh\nexit 1\n' >"$tmp/bin/pgrep"
printf '#!/bin/sh\necho "$FAKE_UNAME"\n' >"$tmp/bin/uname"
}
chmod +x "$tmp/bin/"*
export PATH="$tmp/bin:$PATH"

script="$root/scripts/token_browser.sh"
profile="$HOME/.config/slack-mcp/chrome-profile"
source_manifest="$HOME/Library/Application Support/Google/Chrome/NativeMessagingHosts/com.slack_mcp.tokens.json"
copy="$profile/NativeMessagingHosts/com.slack_mcp.tokens.json"
app="$APPLICATIONS_DIR/Google Chrome.app"
chrome="$app/Contents/MacOS/Google Chrome"
off="--disable-features=DeviceBoundSessions,EnableBoundSessionCredentials"

opened() { # expected arguments of the one open call
  [ -f "$OPEN_LOG" ] && [ "$(cat "$OPEN_LOG")" = "$(printf '%s\n' "$@")" ]
}
refused() { # message, script arguments
  local msg="$1"
  shift
  rm -f "$OPEN_LOG"
  if "$script" "$@" >/dev/null 2>"$tmp/err"; then fail "accepted, wanted: $msg"; fi
  grep -q -- "$msg" "$tmp/err" || fail "wanted '$msg', got: $(cat "$tmp/err")"
  [ ! -e "$OPEN_LOG" ] || fail "open called after refusal: $msg"
}

# 1. a missing manifest is refused
refused "make install-token-helper"
[ ! -e "$profile" ] || fail "profile made after refusal"

mkdir -p "$(dirname "$source_manifest")"
echo '{"name": "one"}' >"$source_manifest"

# 2. dry-run changes nothing
out="$("$script" --dry-run)"
[ ! -e "$HOME/.config" ] && [ ! -e "$OPEN_LOG" ] || fail "dry-run changed something"
echo "$out" | grep -qF "$profile/NativeMessagingHosts" || fail "dry-run lacks the dir"
echo "$out" | grep -qF "$source_manifest" || fail "dry-run lacks the copy"
echo "$out" | grep -qF -- "open -na '$app' --args --user-data-dir=$profile $off --no-first-run --no-default-browser-check chrome://extensions https://app.slack.com" ||
  fail "dry-run lacks the open command: $out"

# 3. a normal run
out="$("$script")"
[ "$(stat -f %Lp "$profile")" = 700 ] || fail "profile mode"
cmp -s "$source_manifest" "$copy" || fail "manifest not copied"
opened -na "$app" --args "--user-data-dir=$profile" "$off" --no-first-run --no-default-browser-check \
  chrome://extensions https://app.slack.com || fail "open arguments: $(cat "$OPEN_LOG")"
[ "$(echo "$out" | wc -l)" -le 4 ] || fail "too many lines"
for want in "sign in" "dbd" "$root/extension" "Save and restart"; do
  echo "$out" | grep -qiF "$want" || fail "next steps lack $want"
done

# 4. the manifest stays current, the mode is restored, custom URLs pass through
echo '{"name": "two"}' >"$source_manifest"
chmod 755 "$profile"
rm "$OPEN_LOG"
"$script" https://example.com/a "https://example.com/b?x=1&y=2" >/dev/null
cmp -s "$source_manifest" "$copy" || fail "manifest not overwritten"
[ "$(stat -f %Lp "$profile")" = 700 ] || fail "profile mode not restored"
opened -na "$app" --args "--user-data-dir=$profile" "$off" --no-first-run --no-default-browser-check \
  https://example.com/a "https://example.com/b?x=1&y=2" || fail "custom URLs"

# 5. a running profile without the flag is refused
for line in "$chrome --user-data-dir=$profile" \
  "$chrome --user-data-dir=$profile --no-first-run" \
  "$chrome --disable-features=Other --user-data-dir=$profile"; do
  echo "$line" >"$PS_OUT"
  refused "Quit"
  refused "Quit" --dry-run
done

# 6. a running profile with the flag only gets the URLs
for flags in "$off" "--disable-features=Other,DeviceBoundSessions"; do
  printf '%s\n' "$chrome --user-data-dir=$profile $flags" \
    "$chrome Helper --type=renderer --user-data-dir=$profile" >"$PS_OUT"
  rm -f "$OPEN_LOG"
  "$script" >/dev/null
  opened -na "$app" --args "--user-data-dir=$profile" chrome://extensions https://app.slack.com ||
    fail "running with the flag: $(cat "$OPEN_LOG")"
done

# 7. other processes do not count as this profile
printf '%s\n' "$chrome" "$chrome --user-data-dir=$profile-2" "grep -- --user-data-dir=$profile" >"$PS_OUT"
rm -f "$OPEN_LOG"
"$script" >/dev/null
grep -qxF -- "$off" "$OPEN_LOG" || fail "another process was taken for this profile"
: >"$PS_OUT"

# 8. Chrome in ~/Applications, and no Chrome
mv "$app" "$tmp/away.app"
mkdir -p "$HOME/Applications/Google Chrome.app"
rm -f "$OPEN_LOG"
"$script" >/dev/null
grep -qxF "$HOME/Applications/Google Chrome.app" "$OPEN_LOG" || fail "the Applications folder in HOME not used"
rmdir "$HOME/Applications/Google Chrome.app"
refused "Google Chrome not found"
mv "$tmp/away.app" "$app"

# 9. other systems are refused
FAKE_UNAME=Linux refused "only supports macOS"

# 10. arguments
refused "unknown argument" --bogus
rm -f "$OPEN_LOG"
"$script" --help | grep -q "Usage:" || fail "help"
[ ! -e "$OPEN_LOG" ] || fail "help opened"

echo "token-browser tests passed"
