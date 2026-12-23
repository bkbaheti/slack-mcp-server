#!/usr/bin/env python3
"""Slack browser tokens in the workspaces file: read, save, restart, report.

To get fresh tokens, use the Chrome extension in extension/; it checks them in
the browser and sends them to scripts/token_host.py, which uses this module.
Run as a command, this file only reports from the server log whether each
workspace signed in (--check). Nothing here calls Slack: a browser token used
from a client that does not look like the browser can end the session.

Needs only the Python standard library (3.10 or later).

No token or cookie value is ever printed. Pass error text through redact()
before showing it.
"""

from __future__ import annotations

import argparse
import copy
import fcntl
import json
import os
import plistlib
import re
import subprocess
import sys
import tempfile
import time
import urllib.parse
from datetime import datetime
from pathlib import Path

LABEL = "local.slack-mcp"
COOKIE_DOMAIN = ".slack.com"
PLISTBUDDY = "/usr/libexec/PlistBuddy"

RESTART_WAIT_SECONDS = 60
LOCK_WAIT_SECONDS = 10
KEEP_BACKUPS = 5


def home() -> Path:
    return Path.home()


def config_dir() -> Path:
    return home() / ".config" / "slack-mcp"


def plist_path() -> Path:
    return home() / "Library" / "LaunchAgents" / f"{LABEL}.plist"


def default_log_path() -> Path:
    return home() / "Library" / "Logs" / "slack-mcp" / "server.log"


class Fail(Exception):
    """An error to show to the user as it is."""


# --- secrets ----------------------------------------------------------------

_SECRET_PATTERNS = (
    # xoxc-, xoxd-, xoxp-, xoxb- and friends, also with an encoded dash.
    (re.compile(r"xox[a-z](?:-|%2[Dd])[^\s\"'`;,&<>\\]*"), "<redacted>"),
    # The d cookie in a header or cookie string, whatever its encoding.
    (re.compile(r"(?<![A-Za-z0-9_-])d=[^\s\"';,&]+"), "d=<redacted>"),
    # A URL-encoded value long enough to be a cookie.
    (re.compile(r"(?:[A-Za-z0-9+/=_.-]*%[0-9A-Fa-f]{2}){3,}[A-Za-z0-9+/=_.-]*"), "<redacted>"),
)


def redact(text: object) -> str:
    out = str(text)
    for pattern, replacement in _SECRET_PATTERNS:
        out = pattern.sub(replacement, out)
    return out


def clean(text: object, limit: int = 300) -> str:
    """Redacted, single-line, printable text for names and error messages."""
    out = "".join(c if c.isprintable() else " " for c in redact(text))
    return out[:limit]


# --- files ------------------------------------------------------------------


def private_dir(path: Path) -> None:
    path.mkdir(mode=0o700, parents=True, exist_ok=True)
    os.chmod(path, 0o700)


def write_json_private(path: Path, data: object) -> None:
    """Atomically replace path with data as JSON, mode 0600."""
    path = Path(os.path.realpath(path))  # keep a symlink pointing at its target
    text = json.dumps(data, indent=2, ensure_ascii=False) + "\n"
    fd, tmp = tempfile.mkstemp(prefix=f".{path.name}.", suffix=".tmp", dir=path.parent)
    try:
        with os.fdopen(fd, "w", encoding="utf-8") as f:
            os.fchmod(f.fileno(), 0o600)
            f.write(text)
            f.flush()
            os.fsync(f.fileno())
        if json.loads(Path(tmp).read_text(encoding="utf-8")) != data:
            raise Fail(f"could not write {path}: the new file did not read back correctly")
        os.replace(tmp, path)
    finally:
        if os.path.exists(tmp):
            os.unlink(tmp)


