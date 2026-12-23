#!/usr/bin/env python3
"""Chrome native messaging host for the "Slack MCP tokens" extension.

Requests: "list" gives the configured workspaces and how the server last
started them. "apply" carries the d cookie, the browser's user agent and the
teams the user picked, each with the result of an auth.test that the extension
made inside the browser. This host never calls Slack: it updates, adds or moves
workspaces, gives the local service the same user agent and restarts it. Chrome
starts it through the wrapper that scripts/install_token_helper.sh writes, one
request per launch.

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

VERSION = 3  # of the request; an older extension sends 2, or none
MAX_MESSAGE = 1 << 20
MAX_TEAMS = 50
MAX_D = 4096
MAX_TOKEN = 1024
MAX_NAME = 200
MAX_DOMAIN = 100
MAX_USER_AGENT = 512

APPLY_KEYS = {"type", "version", "d", "user_agent", "items"}
ITEM_KEYS = {"team", "action", "name"}
ACTIONS = ("update", "add", "move")
# The same rule as workspaceNamePattern in pkg/provider/workspaces.go.
NAME_PATTERN = r"[a-z0-9][a-z0-9_-]{0,31}"
TEAM_ID_PATTERN = r"[TE][A-Z0-9]+"
TEAM_KEYS = {"id", "name", "domain", "token", "check"}
# The text fields of a team's check, with their longest length; and "ok".
CHECK_TEXT = {"team_id": 32, "team": MAX_NAME, "user": MAX_NAME, "error": 200}
CHECK_KEYS = {"ok", *CHECK_TEXT}
RELOAD_EXTENSION = (
    "the extension is out of date: reload it in chrome://extensions, "
    "then open it again"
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


def _check_team(team: object) -> None:
    if not isinstance(team, dict) or set(team) != TEAM_KEYS:
        raise BadRequest("a team must have exactly id, name, domain, token and check")
    if not _matches(team["id"], TEAM_ID_PATTERN, 32):
        raise BadRequest("a team id is malformed")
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


def parse_request(message: object) -> dict:
    """The message, when its shape is right; anything else is refused."""
    if not isinstance(message, dict):
        raise BadRequest("the request is not an object")
    kind = message.get("type")
    if kind == "ping" and set(message) == {"type"}:
        return message
    version = message.get("version")
    if type(version) is not int or version != VERSION:
        raise BadRequest(RELOAD_EXTENSION)
    if kind == "list" and set(message) == {"type", "version"}:
        return message
    if kind != "apply" or set(message) != APPLY_KEYS:
        raise BadRequest("unknown request")
    d, items, user_agent = message["d"], message["items"], message["user_agent"]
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
    if not isinstance(items, list) or not 0 < len(items) <= MAX_TEAMS:
        raise BadRequest(f"items must be a list of 1 to {MAX_TEAMS}")
    for item in items:
        if not isinstance(item, dict) or set(item) != ITEM_KEYS:
            raise BadRequest("an item must have exactly team, action and name")
        if item["action"] not in ACTIONS:
            raise BadRequest("an action must be update, add or move")
        if not isinstance(item["name"], str) or len(item["name"]) > MAX_NAME:
            raise BadRequest("a workspace name is malformed")
        _check_team(item["team"])
    return message


# --- the configured workspaces ----------------------------------------------


def load_config(scrub: Scrubber) -> tuple[Path, dict, Path, dict]:
    """(workspaces file, its data, mapping file, its data)."""
    path = rt.service_workspaces_file()
    data = rt.load_workspaces(path)
    for entry in data["workspaces"]:
        for key, value in entry.items():
            if key.endswith("_token"):
                scrub.add(value)
    settings_path = rt.config_dir() / "token-refresh.json"
    return path, data, settings_path, rt.load_settings(settings_path)


def mapped_team(mapping: dict, name: str) -> str:
    team_id = mapping.get(name, {}).get("team_id")
    return team_id if _matches(team_id, TEAM_ID_PATTERN, 32) else ""


def list_workspaces(scrub: Scrubber) -> dict:
    """The configured workspaces, without tokens, and how they last started."""
    _, data, _, settings = load_config(scrub)
    mapping = settings["workspaces"]
    try:
        states, unread = rt.log_states(rt.service_log_path()), ""
    except OSError:
        states, unread = {}, "the server log cannot be read"

    try:
        users = rt.log_users(rt.service_log_path())
    except OSError:
        users = {}

    workspaces = []
    for entry in data["workspaces"]:
        name = entry["name"]
        domain = mapping.get(name, {}).get("domain")
        state, error = states.get(name, ("", ""))
        if state == "ready":
            status, detail = "working", ""
        elif state == "failed":
            status, detail = "failed", error
        elif state == "retrying":
            status, detail = "failed", f"the server is still retrying: {error}"
        elif state == "authenticated":
            status, detail = "unknown", "signed in, not reported ready yet"
        else:
            status, detail = "unknown", unread
        team_id = mapped_team(mapping, name)
        # Who the server last signed in as, unless that was in another team.
        signed_in_team, user = users.get(name, ("", ""))
        workspaces.append({
            "name": scrub(name, 80),
            "team_id": team_id or None,
            "user": scrub(user, 100) if signed_in_team == team_id else "",
            "domain": domain if rt.valid_domain(domain) else None,
            "status": status,
            "detail": scrub(detail),
        })
    default = data.get("default_workspace")
    return {
        "ok": True,
        "workspaces": workspaces,
        "default_workspace": scrub(default, 80) if isinstance(default, str) else "",
    }


# --- apply ------------------------------------------------------------------


def find_problems(items: list[dict], data: dict, mapping: dict, scrub: Scrubber) -> list[str]:
    """Why the request cannot be applied; [] when it can."""
    entries = {w["name"]: w for w in data["workspaces"]}
    problems: list[str] = []
    names: set[str] = set()
    team_ids: set[str] = set()
    for item in items:
        action, name, team = item["action"], item["name"], item["team"]
        label = scrub(name, 40)
        team_label = scrub(team["name"], 80) or team["id"]
        if name in names:
            problems.append(f"the name {label} is picked twice")
        if team["id"] in team_ids:
            problems.append(f"the Slack workspace {team_label} is picked twice")
        names.add(name)
        team_ids.add(team["id"])

        check = team["check"]
        # Scrubbed before auth_problem shortens them.
        failed = rt.auth_problem(
            {**check, "team_id": scrub(check["team_id"]), "error": scrub(check["error"])},
            team["id"],
        )
        if failed:
            problems.append(f"{label}: the check in Chrome failed: {failed}")

        used_by = [n for n in mapping if mapped_team(mapping, n) == team["id"]]
        if action == "update":
            if name not in entries:
                problems.append(f"{label}: there is no such workspace")
            elif mapped_team(mapping, name) != team["id"]:
                problems.append(f"{label}: {team_label} is not the Slack workspace it points to")
        elif action == "add":
            if not re.fullmatch(NAME_PATTERN, name):
                problems.append(
                    f'"{label}" is not a valid name: use lower-case letters, digits, "-" and '
                    '"_", at most 32, starting with a letter or digit'
                )
            elif name in entries or name in mapping:
                problems.append(f"{label}: this name is already taken")
            if used_by:
                problems.append(f"{team_label} is already used by {scrub(used_by[0], 40)}")
        else:  # move
            others = [n for n in used_by if n != name]
            if name not in entries:
                problems.append(f"{label}: there is no such workspace")
            elif any(entries[name].get(key) for key in ("xoxp_token", "xoxb_token")):
                # The server signs in with that token first, so the workspace
                # would stay where it is.
                problems.append(
                    f"{label}: it has an OAuth token, which decides its Slack workspace. For the "
                    "same Slack workspace, map the name to it in token-refresh.json and open "
                    "this again"
                )
            if others:
                problems.append(f"{team_label} is already used by {scrub(others[0], 40)}")
    return list(dict.fromkeys(problems))


def save(path, settings_path, settings, d: str, items: list[dict], scrub) -> None:
    """Write the workspaces file and the mapping: both, or neither."""
    updates = {item["name"]: (item["team"]["token"], d) for item in items}
    added = [item["name"] for item in items if item["action"] == "add"]
    mapping = settings["workspaces"]
    before = json.dumps(mapping, sort_keys=True)
    for item in items:
        name, team = item["name"], item["team"]
        known = dict(mapping.get(name, {}))
        if known.get("team_id") != team["id"]:
            known.pop("domain", None)  # it was another team's
        known["team_id"] = team["id"]
        if team["domain"]:
            known["domain"] = team["domain"]
        mapping[name] = known

    backup = rt.save_tokens(path, updates, added)
    if json.dumps(mapping, sort_keys=True) != before:
        try:
            rt.save_settings(settings_path, settings)
        except (OSError, rt.Fail) as e:
            # What matters comes first: a long error text is cut at the end.
            try:
                rt.restore_backup(backup, path)
            except OSError as again:
                raise rt.Fail(
                    f"the old workspaces file is at {backup}. The new one is in place but the "
                    f"mapping was not written, and the old one could not be put back ({again}; {e})"
                ) from None
            raise rt.Fail(f"nothing was changed, could not write {settings_path}: {e}") from None
    try:
        rt.prune_backups(path, backup)
    except OSError as e:
        log(scrub, f"could not delete old backups: {scrub(e)}")
    done = ", ".join(f"{item['action']} {item['name']}" for item in items)
    log(scrub, f"saved ({done}) to {path}, old file at {backup}")


def apply(d: str, user_agent: str, items: list[dict], scrub: Scrubber) -> dict:
    # A missing file is reported as such, before a lock file is made next to it.
    rt.load_workspaces(rt.service_workspaces_file())
    with rt.FileLock(rt.service_workspaces_file()) as lock:
        return locked_apply(d, user_agent, items, scrub, lock)


def locked_apply(d: str, user_agent: str, items: list[dict], scrub: Scrubber, lock) -> dict:
    path, data, settings_path, settings = load_config(scrub)
    problems = find_problems(items, data, settings["workspaces"], scrub)
    if problems:
        return {"ok": False, "error": "nothing was changed", "problems": problems}
    save(path, settings_path, settings, d, items, scrub)

    results = {
        item["name"]: {
            "workspace": scrub(item["name"], 80),
            "team": scrub(item["team"]["check"]["team"] or item["team"]["name"], 80),
            "action": item["action"],
            "status": "updated",
            "detail": "",
        }
        for item in items
    }
    user_agent_updated = restart(user_agent, list(results), results, scrub, lock.release)
    return {
        "ok": True,
        "user_agent_updated": user_agent_updated,
        "results": list(results.values()),
    }


def restart(user_agent: str, names: list[str], results, scrub, restarted) -> bool:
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
        status, log_file = rt.restart_service(names, reload=changed, restarted=restarted)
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
    request = parse_request(message)
    if request["type"] == "ping":
        return {"ok": True, "version": VERSION}
    if request["type"] == "list":
        return list_workspaces(scrub)
    d, items = request["d"], request["items"]
    scrub.add(d)
    for item in items:
        scrub.add(item["team"]["token"])
    log(scrub, f"apply request with {len(items)} item(s)")
    response = apply(d, request["user_agent"], items, scrub)
    for problem in response.get("problems", []):
        log(scrub, f"refused: {problem}")
    for r in response.get("results", []):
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
