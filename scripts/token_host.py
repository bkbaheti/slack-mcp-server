#!/usr/bin/env python3
"""Chrome native messaging host for the "Slack MCP tokens" extension.

The extension sends the d cookie, the browser's user agent and the signed-in
teams, each with the result of an auth.test that the extension made inside the
browser. This host never calls Slack: it saves the tokens that passed, gives the
local service the same user agent and restarts it. Chrome starts it through the
wrapper that scripts/install_token_helper.sh writes, one request per launch.

stdout carries only protocol frames (4-byte little-endian length, then UTF-8
JSON). No token or cookie value goes into a response or into the log.
"""

from __future__ import annotations

import json
import os
import re
import struct
import sys
import urllib.parse
from datetime import datetime
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))

import refresh_tokens as rt  # noqa: E402

VERSION = 2  # of the request; an older extension sends none
MAX_MESSAGE = 1 << 20
MAX_TEAMS = 50
MAX_D = 4096
MAX_TOKEN = 1024
MAX_NAME = 200
MAX_DOMAIN = 100
MAX_USER_AGENT = 512

REQUEST_KEYS = {"type", "version", "d", "user_agent", "teams"}
TEAM_KEYS = {"id", "name", "domain", "token", "check"}
# The text fields of a team's check, with their longest length; and "ok".
CHECK_TEXT = {"team_id": 32, "team": MAX_NAME, "user": MAX_NAME, "error": 200}
CHECK_KEYS = {"ok", *CHECK_TEXT}
RELOAD_EXTENSION = (
    "the extension is out of date: reload it in chrome://extensions, "
    "then press the button again"
)


class BadRequest(Exception):
    """A request this host refuses. Its text never quotes the request."""


# --- secrets and log --------------------------------------------------------


class Scrubber:
    """rt.clean() plus exact removal of the secrets seen in this run."""

    def __init__(self):
        self.secrets: set[str] = set()

    def add(self, value: object) -> None:
        if isinstance(value, str):
            for form in (value, urllib.parse.unquote(value)):
                if len(form) >= 8:  # shorter would only mangle the text
                    self.secrets.add(form)

    def __call__(self, text: object, limit: int = 300) -> str:
        out = str(text)
        for secret in sorted(self.secrets, key=len, reverse=True):
            out = out.replace(secret, "<redacted>")
        return rt.clean(out, limit)


def log_path() -> Path:
    return rt.home() / "Library" / "Logs" / "slack-mcp" / "token-host.log"


def log(scrub: Scrubber, message: str) -> None:
    try:
        path = log_path()
        path.parent.mkdir(mode=0o700, parents=True, exist_ok=True)
        fd = os.open(path, os.O_WRONLY | os.O_APPEND | os.O_CREAT, 0o600)
        with os.fdopen(fd, "a", encoding="utf-8") as f:
            os.fchmod(f.fileno(), 0o600)
            f.write(f"{datetime.now().astimezone():%Y-%m-%dT%H:%M:%S%z} {scrub(message, 1000)}\n")
    except OSError:
        pass  # a log problem must not stop the refresh


# --- protocol ---------------------------------------------------------------


def encode_message(message: object) -> bytes:
    body = json.dumps(message).encode("utf-8")
    return struct.pack("<I", len(body)) + body


def _read_exactly(stream, size: int) -> bytes:
    data = b""
    while len(data) < size:
        chunk = stream.read(size - len(data))
        if not chunk:
            break
        data += chunk
    return data


def read_message(stream) -> object:
    """The next message, or None when the input is closed."""
    header = _read_exactly(stream, 4)
    if not header:
        return None
    if len(header) < 4:
        raise BadRequest("incomplete message")
    (size,) = struct.unpack("<I", header)
    if size > MAX_MESSAGE:
        raise BadRequest("the message is too large")
    body = _read_exactly(stream, size)
    if len(body) < size:
        raise BadRequest("incomplete message")
    try:
        return json.loads(body.decode("utf-8"))
    except (ValueError, RecursionError):
        raise BadRequest("the message is not valid JSON") from None


# --- validation -------------------------------------------------------------


def _matches(value: object, pattern: str, limit: int) -> bool:
    return isinstance(value, str) and len(value) <= limit and bool(re.fullmatch(pattern, value))


