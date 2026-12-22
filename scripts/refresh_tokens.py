#!/usr/bin/env python3
# /// script
# requires-python = ">=3.11"
# dependencies = ["playwright==1.66.1"]
# ///
"""Get fresh Slack browser tokens and put them in the workspaces file.

A Chrome window with its own profile opens. You sign in to Slack there, and
the script reads the xoxc token and the `d` cookie, checks them with
auth.test, saves them and restarts the local service.

No token or cookie value is ever printed. Pass error text through redact()
before showing it.
"""

from __future__ import annotations

import argparse
import copy
import json
import logging
import os
import re
import subprocess
import sys
import tempfile
import time
import urllib.parse
import urllib.request
from datetime import datetime
from pathlib import Path

LABEL = "local.slack-mcp"
APP_URL = "https://app.slack.com/client"
COOKIE_DOMAIN = ".slack.com"
# The same default the server sends (pkg/transport).
USER_AGENT = (
    "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 "
    "(KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36"
)

POLL_SECONDS = 2
RECHECK_SECONDS = 30
REOPEN_SECONDS = 20
RESTART_WAIT_SECONDS = 60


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


class Unreachable(Exception):
    """Slack gave no usable answer, so the token was not judged."""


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


def update_tokens(data: dict, updates: dict[str, tuple[str, str]]) -> dict:
    """A copy of data with new xoxc/xoxd tokens. Nothing else changes."""
    out = copy.deepcopy(data)
    for entry in out["workspaces"]:
        if entry["name"] in updates:
            entry["xoxc_token"], entry["xoxd_token"] = updates[entry["name"]]
    return out


def save_tokens(path: Path, updates: dict[str, tuple[str, str]]) -> Path:
    """Back up the file, then write the new tokens. Returns the backup."""
    data = load_workspaces(path)  # read again: it may have changed meanwhile
    missing = set(updates) - {w["name"] for w in data["workspaces"]}
    if missing:
        raise Fail(f"{', '.join(sorted(missing))} was removed from {path}; nothing was written")
    new = update_tokens(data, updates)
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


# --- Slack ------------------------------------------------------------------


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


class _NoRedirect(urllib.request.HTTPRedirectHandler):
    # A followed redirect would carry the cookie to another address.
    def redirect_request(self, *args, **kwargs):
        return None


def http_post(url: str, token: str, d: str) -> dict:
    request = urllib.request.Request(
        url,
        data=urllib.parse.urlencode({"token": token}).encode(),
        headers={"Cookie": f"d={d}", "User-Agent": USER_AGENT},
        method="POST",
    )
    try:
        with urllib.request.build_opener(_NoRedirect).open(request, timeout=20) as response:
            answer = json.loads(response.read())
    except Exception as e:  # the exception text can hold header values
        code = getattr(e, "code", None)
        reason = f"HTTP {code}" if isinstance(code, int) else type(e).__name__
        raise Unreachable(reason) from None
    if not isinstance(answer, dict):
        raise Unreachable("unexpected answer")
    return answer


def auth_test(token: str, d: str, domain: str = "", post=http_post) -> dict:
    """Slack's auth.test answer. Raises Unreachable when there is none."""
    if not token or not d or any(c in d for c in "; \t\r\n"):
        return {"ok": False, "error": "token or cookie is missing or malformed"}
    urls = ["https://slack.com/api/auth.test"]
    if valid_domain(domain):
        urls.insert(0, f"https://{domain}.slack.com/api/auth.test")
    for url in urls[:-1]:
        try:
            return post(url, token, d)
        except Unreachable:
            pass
    return post(urls[-1], token, d)


def auth_problem(answer: dict, team_id: str | None) -> str:
    """Why the answer does not prove the token; "" when it does."""
    if answer.get("ok") is not True:
        return clean(answer.get("error") or "not ok", 80)
    if team_id and answer.get("team_id") != team_id:
        return f"the token belongs to another team ({clean(answer.get('team_id'), 30)})"
    return ""


def describe(answer: dict) -> str:
    return f"team {clean(answer.get('team'), 80)}, user {clean(answer.get('user'), 80)}"


# --- browser ----------------------------------------------------------------


def _on_app(url: str) -> bool:
    return urllib.parse.urlparse(url).netloc == urllib.parse.urlparse(APP_URL).netloc


def _goto(page, url: str) -> None:
    try:
        page.goto(url, wait_until="domcontentloaded", timeout=30_000)
    except Exception:  # a redirect, a closed tab or a slow network
        pass