def backup_file(path: Path) -> Path:
    """Copy path to <path>.bak-YYYYmmdd-HHMMSS, mode 0600."""
    data = Path(path).read_bytes()
    stem = f"{path}.bak-{datetime.now():%Y%m%d-%H%M%S}"
    candidate, n = stem, 1
    while True:
        try:
            fd = os.open(candidate, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
            break
        except FileExistsError:
            n += 1
            candidate = f"{stem}-{n}"
    with os.fdopen(fd, "wb") as f:
        os.fchmod(f.fileno(), 0o600)
        f.write(data)
        f.flush()
        os.fsync(f.fileno())
    return Path(candidate)


def restore_backup(backup: Path, path: Path) -> None:
    """Atomically put the backed up bytes back, mode 0600."""
    data = backup.read_bytes()
    path = Path(os.path.realpath(path))
    fd, tmp = tempfile.mkstemp(prefix=f".{path.name}.", suffix=".tmp", dir=path.parent)
    try:
        with os.fdopen(fd, "wb") as f:
            os.fchmod(f.fileno(), 0o600)
            f.write(data)
            f.flush()
            os.fsync(f.fileno())
        os.replace(tmp, path)
    finally:
        if os.path.exists(tmp):
            os.unlink(tmp)


def prune_backups(path: Path, newest: Path, keep: int = KEEP_BACKUPS) -> None:
    """Delete all but the newest backups that backup_file made of path; they
    hold tokens. newest is always one of those kept."""
    path = Path(path)
    pattern = re.compile(re.escape(path.name) + r"\.bak-(\d{8}-\d{6})(?:-(\d+))?")
    others = []
    for candidate in path.parent.iterdir():
        match = pattern.fullmatch(candidate.name)
        if match and candidate != newest:
            others.append((match[1], int(match[2] or 1), candidate))
    for *_, old in sorted(others, reverse=True)[keep - 1 :]:
        old.unlink(missing_ok=True)


class FileLock:
    """An exclusive lock on <path>.lock, so that only one run at a time reads
    and rewrites the files. A second run waits, then fails."""

    def __init__(self, path: Path, wait: float | None = None):
        wait = LOCK_WAIT_SECONDS if wait is None else wait
        self.fd = os.open(f"{os.path.realpath(path)}.lock", os.O_RDWR | os.O_CREAT, 0o600)
        deadline = time.monotonic() + wait
        while True:
            try:
                fcntl.flock(self.fd, fcntl.LOCK_EX | fcntl.LOCK_NB)
                return
            except BlockingIOError:
                if time.monotonic() >= deadline:
                    self.release()
                    raise Fail(
                        "another save is still running, nothing was changed; "
                        "try again in a minute"
                    ) from None
                time.sleep(0.1)

    def release(self) -> None:
        if self.fd is not None:
            os.close(self.fd)
            self.fd = None

    def __enter__(self):
        return self

    def __exit__(self, *_) -> None:
        self.release()


def load_workspaces(path: Path) -> dict:
    try:
        data = json.loads(Path(path).read_text(encoding="utf-8"))
    except FileNotFoundError:
        raise Fail(f"workspaces file not found: {path}") from None
    except (OSError, ValueError) as e:
        raise Fail(f"cannot read the workspaces file {path}: {clean(e)}") from None
    entries = data.get("workspaces") if isinstance(data, dict) else None
    if (
        not isinstance(entries, list)
        or not entries
        or not all(isinstance(w, dict) and isinstance(w.get("name"), str) for w in entries)
    ):
        raise Fail(f'{path} has no usable "workspaces" list')
    return data


def select_targets(data: dict, only: list[str] | None) -> list[str]:
    names = [w["name"] for w in data["workspaces"]]
    if only:
        unknown = [n for n in only if n not in names]
        if unknown:
            raise Fail(f"unknown workspace {', '.join(unknown)} (the file has: {', '.join(names)})")
        return [n for n in names if n in only]
    targets = [w["name"] for w in data["workspaces"] if w.get("xoxc_token")]
    if not targets:
        raise Fail("no workspace in the file has an xoxc_token; name one with --only")
    return targets


def update_tokens(
    data: dict, updates: dict[str, tuple[str, str]], added: tuple | list = ()
) -> dict:
    """A copy of data with new xoxc/xoxd tokens, and an entry at the end for
    each name in added. Nothing else changes."""
    out = copy.deepcopy(data)
    for entry in out["workspaces"]:
        if entry["name"] in updates:
            entry["xoxc_token"], entry["xoxd_token"] = updates[entry["name"]]
    for name in added:
        xoxc, xoxd = updates[name]
        out["workspaces"].append({"name": name, "xoxc_token": xoxc, "xoxd_token": xoxd})
    return out


def save_tokens(
    path: Path, updates: dict[str, tuple[str, str]], added: tuple | list = ()
) -> Path:
    """Back up the file, then write the new tokens. Returns the backup."""
    data = load_workspaces(path)  # read again: it may have changed meanwhile
    names = {w["name"] for w in data["workspaces"]}
    missing = set(updates) - names - set(added)
    if missing:
        raise Fail(f"{', '.join(sorted(missing))} was removed from {path}; nothing was written")
    if names & set(added):
        taken = ", ".join(sorted(names & set(added)))
        raise Fail(f"{taken} was added to {path} meanwhile; nothing was written")
    new = update_tokens(data, updates, added)
    backup = backup_file(path)
    write_json_private(path, new)
    if load_workspaces(path) != new:
        raise Fail(f"{path} does not read back as written; the old file is at {backup}")
    return backup


def load_settings(path: Path) -> dict:
    try:
        data = json.loads(Path(path).read_text(encoding="utf-8"))
    except FileNotFoundError:
        return {"workspaces": {}}
    except (OSError, ValueError) as e:
        raise Fail(f"cannot read {path} ({clean(e)}); delete it and run again") from None
    entries = data.get("workspaces") if isinstance(data, dict) else None
    if not isinstance(entries, dict) or not all(isinstance(v, dict) for v in entries.values()):
        raise Fail(f"{path} has an unexpected format; delete it and run again")
    return data


def save_settings(path: Path, settings: dict) -> None:
    private_dir(Path(path).parent)
    write_json_private(Path(path), settings)


# --- Slack's answers --------------------------------------------------------


def valid_domain(domain: object) -> bool:
    """True for a bare Slack subdomain. Anything else could change the host."""
    return isinstance(domain, str) and bool(
        re.fullmatch(r"[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.enterprise)?", domain)
    )


def parse_local_config(raw: str | None) -> dict[str, dict]:
    """The signed-in teams in localStorage's localConfig_v2, by team id."""
    try:
        teams = json.loads(raw or "")["teams"]
        items = teams.items()
    except (ValueError, TypeError, KeyError, AttributeError):
        return {}
    out = {}
    for team_id, team in items:
        if not isinstance(team, dict):
            continue
        token = team.get("token")
        if not isinstance(token, str) or not re.fullmatch(r"xoxc-[A-Za-z0-9-]+", token):
            continue
        domain = team.get("domain")
        if not valid_domain(domain):
            host = urllib.parse.urlparse(str(team.get("url") or "")).hostname or ""
            domain = host.removesuffix(COOKIE_DOMAIN) if host.endswith(COOKIE_DOMAIN) else ""
        out[team_id] = {
            "id": team_id,
            "name": str(team.get("name") or team_id),
            "domain": domain if valid_domain(domain) else "",
            "token": token,
        }
    return out


def auth_problem(answer: dict, team_id: str | None) -> str:
    """Why the answer does not prove the token; "" when it does."""
    if answer.get("ok") is not True:
        return clean(answer.get("error") or "not ok", 80)
    if team_id and answer.get("team_id") != team_id:
        return f"the token belongs to another team ({clean(answer.get('team_id'), 30)})"
    return ""


# --- service ----------------------------------------------------------------


def plist_value(key: str) -> str:
    plist = plist_path()
    if not plist.is_file():
        return ""
    result = subprocess.run(
        ["plutil", "-extract", key, "raw", "-o", "-", str(plist)],
        capture_output=True,
        text=True,
    )
    return result.stdout.strip() if result.returncode == 0 else ""


def service_workspaces_file() -> Path:
    value = plist_value("EnvironmentVariables.SLACK_MCP_WORKSPACES_FILE")
    return Path(value) if value else config_dir() / "workspaces.json"


def set_plist_env(values: dict[str, str]) -> None:
    """Set EnvironmentVariables entries of the plist: all of them, or none."""
    path = Path(os.path.realpath(plist_path()))
    fd, tmp = tempfile.mkstemp(prefix=f".{path.name}.", suffix=".tmp", dir=path.parent)
    try:
        with os.fdopen(fd, "wb") as f:
            f.write(path.read_bytes())
        for key, value in values.items():
            # PlistBuddy reads quotes and backslashes as its own syntax.
            escaped = re.sub(r"""([\\"'])""", r"\\\1", value)
            entry = f":EnvironmentVariables:{key}"
            for command in (f"Set {entry} {escaped}", f"Add {entry} string {escaped}"):
                result = subprocess.run([PLISTBUDDY, "-c", command, tmp], capture_output=True)
                if result.returncode == 0:
                    break
        written = plistlib.loads(Path(tmp).read_bytes()).get("EnvironmentVariables", {})
        if any(written.get(key) != value for key, value in values.items()):
            raise Fail(f"could not write {', '.join(values)} to {path}")
        os.chmod(tmp, 0o600)
        os.replace(tmp, path)
    finally:
        if os.path.exists(tmp):
            os.unlink(tmp)


def sync_user_agent(user_agent: str) -> tuple[bool, bool]:
    """Make the service send this user agent, with the browser's TLS handshake.

    Returns (the plist changed, the user agent changed).
    """
    wanted = {"SLACK_MCP_USER_AGENT": user_agent}
    # The server refuses to start with both a proxy and custom TLS.
    if not plist_value("EnvironmentVariables.SLACK_MCP_PROXY"):
        wanted["SLACK_MCP_CUSTOM_TLS"] = "1"
    changes = {
        key: value
        for key, value in wanted.items()
        if plist_value(f"EnvironmentVariables.{key}") != value
    }
    if changes:
        set_plist_env(changes)
    return bool(changes), "SLACK_MCP_USER_AGENT" in changes


def log_record(line: str) -> tuple[str, str, dict] | None:
    """(time, message, fields) of a server log line."""
    line = line.strip()
    if line.startswith("{"):  # JSON format, what the service writes
        try:
            record = json.loads(line)
        except ValueError:
            return None
        message = str(record.get("message") or record.get("msg") or "")
        return str(record.get("timestamp") or ""), message, record
    # console format: fields are separated by " | ", the last ones as JSON
    head, separator, tail = line.partition(" | {")
    parts = head.split(" | ")
    known = ("Workspace ", "Cache ", "Authenticated to Slack", "Creating HTTP server")
    message = next((p for p in parts if p.startswith(known)), "")
    try:
        fields = json.loads("{" + tail) if separator else {}
    except ValueError:
        fields = {}
    return parts[0], message, fields


def parse_log_line(line: str) -> tuple[str, str, str] | None:
    """(workspace, state, error) for a server line about starting a workspace.

    state is "authenticated", "ready", "failed" (final) or "retrying".
    """
    record = log_record(line)
    if record is None:
        return None
    _, message, fields = record
    name = fields.get("workspace")
    if not isinstance(name, str):
        return None
    if message == "Workspace is fully ready":
        state = "ready"
    elif message == "Authenticated to Slack":
        state = "authenticated"
    elif message.startswith(("Workspace is unavailable", "Cache warm-up failed and will not")):
        state = "failed"
    elif message.startswith(("Workspace did not start", "Cache warm-up failed, retrying")):
        state = "retrying"
    else:
        return None
    return name, state, clean(fields.get("error", ""), 200)


def log_states(path: Path) -> dict[str, tuple[str, str]]:
    """The last state of each workspace since the server last started."""
    states: dict[str, tuple[str, str, str]] = {}  # name: (time, state, error)
    with open(path, "rb") as f:
        for raw in f:
            line = raw.decode("utf-8", "replace")
            record = log_record(line)
            if record is None:
                continue
            when = record[0]
            if record[1] == "Creating HTTP server":
                # The workspaces start alongside the HTTP server, so a line of
                # this start can come first, with the same time.
                states = {n: s for n, s in states.items() if when and s[0] == when}
                continue
            parsed = parse_log_line(line)
            if parsed:
                states[parsed[0]] = (when, *parsed[1:])
    return {name: state[1:] for name, state in states.items()}


def log_users(path: Path) -> dict[str, tuple[str, str]]:
    """(team id, user) of the last time each workspace signed in."""
    users: dict[str, tuple[str, str]] = {}
    with open(path, "rb") as f:
        for raw in f:
            if b"Authenticated to Slack" not in raw:
                continue
            record = log_record(raw.decode("utf-8", "replace"))
            if record and record[1] == "Authenticated to Slack":
                name, team_id, user = (record[2].get(k) for k in ("workspace", "team_id", "user"))
                if all(isinstance(v, str) for v in (name, team_id, user)):
                    users[name] = (team_id, user)
    return users


def watch_log(
    path: Path,
    offset: int,
    names: list[str],
    timeout: float = RESTART_WAIT_SECONDS,
    clock=time.monotonic,
    sleep=time.sleep,
) -> dict[str, tuple[str, str]]:
    """Read log lines written after offset until every name is ready or failed.

    Only lines after "Creating HTTP server" count: before it, they can be the
    old process's. A retrying workspace may still come up, so it is waited for.
    """
    started = False
    status: dict[str, tuple[str, str]] = {}
    pending = b""
    deadline = clock() + timeout
    while True:
        try:
            with open(path, "rb") as f:
                if f.seek(0, os.SEEK_END) < offset:  # truncated or rotated
                    offset, pending = 0, b""
                f.seek(offset)
                chunk = f.read()
        except FileNotFoundError:
            chunk = b""
        offset += len(chunk)
        *lines, pending = (pending + chunk).split(b"\n")
        for raw in lines:
            line = raw.decode("utf-8", "replace")
            record = log_record(line)
            if record and record[1] == "Creating HTTP server":
                started, status = True, {}
                continue
            parsed = parse_log_line(line) if started else None
            if parsed and parsed[0] in names:
                status[parsed[0]] = parsed[1:]
        done = all(status.get(n, ("",))[0] in ("ready", "failed") for n in names)
        if done or clock() >= deadline:
            return status
        sleep(1)


def service_log_path() -> Path:
    return Path(plist_value("StandardOutPath") or default_log_path())


def launchctl(*args: str) -> subprocess.CompletedProcess:
    return subprocess.run(["launchctl", *args], capture_output=True, text=True)


def reload_service(sleep=time.sleep) -> subprocess.CompletedProcess:
    """Unload and load the service, so that it reads a changed plist."""
    domain = f"gui/{os.getuid()}"
    target = f"{domain}/{LABEL}"
    launchctl("bootout", target)  # it fails when not loaded, which is fine
    # bootout can return before launchd has dropped the job, and an immediate
    # bootstrap then fails (see scripts/install-local.sh).
    for _ in range(100):
        if launchctl("print", target).returncode != 0:
            break
        sleep(0.1)
    result = launchctl("bootstrap", domain, str(plist_path()))
    if result.returncode != 0:
        sleep(2)
        result = launchctl("bootstrap", domain, str(plist_path()))
    return result


def run_restart(reload: bool, sleep=time.sleep) -> int:
    """The launchctl steps of a restart. 0, or launchctl's exit code."""
    if not reload:
        target = f"gui/{os.getuid()}/{LABEL}"
        result = launchctl("kickstart", "-k", target)
        if result.returncode == 0 or launchctl("print", target).returncode == 0:
            return result.returncode
        # kickstart cannot start a service that is not loaded; load it.
    return reload_service(sleep).returncode


def spawn_restart(reload: bool) -> subprocess.Popen:
    """run_restart in a process of its own session. Chrome can stop this host at
    any time, and a service that was unloaded must still be loaded again."""
    mode = "reload" if reload else "kickstart"
    return subprocess.Popen(
        [sys.executable, "-I", str(Path(__file__).resolve()), "--restart-service", mode],
        stdin=subprocess.DEVNULL,
        stdout=subprocess.DEVNULL,
        stderr=subprocess.DEVNULL,
        start_new_session=True,
    )


def restart_service(
    names: list[str], reload: bool = False, restarted=lambda: None
) -> tuple[dict[str, tuple[str, str]], Path]:
    """Restart the service (reload: its plist changed) and wait for names.
    restarted is called when launchctl is done, before the wait."""
    log = service_log_path()
    offset = log.stat().st_size if log.exists() else 0
    print(f"\nRestarting {LABEL} and waiting for it...")
    try:
        code = spawn_restart(reload).wait(timeout=RESTART_WAIT_SECONDS)
    except subprocess.TimeoutExpired:
        code = 0  # still at it; the log tells
    restarted()
    if code != 0:
        raise Fail(
            f"the new tokens are saved, but the restart failed (launchctl exit {code}). "
            "Run: make install-local"
        )
    return watch_log(log, offset, names), log


# --- commands ---------------------------------------------------------------


def check(targets: list[str], log: Path, out=print) -> int:
    """Report from the server log what happened to each workspace."""
    try:
        states = log_states(log)
    except OSError as e:
        raise Fail(f"cannot read the server log {log}: {clean(e)}") from None
    failed = False
    for name in targets:
        state, error = states.get(name, ("", ""))
        if state == "ready":
            out(f"{name}: signed in and ready")
        elif state == "authenticated":
            out(f"{name}: signed in, not reported ready yet")
        else:
            failed = True
            if state == "failed":
                out(f"{name}: unavailable ({error})")
            elif state == "retrying":
                out(f"{name}: did not start, the server is retrying ({error})")
            else:
                out(f"{name}: nothing in the log since the server last started")
    return 1 if failed else 0


def build_parser() -> argparse.ArgumentParser:
    parser = argparse.ArgumentParser(
        prog="refresh_tokens.py",
        description="Report from the server log whether each workspace signed in to Slack.",
        epilog="To get fresh tokens, use the Chrome extension (make install-token-helper).",
    )
    parser.add_argument("--file", help="workspaces file (default: the one the service uses)")
    parser.add_argument(
        "--only",
        action="append",
        metavar="NAME",
        help="only this workspace; repeat for several (default: all with an xoxc_token)",
    )
    parser.add_argument(
        "--check",
        action="store_true",
        help="read the server log since its last start; Slack is not called, "
        "so a sign-in that ended later is not seen",
    )
    # Used by spawn_restart.
    parser.add_argument("--restart-service", choices=("reload", "kickstart"), help=argparse.SUPPRESS)
    return parser


POINTER = """To get fresh Slack tokens, use the Chrome extension:
  1. Once: run make install-token-helper and load the extension/ folder in Chrome.
  2. Sign in to Slack at app.slack.com in Chrome.
  3. Click the "Slack MCP tokens" icon and press "Save and restart".
To see whether the server signed in at its last start: make check-tokens"""


def main(argv: list[str] | None = None) -> int:
    sys.stdout.reconfigure(line_buffering=True)
    args = build_parser().parse_args(argv)
    if args.restart_service:
        return run_restart(args.restart_service == "reload")
    if not args.check:
        print(POINTER)
        return 0
    try:
        path = Path(args.file).expanduser() if args.file else service_workspaces_file()
        data = load_workspaces(path)
        targets = select_targets(data, args.only)
        return check(targets, service_log_path())
    except KeyboardInterrupt:
        print("\nStopped.", file=sys.stderr)
        return 130
    except Fail as e:
        print(f"error: {redact(e)}", file=sys.stderr)
        return 1
    except Exception as e:  # no traceback: it could quote a secret
        print(f"error: {type(e).__name__}: {clean(e)}", file=sys.stderr)
        return 1


if __name__ == "__main__":
    sys.exit(main())