def _valid_check(check: object) -> bool:
    return (
        isinstance(check, dict)
        and set(check) == CHECK_KEYS
        and isinstance(check["ok"], bool)
        and all(
            isinstance(check[key], str) and len(check[key]) <= limit
            for key, limit in CHECK_TEXT.items()
        )
    )


def parse_request(message: object) -> tuple[str, str, str, list[dict]]:
    """(type, d, user agent, teams) of a well-formed request; else refused."""
    if not isinstance(message, dict):
        raise BadRequest("the request is not an object")
    kind = message.get("type")
    if kind == "ping" and set(message) == {"type"}:
        return "ping", "", "", []
    if kind != "tokens":
        raise BadRequest("unknown request")
    version = message.get("version")
    if type(version) is not int or version != VERSION:
        raise BadRequest(RELOAD_EXTENSION)
    if set(message) != REQUEST_KEYS:
        raise BadRequest("unknown request")
    d, teams, user_agent = message["d"], message["teams"], message["user_agent"]
    # Printable ASCII without space or ";": it goes into a Cookie header.
    if not _matches(d, r"[!-:<-~]+", MAX_D):
        raise BadRequest("the d cookie is missing or malformed")
    # It goes into the service's plist and into a request header.
    if not (
        _matches(user_agent, r"[ -~]+", MAX_USER_AGENT)
        and "Mozilla/5.0" in user_agent
        and user_agent == user_agent.strip()
    ):
        raise BadRequest("the user agent is missing or malformed")
    if not isinstance(teams, list) or len(teams) > MAX_TEAMS:
        raise BadRequest(f"teams must be a list of at most {MAX_TEAMS}")
    seen: set[str] = set()
    for team in teams:
        if not isinstance(team, dict) or set(team) != TEAM_KEYS:
            raise BadRequest("a team must have exactly id, name, domain, token and check")
        if not _matches(team["id"], r"[TE][A-Z0-9]+", 32) or team["id"] in seen:
            raise BadRequest("a team id is malformed or repeated")
        if not isinstance(team["name"], str) or len(team["name"]) > MAX_NAME:
            raise BadRequest("a team name is malformed")
        domain = team["domain"]
        # "" means unknown.
        if domain != "" and not (rt.valid_domain(domain) and len(domain) <= MAX_DOMAIN):
            raise BadRequest("a team domain is malformed")
        if not _matches(team["token"], r"xoxc-[A-Za-z0-9-]+", MAX_TOKEN):
            raise BadRequest("a team token is malformed")
        if not _valid_check(team["check"]):
            raise BadRequest("a team check is malformed")
        seen.add(team["id"])
    return "tokens", d, user_agent, teams


# --- the refresh ------------------------------------------------------------


def refresh(d: str, user_agent: str, teams: list[dict], scrub: Scrubber) -> dict:
    path = rt.service_workspaces_file()
    data = rt.load_workspaces(path)
    for entry in data["workspaces"]:
        for key, value in entry.items():
            if key.endswith("_token"):
                scrub.add(value)
    settings_path = rt.config_dir() / "token-refresh.json"
    settings = rt.load_settings(settings_path)
    mapping = settings["workspaces"]

    by_id = {t["id"]: t for t in teams}
    used: set[str] = set()
    results: dict[str, dict] = {}
    updates: dict[str, tuple[str, str]] = {}
    domains: dict[str, str] = {}

    def result(name: str, team: object, status: str, detail: object = "") -> None:
        results[name] = {
            "workspace": scrub(name, 80),
            "team": scrub(team, 80),
            "status": status,
            "detail": scrub(detail),
        }

    for entry in data["workspaces"]:
        name = entry["name"]
        known = mapping.get(name, {})
        team_id = known.get("team_id")
        if isinstance(team_id, str) and team_id:
            used.add(team_id)
        else:
            team_id = ""
        if not entry.get("xoxc_token"):
            continue
        if not team_id:
            result(name, "", "invalid", f"no Slack team is set for this workspace in {settings_path}")
            continue
        team = by_id.get(team_id)
        if team is None:
            result(name, known.get("domain") or team_id, "not_signed_in")
            continue
        check = team["check"]
        # Scrubbed before auth_problem shortens them.
        problem = rt.auth_problem(
            {**check, "team_id": scrub(check["team_id"]), "error": scrub(check["error"])},
            team_id,
        )
        if problem:
            result(name, team["name"], "invalid", f"the check in Chrome failed: {problem}")
            continue
        updates[name] = (team["token"], d)
        if team["domain"]:
            domains[name] = team["domain"]
        result(name, check["team"] or team["name"], "updated")

    user_agent_updated = False
    if updates:
        save_tokens(path, settings_path, settings, updates, domains, scrub)
        user_agent_updated = restart(user_agent, list(updates), results, scrub)

    return {
        "ok": True,
        "user_agent_updated": user_agent_updated,
        "results": list(results.values()),
        "unused_teams": [
            {"name": scrub(t["name"], 80), "domain": scrub(t["domain"], MAX_DOMAIN)}
            for t in teams
            if t["id"] not in used
        ],
    }