class Tabs:
    """Keeps a Slack client page around without disturbing the sign-in tabs."""

    def __init__(self, context, clock):
        self.context = context
        self.clock = clock
        self.redirected: set[tuple[int, str]] = set()
        self.cookie: str | None = None
        self.reopened_for: str | None = None
        self.no_app_since: float | None = None

    def open(self, url: str, page=None) -> None:
        try:
            page = page or self.context.new_page()
        except Exception:
            return
        _goto(page, url)

    def tend(self, d: str) -> None:
        pages = list(self.context.pages)
        if not pages:
            self.open(APP_URL)
            return
        # After sign-in Slack offers the desktop app; go to the web client.
        for page in pages:
            url = page.url
            if "/ssb/redirect" in url and (id(page), url) not in self.redirected:
                self.redirected.add((id(page), url))
                _goto(page, APP_URL)
        app_pages = [p for p in self.context.pages if _on_app(p.url)]
        # A new sign-in: reload the client so it lists the new teams.
        if self.cookie is not None and d and d != self.cookie:
            for page in app_pages:
                _goto(page, APP_URL)
        self.cookie = d
        if app_pages or not d or d == self.reopened_for:
            self.no_app_since = None
        elif self.no_app_since is None:
            self.no_app_since = self.clock()
        elif self.clock() - self.no_app_since >= REOPEN_SECONDS:
            self.reopened_for = d
            self.open(APP_URL)

    def teams(self) -> dict[str, dict]:
        for page in list(self.context.pages):
            try:
                if not _on_app(page.url):
                    continue
                raw = page.evaluate("() => window.localStorage.getItem('localConfig_v2')")
            except Exception:  # navigating or closed
                continue
            teams = parse_local_config(raw)
            if teams:
                return teams
        return {}


def d_cookie(context) -> str:
    for cookie in context.cookies():
        if cookie.get("name") == "d" and cookie.get("domain") == COOKIE_DOMAIN:
            return cookie.get("value", "")
    return ""


def ask_team(name: str, choices: list[dict], ask, out) -> dict | None:
    out(f"\nSigned-in Slack teams. Which one is '{name}'?")
    for i, team in enumerate(choices, 1):
        out(f"  {i}. {clean(team['name'], 80)} ({team['domain'] or '?'}, {clean(team['id'], 30)})")
    while True:
        try:
            answer = ask("Type the number, or press Enter if it is not in the list yet: ").strip()
        except EOFError:
            raise Fail("cannot ask which team is which; run this in a terminal") from None
        if not answer:
            return None
        if answer.isdigit() and 1 <= int(answer) <= len(choices):
            return choices[int(answer) - 1]
        out("That is not a number in the list.")


def collect_tokens(
    context,
    targets: list[str],
    all_names: list[str],
    settings: dict,
    timeout: float,
    validate=auth_test,
    ask=input,
    out=print,
    clock=time.monotonic,
    sleep=time.sleep,
) -> tuple[dict[str, dict], dict[str, str]]:
    """Poll the browser until every target has a token that Slack accepts.

    Returns (found, problems): found[name] has xoxc, xoxd and the auth.test
    answer; problems[name] says why a target was not found. Teams chosen by
    the user are added to settings.
    """
    mapping = settings["workspaces"]
    found: dict[str, dict] = {}
    problems = {name: "not signed in" for name in targets}
    rejected: dict[str, tuple[tuple[str, str], float]] = {}
    asked: dict[str, frozenset] = {}

    tabs = Tabs(context, clock)
    pages = list(context.pages)
    tabs.open(APP_URL, pages[0] if pages else None)
    for name in targets:
        domain = mapping.get(name, {}).get("domain")
        if valid_domain(domain):
            tabs.open(f"https://{domain}{COOKIE_DOMAIN}/")

    deadline = clock() + timeout
    while len(found) < len(targets) and clock() < deadline:
        try:
            d = d_cookie(context)
            tabs.tend(d)
            teams = tabs.teams() if d else {}
        except Exception as e:
            if "has been closed" in str(e):
                out("The browser window was closed.")
                break
            sleep(POLL_SECONDS)
            continue

        for name in targets:
            if name in found or not teams:
                continue
            team_id = mapping.get(name, {}).get("team_id")
            if not team_id:
                used = {
                    v.get("team_id") for n, v in mapping.items() if n != name and n in all_names
                }
                choices = [teams[t] for t in sorted(teams) if t not in used]
                if not choices or asked.get(name) == frozenset(teams):
                    continue
                asked[name] = frozenset(teams)
                started = clock()
                team = ask_team(name, choices, ask, out)
                deadline += clock() - started
                if team is None:
                    continue
                team_id = team["id"]
                mapping[name] = {"team_id": team_id, "domain": team["domain"]}
            team = teams.get(team_id)
            if team is None:
                continue
            candidate = (team["token"], d)
            last = rejected.get(name)
            if last and last[0] == candidate and clock() - last[1] < RECHECK_SECONDS:
                continue
            try:
                answer = validate(team["token"], d, team["domain"])
            except Unreachable as e:
                problems[name] = f"could not reach Slack to check the token ({clean(e, 60)})"
                continue
            problem = auth_problem(answer, team_id)
            if problem:
                problems[name] = f"Slack did not accept the token: {problem}"
                rejected[name] = (candidate, clock())
                continue
            found[name] = {"xoxc": team["token"], "xoxd": d, "answer": answer}
            del problems[name]
            if team["domain"]:
                mapping[name]["domain"] = team["domain"]
            out(f"{name}: signed in ({describe(answer)})")

        if len(found) < len(targets):
            sleep(POLL_SECONDS)
    return found, problems


