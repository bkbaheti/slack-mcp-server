#!/usr/bin/env bash
# Tests scripts/install_token_helper.sh with a temp HOME and a temp host dir.
# It never touches the real ~/Library or ~/.config, and does not open Chrome.
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

fail() { echo "FAIL: $*" >&2; exit 1; }

export HOME="$tmp/home" NATIVE_MESSAGING_DIR="$tmp/Application Support/NativeMessagingHosts"
unset PYTHON3
mkdir -p "$HOME"
script="$root/scripts/install_token_helper.sh"
manifest="$NATIVE_MESSAGING_DIR/com.slack_mcp.tokens.json"
wrapper="$HOME/.config/slack-mcp/token-host"
json() { python3 -I -c 'import json,sys; print(json.load(open(sys.argv[1]))'"$2"')' "$1"; }

# 1. the installer's ID is the one Chrome derives from the manifest key
id="$(sed -n 's/^EXTENSION_ID="\(.*\)"$/\1/p' "$script")"
want="$(python3 -I -c '
import base64, hashlib, json, sys
der = base64.b64decode(json.load(open(sys.argv[1]))["key"], validate=True)
print("".join(chr(ord("a") + int(c, 16)) for c in hashlib.sha256(der).hexdigest()[:32]))
' "$root/extension/manifest.json")"
[ -n "$id" ] && [ "$id" = "$want" ] || fail "extension ID $id does not match the manifest key ($want)"

# 2. every file the extension names exists
python3 -I -c '
import json, os, re, sys
d = sys.argv[1]
m = json.load(open(f"{d}/manifest.json"))
names = [m["background"]["service_worker"], m["action"]["default_popup"], *m["icons"].values()]
names += re.findall(r"(?:src|href)=\"([^\"]+)\"", open(f"{d}/popup.html").read())
missing = [n for n in names if not os.path.isfile(f"{d}/{n}")]
sys.exit(f"missing: {missing}" if missing else 0)
' "$root/extension" || fail "extension files"

# 3. dry-run writes nothing
out="$("$script" --dry-run)"
[ ! -e "$manifest" ] && [ ! -e "$wrapper" ] && [ ! -e "$NATIVE_MESSAGING_DIR" ] || fail "dry-run wrote"
echo "$out" | grep -q "chrome-extension://$id/" || fail "dry-run lacks the origin"
echo "$out" | grep -q "token_host.py" || fail "dry-run lacks the host script"
echo "$out" | grep -q "Load unpacked" || fail "load steps missing"

# 4. real install
"$script" >/dev/null
[ "$(json "$manifest" '["name"]')" = "com.slack_mcp.tokens" ] || fail "name"
[ "$(json "$manifest" '["type"]')" = "stdio" ] || fail "type"
[ "$(json "$manifest" '["path"]')" = "$wrapper" ] || fail "path"
[ "$(json "$manifest" '["allowed_origins"]')" = "['chrome-extension://$id/']" ] || fail "allowed_origins"
[ -n "$(json "$manifest" '["description"]')" ] || fail "description"
[ "$(stat -f %Lp "$wrapper")" = 700 ] || fail "wrapper mode"
[ "$(stat -f %Lp "$(dirname "$wrapper")")" = 700 ] || fail "config dir mode"
grep -q "^exec .*python[0-9.]*' -I '.*token_host.py' \"\$@\"\$" "$wrapper" || fail "wrapper lacks -I"

# 5. the wrapper answers a ping with the PATH Chrome would give it
ping() { # wrapper
  python3 -I -c '
import json, struct, subprocess, sys
body = json.dumps({"type": "ping"}).encode()
r = subprocess.run([sys.argv[1], "chrome-extension://x/"], input=struct.pack("<I", len(body)) + body,
                   capture_output=True, env={"HOME": sys.argv[2], "PATH": "/usr/bin:/bin"}, timeout=30)
assert r.returncode == 0, r.stderr
assert struct.unpack("<I", r.stdout[:4])[0] == len(r.stdout) - 4
assert json.loads(r.stdout[4:]) == {"ok": True, "version": 3}
' "$1" "$HOME"
}
ping "$wrapper" || fail "ping"

# 6. a checkout path with spaces and a quote
odd="$tmp/a re po's \$HOME"
mkdir -p "$odd/scripts"
cp "$script" "$root/scripts/token_host.py" "$root/scripts/refresh_tokens.py" "$odd/scripts/"
"$odd/scripts/install_token_helper.sh" >/dev/null
ping "$wrapper" || fail "ping from a path with spaces and a quote"

# 7. an old or missing python is refused
printf '#!/bin/sh\nexit 1\n' >"$tmp/oldpython"; chmod +x "$tmp/oldpython"
before="$(cat "$wrapper")"
if PYTHON3="$tmp/oldpython" "$script" >/dev/null 2>"$tmp/err"; then fail "old python accepted"; fi
grep -q "3.10" "$tmp/err" || fail "python message"
[ "$(cat "$wrapper")" = "$before" ] || fail "wrapper changed after refusal"

# 8. uninstall
"$script" --uninstall --dry-run >/dev/null
[ -e "$manifest" ] && [ -e "$wrapper" ] || fail "dry-run uninstall removed files"
"$script" --uninstall >/dev/null
[ ! -e "$manifest" ] && [ ! -e "$wrapper" ] || fail "files remain"

if "$script" --bogus >/dev/null 2>&1; then fail "unknown argument accepted"; fi

echo "install-token-helper tests passed"