def save_tokens(path, settings_path, settings, updates, domains, scrub) -> None:
    """Write the accepted tokens and the domains they came with."""
    backup = rt.save_tokens(path, updates)
    log(scrub, f"saved {', '.join(updates)} to {path}, old file at {backup}")

    changed = False
    for name, domain in domains.items():
        if settings["workspaces"][name].get("domain") != domain:
            settings["workspaces"][name]["domain"] = domain
            changed = True
    if changed:
        try:
            rt.save_settings(settings_path, settings)
        except (OSError, rt.Fail) as e:  # the tokens are saved; go on
            log(scrub, f"could not update {settings_path}: {scrub(e)}")


def restart(user_agent: str, names: list[str], results, scrub) -> bool:
    """Give the service the browser's user agent, restart it and record the
    outcome. True when the user agent was changed."""

    def set_all(status: str, detail: object) -> None:
        for name in names:
            results[name].update(status=status, detail=scrub(detail))

    if not rt.plist_path().is_file():
        set_all("updated", "the service is not installed, so nothing was restarted")
        return False
    try:
        changed, ua_changed = rt.sync_user_agent(user_agent)
    except Exception as e:
        # Starting with another user agent could end the browser's session.
        set_all("failed_to_start", f"not restarted, the user agent could not be set: {e}")
        return False
    if ua_changed:
        log(scrub, "the service's user agent now matches Chrome")
    try:
        status, log_file = rt.restart_service(names, reload=changed)
    except Exception as e:
        set_all("failed_to_start", e)
        return ua_changed
    for name in names:
        kind, error = status.get(name, ("", ""))
        if kind == "ready":
            results[name].update(status="updated_and_working")
        elif kind == "failed":
            results[name].update(status="failed_to_start", detail=scrub(error))
        elif kind == "retrying":
            results[name].update(
                status="failed_to_start", detail=scrub(f"the server is still retrying: {error}")
            )
        else:
            results[name]["detail"] = scrub(
                f"the server did not say it is ready within {rt.RESTART_WAIT_SECONDS} s, "
                f"see {log_file}"
            )
    return ua_changed


def handle(message: object, scrub: Scrubber) -> dict:
    kind, d, user_agent, teams = parse_request(message)
    if kind == "ping":
        return {"ok": True, "version": VERSION}
    scrub.add(d)
    for team in teams:
        scrub.add(team["token"])
    log(scrub, f"tokens request with {len(teams)} team(s)")
    response = refresh(d, user_agent, teams, scrub)
    for r in response["results"]:
        log(scrub, f"{r['workspace']}: {r['status']} {r['detail']}".rstrip())
    return response


def serve(stdin, stdout) -> int:
    """Answer one request."""
    scrub = Scrubber()
    try:
        message = read_message(stdin)
        if message is None:
            return 0
        response = handle(message, scrub)
    except Exception as e:  # no traceback: it could quote a secret
        expected = isinstance(e, (BadRequest, rt.Fail))
        error = scrub(e if expected else f"{type(e).__name__}: {e}")
        log(scrub, f"error: {error}")
        response = {"ok": False, "error": error}
    try:
        stdout.write(encode_message(response))
        stdout.flush()
    except OSError as e:  # the extension went away
        log(scrub, f"could not send the answer: {type(e).__name__}")
        return 1
    return 0


def claim_stdout():
    """Keep the real stdout for protocol frames; send all other output away."""
    sys.stdout.flush()
    frames = os.fdopen(os.dup(1), "wb")
    null = os.open(os.devnull, os.O_WRONLY)
    os.dup2(null, 1)
    os.close(null)
    return frames


def main() -> int:
    # Chrome passes the caller's origin as an argument; allowed_origins in the
    # host manifest already limits who can start this.
    return serve(sys.stdin.buffer, claim_stdout())


if __name__ == "__main__":
    sys.exit(main())