def print_instructions(targets: list[str], settings: dict, out=print) -> None:
    out("\nA Chrome window is opening. In that window, sign in to:")
    for name in targets:
        domain = settings["workspaces"].get(name, {}).get("domain")
        where = f"  ({domain}{COOKIE_DOMAIN})" if valid_domain(domain) else ""
        out(f"  - {name}{where}")
    out("If Slack offers to open the desktop app, choose to use Slack in the browser.")
    out("This script finishes by itself. Press Ctrl-C to stop without changes.")
    out("Do not sign out of this window later: the server uses this session.\n")


def run_browser(targets, all_names, settings, timeout, **collect_args):
    from playwright.sync_api import sync_playwright  # only this mode needs it

    # After Ctrl-C asyncio logs the lost driver connection; it is only noise.
    logging.getLogger("asyncio").setLevel(logging.CRITICAL)
    profile = config_dir() / "browser-profile"
    private_dir(config_dir())
    private_dir(profile)
    print_instructions(targets, settings)
    with sync_playwright() as pw:
        try:
            context = pw.chromium.launch_persistent_context(
                user_data_dir=str(profile),
                channel="chrome",
                headless=False,
                no_viewport=True,
                ignore_default_args=["--enable-automation"],
                args=["--disable-blink-features=AutomationControlled"],
            )
        except Exception as e:
            lines = str(e).strip().splitlines()
            raise Fail(
                "could not start Google Chrome. Check that it is installed and that no other "
                f"refresh-tokens window is open. ({clean(lines[0] if lines else type(e).__name__)})"
            ) from None
        try:
            return collect_tokens(context, targets, all_names, settings, timeout, **collect_args)
        finally:
            try:
                context.close()
            except Exception:
                pass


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


def parse_log_line(line: str) -> tuple[str, str, str] | None:
    """(workspace, state, error) for a server line about starting a workspace.

    state is "ready", "failed" (final) or "retrying".
    """
    line = line.strip()
    if line.startswith("{"):  # JSON format, what the service writes
        try:
            record = json.loads(line)
        except ValueError:
            return None
        message = str(record.get("message") or record.get("msg") or "")
        name, error = record.get("workspace"), record.get("error", "")
    else:  # console format: fields are separated by " | "
        parts = line.split(" | ")
        message = next((p for p in parts if p.startswith(("Workspace ", "Cache "))), "")
        match = re.search(r'"workspace":\s*"([^"]*)"', line)
        name = match.group(1) if match else None
        match = re.search(r'"error":\s*"((?:[^"\\]|\\.)*)"', line)
        error = match.group(1) if match else ""
    if not isinstance(name, str):
        return None
    if message == "Workspace is fully ready":
        state = "ready"
    elif message.startswith(("Workspace is unavailable", "Cache warm-up failed and will not")):
        state = "failed"
    elif message.startswith(("Workspace did not start", "Cache warm-up failed, retrying")):
        state = "retrying"
    else:
        return None
    return name, state, clean(error, 200)


def watch_log(
    path: Path,
    offset: int,
    names: list[str],
    timeout: float = RESTART_WAIT_SECONDS,
    clock=time.monotonic,
    sleep=time.sleep,
) -> dict[str, tuple[str, str]]:
    """Read log lines written after offset until every name is ready or failed.

    A retrying workspace may still come up, so it is waited for.
    """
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
        for line in lines:
            parsed = parse_log_line(line.decode("utf-8", "replace"))
            if parsed and parsed[0] in names:
                status[parsed[0]] = parsed[1:]
        done = all(status.get(n, ("",))[0] in ("ready", "failed") for n in names)
        if done or clock() >= deadline:
            return status
        sleep(1)


def restart_service(names: list[str]) -> tuple[dict[str, tuple[str, str]], Path]:
    log = Path(plist_value("StandardOutPath") or default_log_path())
    offset = log.stat().st_size if log.exists() else 0
    print(f"\nRestarting {LABEL} and waiting for it...")
    result = subprocess.run(
        ["launchctl", "kickstart", "-k", f"gui/{os.getuid()}/{LABEL}"],
        capture_output=True,
        text=True,
    )
    if result.returncode != 0:
        raise Fail(
            f"the new tokens are saved, but the restart failed ({clean(result.stderr.strip())}). "
            "Run: make install-local"
        )
    return watch_log(log, offset, names), log


# --- commands ---------------------------------------------------------------


def check(data: dict, targets: list[str], settings: dict, validate=auth_test, out=print) -> int:
    failed = False
    entries = {w["name"]: w for w in data["workspaces"]}
    for name in targets:
        entry = entries[name]
        known = settings["workspaces"].get(name, {})
        if not entry.get("xoxc_token"):
            out(f"{name}: no browser token in the file, not checked")
            continue
        try:
            answer = validate(
                entry["xoxc_token"], entry.get("xoxd_token", ""), known.get("domain", "")
            )
        except Unreachable as e:
            out(f"{name}: could not check, no answer from Slack ({clean(e, 60)})")
            failed = True
            continue
        problem = auth_problem(answer, known.get("team_id"))
        if problem:
            out(f"{name}: invalid ({problem})")
            failed = True
        else:
            out(f"{name}: valid ({describe(answer)})")
    return 1 if failed else 0


def refresh(args, path: Path, data: dict, targets: list[str], state: dict) -> int:
    settings_path = config_dir() / "token-refresh.json"
    settings = load_settings(settings_path)
    before = copy.deepcopy(settings)
    all_names = [w["name"] for w in data["workspaces"]]

    found, problems = run_browser(targets, all_names, settings, args.timeout)

    if settings != before:
        save_settings(settings_path, settings)

    lines: dict[str, str] = {n: f"{problems[n]}, left unchanged" for n in problems}
    ok = not problems
    if found:
        backup = save_tokens(path, {n: (f["xoxc"], f["xoxd"]) for n, f in found.items()})
        state["written"] = True
        print(f"\nSaved new tokens to {path}")
        print(f"The old file is kept at {backup}")

        status: dict[str, tuple[str, str]] = {}
        log = None
        skipped = ""
        if args.no_restart:
            skipped = "restart the service to use it"
        elif not plist_path().is_file():
            skipped = "the service is not installed, so nothing was restarted"
        elif os.path.realpath(path) != os.path.realpath(service_workspaces_file()):
            skipped = "the service reads another file, so it was not restarted"
        else:
            status, log = restart_service(list(found))

        for name, result in found.items():
            who = describe(result["answer"])
            kind, error = status.get(name, ("", ""))
            if skipped:
                lines[name] = f"updated ({who}); {skipped}"
            elif kind == "ready":
                lines[name] = f"updated and working ({who})"
            elif kind == "failed":
                lines[name] = f"updated, but the server could not start it: {error}"
                ok = False
            elif kind == "retrying":
                lines[name] = f"updated, but the server is still retrying: {error}"
                ok = False
            else:
                lines[name] = (
                    f"updated ({who}); the server did not say it is ready within "
                    f"{RESTART_WAIT_SECONDS} s, see {log}"
                )

    print()
    for name in targets:
        print(f"{name}: {lines[name]}")
    if not found:
        print("\nNothing was written.")
    return 0 if ok else 1


def build_parser() -> argparse.ArgumentParser:
    parser = argparse.ArgumentParser(
        prog="refresh_tokens.py",
        description="Get fresh Slack browser tokens and restart the local service.",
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
        help="only test the tokens in the file, without a browser",
    )
    parser.add_argument("--no-restart", action="store_true", help="do not restart the service")
    parser.add_argument(
        "--timeout",
        type=int,
        default=600,
        metavar="SECONDS",
        help="how long to wait for the sign-in (default: 600)",
    )
    return parser


def main(argv: list[str] | None = None) -> int:
    # Print each line at once, also when the output is not a terminal (make,
    # a log file), so the sign-in instructions show before the wait.
    sys.stdout.reconfigure(line_buffering=True)
    args = build_parser().parse_args(argv)
    state = {"written": False}
    try:
        path = Path(args.file).expanduser() if args.file else service_workspaces_file()
        data = load_workspaces(path)
        targets = select_targets(data, args.only)
        if args.check:
            settings = load_settings(config_dir() / "token-refresh.json")
            return check(data, targets, settings)
        return refresh(args, path, data, targets, state)
    except KeyboardInterrupt:
        saved = "The new tokens were already saved." if state["written"] else "Nothing was written."
        print(f"\nStopped. {saved}", file=sys.stderr)
        return 130
    except Fail as e:
        print(f"error: {redact(e)}", file=sys.stderr)
        return 1
    except Exception as e:  # no traceback: it could quote a secret
        print(f"error: {type(e).__name__}: {clean(e)}", file=sys.stderr)
        return 1


if __name__ == "__main__":
    sys.exit(main())
