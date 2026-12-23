"""Tests for token_host.py. They use temp dirs and fakes only: no Slack, no
launchd, and nothing under the real home folder. PlistBuddy and plutil are the
real ones, on plists in the temp home.

Run: uv run --with pytest pytest scripts/ -q
"""

import fcntl
import io
import json
import os
import plistlib
import socket
import stat
import struct
import subprocess
import sys
import threading
import urllib.parse
from pathlib import Path

import pytest

import refresh_tokens as rt
import token_host as th

HERE = Path(__file__).resolve().parent
REAL_RESTART = rt.restart_service

D = "xoxd-new%2Fcookie%2Bvalue%3D%3D"
D_OLD = "xoxd-old%2Fcookie%3D%3D"
TOKEN_1 = "xoxc-111-222-aaaabbbb"
TOKEN_2 = "xoxc-333-444-ccccdddd"
TOKEN_3 = "xoxc-555-666-eeeeffff"
SECRETS = (D, D_OLD, "new/cookie+value", "aaaabbbb", "ccccdddd", "eeeeffff", "oldsecret")
UA = (
    "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 "
    "(KHTML, like Gecko) Chrome/141.0.0.0 Safari/537.36"
)
OLD_UA = UA.replace("Chrome/141", "Chrome/140")


@pytest.fixture(autouse=True)
def temp_home(tmp_path, monkeypatch):
    home = tmp_path / "home"
    home.mkdir()
    monkeypatch.setenv("HOME", str(home))
    # Never the real launchd, whatever a test does.
    monkeypatch.setattr(rt, "restart_service", lambda *a, **k: pytest.fail("restart"))
    monkeypatch.setattr(rt, "launchctl", lambda *a: pytest.fail("launchctl"))
    monkeypatch.setattr(rt, "spawn_restart", lambda *a: pytest.fail("spawn"))
    # Nothing may reach the network from this process.
    monkeypatch.setattr(socket.socket, "connect", lambda *a: pytest.fail("network"))
    monkeypatch.setattr(socket, "getaddrinfo", lambda *a, **k: pytest.fail("network"))
    return home


def check_of(team_id, ok=True, error="", name=None):
    """What the extension reports after its auth.test in the browser."""
    return {
        "ok": ok,
        "team_id": team_id if ok else "",
        "team": name or (f"Team {team_id}" if ok else ""),
        "user": "me" if ok else "",
        "error": error,
    }


def team(team_id, token, name="Arca", domain="arca", check=None):
    return {
        "id": team_id, "name": name, "domain": domain, "token": token,
        "check": check_of(team_id) if check is None else check,
    }


def item(action, name, the_team):
    return {"team": the_team, "action": action, "name": name}


def request(*items, d=D, user_agent=UA):
    return {
        "type": "apply", "version": 3, "d": d, "user_agent": user_agent, "items": list(items)
    }


LIST = {"type": "list", "version": 3}


def workspaces():
    return {
        "workspaces": [
            {"name": "hw", "xoxc_token": "xoxc-oldsecret-hw", "xoxd_token": D_OLD},
            {"name": "pro", "xoxc_token": "xoxc-oldsecret-pro", "xoxd_token": D_OLD},
            {"name": "bot", "xoxb_token": "xoxb-oldsecret"},
        ]
    }


def setup(mapping):
    """The default workspaces file and settings in the temp home."""
    rt.private_dir(rt.config_dir())
    path = rt.config_dir() / "workspaces.json"
    path.write_text(json.dumps(workspaces()))
    os.chmod(path, 0o600)
    rt.save_settings(rt.config_dir() / "token-refresh.json", {"workspaces": mapping})
    return path


def server_log():
    return rt.home() / "server.log"


def install_plist(**env):
    """A service plist in the temp home. env overrides EnvironmentVariables."""
    rt.plist_path().parent.mkdir(parents=True, exist_ok=True)
    variables = {"SLACK_MCP_API_KEY": "keep-this-key", **env}
    rt.plist_path().write_bytes(plistlib.dumps({
        "Label": rt.LABEL,
        "EnvironmentVariables": variables,
        "StandardOutPath": str(server_log()),
    }))
    os.chmod(rt.plist_path(), 0o600)


def plist_env():
    return plistlib.loads(rt.plist_path().read_bytes())["EnvironmentVariables"]


MAPPING = {"hw": {"team_id": "T1", "domain": "old"}, "pro": {"team_id": "T2", "domain": "proc"}}


def exchange(message):
    """One request through serve(); checks that nothing secret comes out."""
    out = io.BytesIO()
    assert th.serve(io.BytesIO(th.encode_message(message)), out) == 0
    raw = out.getvalue()
    response = th.read_message(io.BytesIO(raw))
    assert len(raw) == 4 + struct.unpack("<I", raw[:4])[0]
    log = th.log_path().read_text() if th.log_path().exists() else ""
    body = raw[4:].decode()
    for secret in SECRETS:
        assert secret not in body
        assert secret not in log
    assert "xox" not in body and "xox" not in log
    return response


def by_workspace(response):
    return {r["workspace"]: r for r in response["results"]}


ARCA = team("T1", TOKEN_1)  # mapped to hw
PROC = team("T2", TOKEN_2, "Procedure", "procedure-tech")  # mapped to pro
NEW = team("T3", TOKEN_3, "Other", "other")  # not mapped
HW = item("update", "hw", ARCA)


def stored():
    """The workspaces file and the mapping, as they are now."""
    path = rt.config_dir() / "workspaces.json"
    settings = rt.load_settings(rt.config_dir() / "token-refresh.json")
    return json.loads(path.read_text()), settings["workspaces"]


def snapshot():
    """Every file under the temp home, without the helper's log and the lock."""
    home = rt.home()
    return {
        str(f.relative_to(home)): f.read_bytes()
        for f in home.rglob("*")
        if f.is_file() and f != th.log_path() and f.suffix != ".lock"
    }


# --- framing ----------------------------------------------------------------


def test_framing_round_trip():
    message = {"type": "ping", "text": "né ✓"}
    raw = th.encode_message(message)
    assert struct.unpack("<I", raw[:4])[0] == len(raw) - 4
    stream = io.BytesIO(raw + th.encode_message([1]))
    assert th.read_message(stream) == message
    assert th.read_message(stream) == [1]
    assert th.read_message(stream) is None


@pytest.mark.parametrize("raw, why", [
    (struct.pack("<I", th.MAX_MESSAGE + 1), "too large"),
    (b"\x01\x00", "incomplete"),
    (struct.pack("<I", 10) + b"{}", "incomplete"),
    (struct.pack("<I", 1) + b"{", "not valid JSON"),
    (struct.pack("<I", 1) + b"\xff", "not valid JSON"),
])
def test_bad_frames_are_refused(raw, why):
    with pytest.raises(th.BadRequest, match=why):
        th.read_message(io.BytesIO(raw))


def test_an_oversized_message_gets_an_error_answer():
    out = io.BytesIO()
    th.serve(io.BytesIO(struct.pack("<I", th.MAX_MESSAGE + 1)), out)
    answer = th.read_message(io.BytesIO(out.getvalue()))
    assert answer == {"ok": False, "error": "the message is too large"}


def test_ping():
    assert exchange({"type": "ping"}) == {"ok": True, "version": 3}


# --- validation -------------------------------------------------------------


def without(mapping, key):
    return {k: v for k, v in mapping.items() if k != key}


def with_team(**changes):
    return request({**HW, "team": {**ARCA, **changes}})


def checked(**changes):
    return with_team(check={**ARCA["check"], **changes})


@pytest.mark.parametrize("message", [
    [],
    {},
    {"type": "other", "version": 3},
    {"type": "ping", "extra": 1},
    {**LIST, "extra": 1},
    {"type": "tokens", "version": 3, "d": D, "user_agent": UA, "teams": [ARCA]},
    {**request(HW), "extra": 1},
    without(request(HW), "user_agent"),
    request(HW, d=""),
    request(HW, d=5),
    request(HW, d="a;b"),
    request(HW, d="a b"),
    request(HW, d="a\r\nX: y"),
    request(HW, d="é"),
    request(HW, d="x" * (th.MAX_D + 1)),
    request(HW, user_agent=""),
    request(HW, user_agent=None),
    request(HW, user_agent="curl/8.1"),
    request(HW, user_agent=UA + "\n"),
    request(HW, user_agent=UA + " é"),
    request(HW, user_agent=" " + UA),
    request(HW, user_agent=UA + "x" * (th.MAX_USER_AGENT - len(UA) + 1)),
    request(),
    {**request(HW), "items": {}},
    request(*[HW] * (th.MAX_TEAMS + 1)),
    request("hw"),
    request(without(HW, "action")),
    request({**HW, "extra": 1}),
    request({**HW, "action": "delete"}),
    request({**HW, "action": None}),
    request({**HW, "name": None}),
    request({**HW, "name": "x" * 201}),
    request({**HW, "team": "T1"}),
    request({**HW, "team": without(ARCA, "check")}),
    with_team(url="https://x"),
    with_team(id="U1"),
    with_team(id="T1\n"),
    with_team(id=1),
    with_team(name=None),
    with_team(name="x" * 201),
    with_team(domain="evil.com/"),
    with_team(domain=None),
    with_team(token="xoxp-1"),
    with_team(token="xoxc-1 2"),
    with_team(token="xoxc-" + "1" * th.MAX_TOKEN),
    with_team(check=None),
    with_team(check=without(ARCA["check"], "error")),
    checked(extra=1),
    checked(ok="true"),
    checked(ok=1),
    checked(team_id=None),
    checked(team_id="T" * 33),
    checked(team=5),
    checked(team="x" * 201),
    checked(user="x" * 201),
    checked(error="x" * 201),
    checked(error={"a": 1}),
])
def test_bad_requests_are_refused(message):
    setup(MAPPING)
    install_plist()
    before = snapshot()
    response = exchange(message)
    assert response["ok"] is False and response["error"]
    assert snapshot() == before


@pytest.mark.parametrize("message", [
    {"type": "tokens", "d": D, "teams": [without(ARCA, "check")]},  # version 1
    {"type": "tokens", "version": 2, "d": D, "user_agent": UA, "teams": [ARCA]},
    without(request(HW), "version"),
    {**request(HW), "version": 2},
    {**request(HW), "version": 4},
    {**request(HW), "version": "3"},
    {**request(HW), "version": 3.0},
    {"type": "list"},
    {"type": "list", "version": 2},
])
def test_another_version_is_told_to_reload(message):
    setup(MAPPING)
    before = snapshot()
    response = exchange(message)
    assert response["ok"] is False and "reload it in chrome://extensions" in response["error"]
    assert snapshot() == before


def test_limits_are_inclusive_and_an_unknown_domain_is_allowed():
    check = {"ok": True, "team_id": "T" * 32, "team": "x" * 200, "user": "x" * 200,
             "error": "x" * 200}
    items = [item("add", f"w{i}", team(f"T{i}", TOKEN_1, domain="", check=check))
             for i in range(th.MAX_TEAMS)]
    long_ua = UA + "x" * (th.MAX_USER_AGENT - len(UA))
    message = request(*items, d="x" * th.MAX_D, user_agent=long_ua)
    assert th.parse_request(message) == message


def test_the_name_rule_is_the_servers():
    source = (HERE.parent / "pkg" / "provider" / "workspaces.go").read_text()
    assert f"regexp.MustCompile(`^{th.NAME_PATTERN}$`)" in source


def test_the_helper_cannot_call_slack():
    for name in ("token_host.py", "refresh_tokens.py"):
        source = (HERE / name).read_text()
        for module in ("urllib.request", "http.client", "socket", "requests", "api/auth.test"):
            assert module not in source, (name, module)


# --- list -------------------------------------------------------------------


def signed_in(workspace, team_id, user):
    return {"message": "Authenticated to Slack", "workspace": workspace, "team_id": team_id,
            "user": user}


def test_list_keeps_the_user_of_an_earlier_start():
    setup(MAPPING)
    write_log(
        signed_in("hw", "T1", "first"),
        signed_in("hw", "T1", "braj"),
        {"message": "Creating HTTP server"},
        {"message": "Workspace is unavailable", "workspace": "hw", "error": "invalid_auth"},
    )
    assert exchange(LIST)["workspaces"][0]["user"] == "braj"


def write_log(*lines):
    rt.default_log_path().parent.mkdir(parents=True, exist_ok=True)
    rt.default_log_path().write_text("".join(json.dumps(x) + "\n" for x in lines))


def test_list_gives_the_workspaces_without_tokens():
    path = setup({**MAPPING, "gone": {"team_id": "T9"}})
    data = {"default_workspace": "pro", **workspaces()}
    path.write_text(json.dumps(data))
    write_log(
        signed_in("hw", "T1", "old-user"),
        signed_in("pro", "T9", "another-team"),  # not the team it points to now
        {"message": "Workspace is fully ready", "workspace": "bot"},  # before this start
        {"message": "Creating HTTP server"},
        signed_in("hw", "T1", "braj"),
        {"message": "Workspace is fully ready", "workspace": "hw"},
        {"message": "Workspace is unavailable", "workspace": "pro",
         "error": f"invalid_auth {TOKEN_2}"},
    )
    before = snapshot()
    assert exchange(LIST) == {
        "ok": True,
        "default_workspace": "pro",
        "workspaces": [
            {"name": "hw", "team_id": "T1", "user": "braj", "domain": "old",
             "status": "working", "detail": ""},
            {"name": "pro", "team_id": "T2", "user": "", "domain": "proc", "status": "failed",
             "detail": "invalid_auth <redacted>"},
            {"name": "bot", "team_id": None, "user": "", "domain": None, "status": "unknown",
             "detail": ""},
        ],
    }
    assert snapshot() == before


@pytest.mark.parametrize("message, status, detail", [
    ("Authenticated to Slack", "unknown", "signed in, not reported ready yet"),
    ("Workspace did not start, retrying in the background", "failed", "still retrying: boom"),
])
def test_list_states(message, status, detail):
    setup(MAPPING)
    write_log({"message": message, "workspace": "hw", "error": "boom"})
    hw = exchange(LIST)["workspaces"][0]
    assert hw["status"] == status and detail in hw["detail"]


def test_list_without_a_log_or_a_mapping():
    setup({})
    rt.config_dir().joinpath("token-refresh.json").unlink()
    response = exchange(LIST)
    assert response["default_workspace"] == ""
    assert [w["team_id"] for w in response["workspaces"]] == [None, None, None]
    assert {w["status"] for w in response["workspaces"]} == {"unknown"}
    assert response["workspaces"][0]["detail"] == "the server log cannot be read"


# --- apply ------------------------------------------------------------------


def test_update_replaces_only_that_workspaces_tokens():
    path = setup(MAPPING)
    response = exchange(request(HW))
    assert response["user_agent_updated"] is False
    result = by_workspace(response)["hw"]
    assert (result["status"], result["action"], result["team"]) == ("updated", "update", "Team T1")
    assert "not installed" in result["detail"]  # restart skipped: no plist
    assert set(by_workspace(response)) == {"hw"}

    data, mapping = stored()
    hw = data["workspaces"][0]
    assert (hw["xoxc_token"], hw["xoxd_token"]) == (TOKEN_1, D)
    assert data["workspaces"][1:] == workspaces()["workspaces"][1:]
    assert mapping == {"hw": {"team_id": "T1", "domain": "arca"}, "pro": MAPPING["pro"]}
    assert len(list(path.parent.glob("workspaces.json.bak-*"))) == 1
    assert stat.S_IMODE(os.stat(path).st_mode) == 0o600
    assert stat.S_IMODE(os.stat(th.log_path()).st_mode) == 0o600
    assert "saved (update hw)" in th.log_path().read_text()


def test_add_appends_a_workspace_and_maps_it():
    path = setup(MAPPING)
    data = {"default_workspace": "pro", **workspaces(), "extra": {"keep": True}}
    path.write_text(json.dumps(data))
    response = exchange(request(item("add", "other-2", NEW)))
    assert by_workspace(response)["other-2"]["action"] == "add"

    new, mapping = stored()
    assert new["workspaces"][:3] == data["workspaces"]
    assert new["workspaces"][3] == {"name": "other-2", "xoxc_token": TOKEN_3, "xoxd_token": D}
    assert list(new) == list(data)
    assert (new["default_workspace"], new["extra"]) == ("pro", {"keep": True})
    assert mapping == {**MAPPING, "other-2": {"team_id": "T3", "domain": "other"}}
    assert stat.S_IMODE(os.stat(rt.config_dir() / "token-refresh.json").st_mode) == 0o600


def test_add_without_a_mapping_file_or_a_domain():
    setup({})
    rt.config_dir().joinpath("token-refresh.json").unlink()
    exchange(request(item("add", "a" * 32, team("T3", TOKEN_3, domain=""))))
    data, mapping = stored()
    assert data["workspaces"][-1]["name"] == "a" * 32
    assert mapping == {"a" * 32: {"team_id": "T3"}}


@pytest.mark.parametrize("domain", ["other", ""])
def test_move_points_a_workspace_to_another_team(domain):
    setup(MAPPING)
    moved = team("T3", TOKEN_3, "Other", domain)
    assert by_workspace(exchange(request(item("move", "hw", moved))))["hw"]["action"] == "move"
    data, mapping = stored()
    assert data["workspaces"][0] == {"name": "hw", "xoxc_token": TOKEN_3, "xoxd_token": D}
    assert data["workspaces"][1:] == workspaces()["workspaces"][1:]
    # the old team's domain goes with the old team
    assert mapping["hw"] == ({"team_id": "T3", "domain": domain} if domain else {"team_id": "T3"})


def test_move_onto_a_workspace_that_has_no_mapping():
    setup({})
    exchange(request(item("move", "pro", NEW)))
    assert stored()[1] == {"pro": {"team_id": "T3", "domain": "other"}}


def test_several_items_at_once_keep_the_order():
    setup({"hw": MAPPING["hw"]})
    exchange(request(
        item("add", "zed", NEW), HW, item("move", "pro", PROC),
        item("add", "abc", team("T4", TOKEN_3)),
    ))
    data, mapping = stored()
    assert [w["name"] for w in data["workspaces"]] == ["hw", "pro", "bot", "zed", "abc"]
    assert set(mapping) == {"hw", "pro", "zed", "abc"}


def failed(team_id="T1", **changes):
    return team(team_id, TOKEN_1, check={**check_of(team_id), **changes})


OAUTH = item("move", "bot", NEW)


@pytest.mark.parametrize("items, problem", [
    *[([item("add", name, NEW)], "is not a valid name")
      for name in ("", "Arca", "-a", "_a", "a b", "a.b", "a\n", "é", "a" * 33)],
    ([item("add", "hw", NEW)], "this name is already taken"),
    ([item("add", "stale", NEW)], "this name is already taken"),  # in the mapping only
    ([item("add", "new", ARCA)], "Arca is already used by hw"),
    ([item("add", "new", team("T8", TOKEN_1))], "is already used by stale"),
    ([item("move", "pro", ARCA)], "Arca is already used by hw"),
    ([item("move", "nope", NEW)], "nope: there is no such workspace"),
    ([OAUTH], "it has an OAuth token"),
    ([item("update", "nope", ARCA)], "nope: there is no such workspace"),
    ([item("update", "pro", ARCA)], "not the Slack workspace it points to"),
    ([item("update", "hw", NEW)], "not the Slack workspace it points to"),
    ([item("update", "hw", failed(ok=False, error="invalid_auth"))], "failed: invalid_auth"),
    ([item("update", "hw", failed(ok=False))], "failed: not ok"),
    ([item("update", "hw", failed(team_id="T9") | {"check": check_of("T9")})],
     "not the Slack workspace"),
    ([item("update", "hw", failed("T1") | {"check": check_of("T9")})], "another team"),
    ([item("add", "new", team("T3", TOKEN_3, check=check_of("T3", ok=False, error="x")))],
     "failed: x"),
    ([item("move", "hw", team("T3", TOKEN_3, check=check_of("T9")))], "another team"),
    ([item("add", "new", NEW), item("add", "new", team("T4", TOKEN_1))],
     "the name new is picked twice"),
    ([HW, item("move", "hw", NEW)], "the name hw is picked twice"),
    ([item("add", "one", NEW), item("add", "two", NEW)], "Slack workspace Other is picked twice"),
    # one good item does not get through with a bad one
    ([HW, item("add", "Bad", NEW)], "is not a valid name"),
    ([item("add", "good", NEW), item("update", "pro", ARCA)], "not the Slack workspace"),
])
def test_a_refused_request_writes_nothing(items, problem):
    setup({**MAPPING, "stale": {"team_id": "T8"}})
    install_plist()  # and the service is left alone
    before = snapshot()
    response = exchange(request(*items))
    assert response["ok"] is False and response["error"] == "nothing was changed"
    assert any(problem in p for p in response["problems"]), response["problems"]
    assert snapshot() == before
    assert "refused: " in th.log_path().read_text()


def test_every_problem_has_its_own_message():
    setup(MAPPING)
    response = exchange(request(item("add", "Bad", ARCA), item("move", "nope", NEW)))
    assert len(response["problems"]) == 3


def test_a_failed_mapping_write_puts_the_workspaces_file_back(monkeypatch):
    path = setup(MAPPING)
    install_plist()

    def fail(*_):
        raise OSError("disk full")

    monkeypatch.setattr(rt, "save_settings", fail)
    response = exchange(request(item("add", "new", NEW)))
    assert response["ok"] is False and "nothing was changed" in response["error"]
    assert json.loads(path.read_text()) == workspaces()
    assert stat.S_IMODE(os.stat(path).st_mode) == 0o600


def old_backups(path, count):
    names = [f"{path.name}.bak-20260101-0000{i:02d}" for i in range(count)]
    for name in names:
        path.with_name(name).write_text("old")
    return names


def test_a_failed_mapping_write_restores_what_was_just_replaced(monkeypatch):
    path = setup(MAPPING)
    names = old_backups(path, 7)
    edited = json.dumps({**workspaces(), "edited": "meanwhile"}).encode()
    save_tokens = rt.save_tokens

    def edited_meanwhile(*args):
        path.write_bytes(edited)  # after the helper loaded the file
        return save_tokens(*args)

    def fail(*_):
        raise OSError("disk full")

    monkeypatch.setattr(rt, "save_tokens", edited_meanwhile)
    monkeypatch.setattr(rt, "save_settings", fail)
    response = exchange(request(item("add", "new", NEW)))
    assert "nothing was changed" in response["error"]
    assert path.read_bytes() == edited
    assert stat.S_IMODE(os.stat(path).st_mode) == 0o600
    # nothing was saved, so no old backup is deleted
    assert all(path.with_name(n).exists() for n in names)


def test_a_restore_that_fails_is_told_as_it_is(monkeypatch):
    path = setup(MAPPING)

    def fail(*_):
        raise OSError("disk full")

    monkeypatch.setattr(rt, "save_settings", fail)
    monkeypatch.setattr(rt, "restore_backup", fail)
    error = exchange(request(item("add", "new", NEW)))["error"]
    assert "mapping was not written" in error and "nothing was changed" not in error
    [backup] = path.parent.glob("workspaces.json.bak-*")
    assert backup.name in error


def test_only_the_five_newest_backups_are_kept():
    path = setup(MAPPING)
    names = old_backups(path, 7)
    kept_by_hand = path.with_name("workspaces.json.bak-mine")
    kept_by_hand.write_text("mine")
    assert exchange(request(HW))["ok"] is True
    left = sorted(f.name for f in path.parent.glob("workspaces.json.bak-2*"))
    assert len(left) == 5
    assert left[:4] == names[3:]
    assert json.loads(path.with_name(left[4]).read_text()) == workspaces()
    assert kept_by_hand.exists()


def lock_file():
    return rt.config_dir() / "workspaces.json.lock"


def hold_the_lock():
    fd = os.open(lock_file(), os.O_RDWR | os.O_CREAT, 0o600)
    fcntl.flock(fd, fcntl.LOCK_EX | fcntl.LOCK_NB)
    return fd


def is_locked():
    try:
        os.close(hold_the_lock())
    except BlockingIOError:
        return True
    return False


def test_a_second_run_waits_and_then_fails_clearly(monkeypatch):
    setup(MAPPING)
    install_plist()
    fd = hold_the_lock()
    monkeypatch.setattr(rt, "LOCK_WAIT_SECONDS", 0.3)
    before = snapshot()
    response = exchange(request(HW))
    os.close(fd)
    assert response["ok"] is False and "another save is still running" in response["error"]
    assert snapshot() == before


def test_a_second_run_goes_on_when_the_first_ends():
    setup(MAPPING)
    fd = hold_the_lock()
    timer = threading.Timer(0.3, os.close, [fd])
    timer.start()
    response = exchange(request(HW))
    timer.join()
    assert response["ok"] is True and by_workspace(response)["hw"]["status"] == "updated"


def test_the_files_and_the_restart_are_locked_but_not_the_wait(monkeypatch):
    setup(MAPPING)
    install_plist()
    held = []
    save_settings = rt.save_settings

    def save(*args):
        held.append(("mapping", is_locked()))
        save_settings(*args)

    def restart(names, reload=False, restarted=None):
        held.append(("launchctl", is_locked()))
        restarted()
        held.append(("watch", is_locked()))
        return {}, "server.log"

    monkeypatch.setattr(rt, "save_settings", save)
    monkeypatch.setattr(rt, "restart_service", restart)
    assert exchange(request(item("add", "new", NEW)))["ok"] is True
    assert held == [("mapping", True), ("launchctl", True), ("watch", False)]
    assert stat.S_IMODE(os.stat(lock_file()).st_mode) == 0o600


def test_an_unchanged_mapping_is_not_written(monkeypatch):
    setup({"hw": {"team_id": "T1", "domain": "arca"}})
    monkeypatch.setattr(rt, "save_settings", lambda *_: pytest.fail("written"))
    assert exchange(request(HW))["ok"] is True


def test_the_known_domain_is_kept_when_the_team_has_none():
    setup(MAPPING)
    exchange(request(item("update", "hw", team("T1", TOKEN_1, domain=""))))
    assert stored()[1]["hw"] == {"team_id": "T1", "domain": "old"}


def test_names_that_hold_secrets_are_cleaned():
    setup(MAPPING)
    response = exchange(request(item("add", f"d={D}", team("T1", TOKEN_1, name=f"x {TOKEN_1}"))))
    assert any("<redacted>" in p for p in response["problems"])


# --- restart ----------------------------------------------------------------


@pytest.mark.parametrize("state, status, detail", [
    (("ready", ""), "updated_and_working", ""),
    (("failed", "invalid_auth"), "failed_to_start", "invalid_auth"),
    (("retrying", "timeout"), "failed_to_start", "still retrying: timeout"),
    (None, "updated", "did not say it is ready"),
])
def test_restart_outcomes(monkeypatch, state, status, detail):
    setup(MAPPING)
    install_plist(SLACK_MCP_USER_AGENT=UA, SLACK_MCP_CUSTOM_TLS="1")
    seen = []

    def restart(names, reload=False, restarted=None):
        seen.append((names, reload))
        return ({"hw": state} if state else {}), "server.log"

    monkeypatch.setattr(rt, "restart_service", restart)
    result = by_workspace(exchange(request(HW)))["hw"]
    assert seen == [(["hw"], False)]
    assert result["status"] == status and detail in result["detail"]


def test_every_applied_name_is_waited_for(monkeypatch):
    setup(MAPPING)
    install_plist(SLACK_MCP_USER_AGENT=UA, SLACK_MCP_CUSTOM_TLS="1")
    seen = []

    def restart(names, reload=False, restarted=None):
        seen.extend(names)
        return {"new": ("ready", "")}, "server.log"

    monkeypatch.setattr(rt, "restart_service", restart)
    results = by_workspace(exchange(request(HW, item("add", "new", NEW))))
    assert seen == ["hw", "new"]
    assert results["new"]["status"] == "updated_and_working"
    assert results["hw"]["status"] == "updated"


def test_a_failed_restart_still_reports_the_saved_tokens(monkeypatch):
    path = setup(MAPPING)
    install_plist()

    def restart(names, reload=False, restarted=None):
        raise rt.Fail(f"the new tokens are saved, but the restart failed ({TOKEN_1})")

    monkeypatch.setattr(rt, "restart_service", restart)
    response = exchange(request(HW))
    result = by_workspace(response)["hw"]
    assert result["status"] == "failed_to_start" and "saved" in result["detail"]
    assert response["user_agent_updated"] is True  # the plist was written
    assert TOKEN_1 in path.read_text()


# --- the service's user agent -----------------------------------------------


class Launchctl:
    """A fake launchd. A start writes the server's ready line to the log."""

    def __init__(self, bootstrap_fails=False):
        self.calls = []
        self.loaded = True
        self.bootstrap_fails = bootstrap_fails
        self.kickstart_fails = False

    def __call__(self, *args):
        self.calls.append(args)
        code = 0
        if args[0] == "bootout":
            self.loaded = False
        elif args[0] == "print":
            code = 0 if self.loaded else 113
        elif args[0] == "bootstrap" and self.bootstrap_fails:
            code = 5
        elif args[0] == "kickstart" and (self.kickstart_fails or not self.loaded):
            code = 113
        else:
            self.loaded = True
            with server_log().open("a") as f:
                for line in (
                    {"message": "Creating HTTP server"},
                    {"message": "Workspace is fully ready", "workspace": "hw"},
                ):
                    f.write(json.dumps(line) + "\n")
        return subprocess.CompletedProcess(args, code, "", "Input/output error" if code else "")


class Child:
    def __init__(self, code):
        self.code = code

    def wait(self, timeout=None):
        return self.code


def use(monkeypatch, launchctl):
    """The real restart, on the fake launchd and without the child process."""
    monkeypatch.setattr(rt, "launchctl", launchctl)
    monkeypatch.setattr(rt, "restart_service", REAL_RESTART)
    monkeypatch.setattr(
        rt, "spawn_restart",
        lambda reload: Child(rt.run_restart(reload, sleep=lambda _: None)),
    )
    return launchctl


DOMAIN = f"gui/{os.getuid()}"
TARGET = f"{DOMAIN}/local.slack-mcp"
RELOAD = [
    ("bootout", TARGET),
    ("print", TARGET),
    ("bootstrap", DOMAIN),
]


def verbs(launchctl):
    return [call[:2] if call[0] != "kickstart" else call for call in launchctl.calls]


@pytest.mark.parametrize("env", [
    {},
    {"SLACK_MCP_USER_AGENT": OLD_UA},
    {"SLACK_MCP_USER_AGENT": OLD_UA, "SLACK_MCP_CUSTOM_TLS": "1"},
])
def test_a_new_user_agent_is_written_and_the_service_reloaded(monkeypatch, env):
    setup(MAPPING)
    install_plist(**env)
    launchctl = use(monkeypatch, Launchctl())
    response = exchange(request(HW))
    assert response["user_agent_updated"] is True
    assert by_workspace(response)["hw"]["status"] == "updated_and_working"
    assert plist_env() == {
        "SLACK_MCP_API_KEY": "keep-this-key",
        "SLACK_MCP_USER_AGENT": UA,
        "SLACK_MCP_CUSTOM_TLS": "1",
    }
    assert plistlib.loads(rt.plist_path().read_bytes())["Label"] == rt.LABEL
    assert stat.S_IMODE(os.stat(rt.plist_path()).st_mode) == 0o600
    assert verbs(launchctl) == RELOAD
    assert launchctl.calls[-1] == ("bootstrap", DOMAIN, str(rt.plist_path()))
    assert list(rt.plist_path().parent.iterdir()) == [rt.plist_path()]  # no temp file


def test_the_same_user_agent_only_restarts_the_service(monkeypatch):
    setup(MAPPING)
    install_plist(SLACK_MCP_USER_AGENT=UA, SLACK_MCP_CUSTOM_TLS="1")
    before = rt.plist_path().read_bytes()
    launchctl = use(monkeypatch, Launchctl())
    response = exchange(request(HW))
    assert response["user_agent_updated"] is False
    assert by_workspace(response)["hw"]["status"] == "updated_and_working"
    assert rt.plist_path().read_bytes() == before
    assert launchctl.calls == [("kickstart", "-k", TARGET)]


def test_a_service_that_is_not_loaded_is_loaded(monkeypatch):
    setup(MAPPING)
    install_plist(SLACK_MCP_USER_AGENT=UA, SLACK_MCP_CUSTOM_TLS="1")
    launchctl = use(monkeypatch, Launchctl())
    launchctl.loaded = False
    response = exchange(request(HW))
    assert by_workspace(response)["hw"]["status"] == "updated_and_working"
    assert [c[0] for c in launchctl.calls] == ["kickstart", "print", "bootout", "print", "bootstrap"]


def test_a_failed_kickstart_of_a_loaded_service_is_reported(monkeypatch):
    setup(MAPPING)
    install_plist(SLACK_MCP_USER_AGENT=UA, SLACK_MCP_CUSTOM_TLS="1")
    launchctl = use(monkeypatch, Launchctl())
    launchctl.kickstart_fails = True
    result = by_workspace(exchange(request(HW)))["hw"]
    assert result["status"] == "failed_to_start" and "launchctl exit 113" in result["detail"]
    assert [c[0] for c in launchctl.calls] == ["kickstart", "print"]


def test_a_missing_custom_tls_is_set_and_reloads(monkeypatch):
    setup(MAPPING)
    install_plist(SLACK_MCP_USER_AGENT=UA)
    launchctl = use(monkeypatch, Launchctl())
    assert exchange(request(HW))["user_agent_updated"] is False
    assert plist_env()["SLACK_MCP_CUSTOM_TLS"] == "1"
    assert verbs(launchctl) == RELOAD


def test_custom_tls_is_not_added_next_to_a_proxy(monkeypatch):
    setup(MAPPING)
    install_plist(SLACK_MCP_PROXY="http://127.0.0.1:8888")
    use(monkeypatch, Launchctl())
    assert exchange(request(HW))["user_agent_updated"] is True
    assert "SLACK_MCP_CUSTOM_TLS" not in plist_env()


@pytest.mark.parametrize("user_agent", [
    UA + ' "quoted" it\'s back\\slash \\" $HOME `x` ; <&>  two',
    "Mozilla/5.0 '",
])
def test_a_user_agent_reaches_the_plist_unchanged(monkeypatch, user_agent):
    setup(MAPPING)
    install_plist(SLACK_MCP_USER_AGENT=OLD_UA)
    use(monkeypatch, Launchctl())
    assert exchange(request(HW, user_agent=user_agent))["user_agent_updated"] is True
    assert plist_env()["SLACK_MCP_USER_AGENT"] == user_agent


def test_a_plist_that_cannot_be_edited_stops_the_restart(monkeypatch):
    path = setup(MAPPING)
    install_plist(SLACK_MCP_USER_AGENT=OLD_UA)
    before = rt.plist_path().read_bytes()
    monkeypatch.setattr(rt, "PLISTBUDDY", "/usr/bin/false")
    # restart_service and launchctl stay the ones that fail the test.
    response = exchange(request(HW))
    result = by_workspace(response)["hw"]
    assert result["status"] == "failed_to_start" and "not restarted" in result["detail"]
    assert response["user_agent_updated"] is False
    assert rt.plist_path().read_bytes() == before
    assert list(rt.plist_path().parent.iterdir()) == [rt.plist_path()]
    assert TOKEN_1 in path.read_text()


def test_a_failed_reload_is_reported(monkeypatch):
    setup(MAPPING)
    install_plist()
    launchctl = use(monkeypatch, Launchctl(bootstrap_fails=True))
    response = exchange(request(HW))
    result = by_workspace(response)["hw"]
    assert result["status"] == "failed_to_start" and "make install-local" in result["detail"]
    assert response["user_agent_updated"] is True
    assert [c[0] for c in launchctl.calls] == ["bootout", "print", "bootstrap", "bootstrap"]


# --- errors -----------------------------------------------------------------


def test_unexpected_errors_are_redacted(monkeypatch):
    setup(MAPPING)

    def save(path, updates, added):
        token, d = updates["hw"]
        raise RuntimeError(f"Cookie: d={d} token {token}; bare {urllib.parse.unquote(d)}")

    monkeypatch.setattr(rt, "save_tokens", save)
    response = exchange(request(HW))
    assert response["ok"] is False and response["error"].startswith("RuntimeError")
    assert "RuntimeError" in th.log_path().read_text()


def test_a_cookie_no_pattern_knows_is_still_removed():
    setup(MAPPING)
    plain = "plaincookievalue0123"
    # Long enough that shortening it first would leave a part of the cookie.
    check = check_of("T1", ok=False, error="x" * 70 + plain)
    bad = item("update", "hw", team("T1", TOKEN_1, check=check))
    response = exchange(request(bad, d=plain))
    detail = response["problems"][0]
    assert "<redacted>" in detail and "plaincook" not in detail
    assert "plaincook" not in th.log_path().read_text()


def test_a_missing_workspaces_file_is_an_error():
    response = exchange(request(HW))
    assert response["ok"] is False and "not found" in response["error"]


# --- the real process -------------------------------------------------------


def run_host(temp_home, message):
    result = subprocess.run(
        [sys.executable, "-I", str(HERE / "token_host.py"), "chrome-extension://abc/"],
        input=th.encode_message(message),
        capture_output=True,
        env={"HOME": str(temp_home), "PATH": "/usr/bin"},  # no launchctl
        timeout=30,
    )
    assert result.returncode == 0 and result.stderr == b""
    stream = io.BytesIO(result.stdout)
    answer = th.read_message(stream)
    assert stream.read() == b""
    return answer


def test_the_process_answers_with_one_frame(temp_home):
    assert run_host(temp_home, {"type": "ping"}) == {"ok": True, "version": 3}
    setup({})
    assert [w["name"] for w in run_host(temp_home, LIST)["workspaces"]] == ["hw", "pro", "bot"]
    answer = run_host(temp_home, request(item("add", "other", NEW)))  # no plist: no restart
    assert [r["status"] for r in answer["results"]] == ["updated"]


def test_other_output_cannot_break_the_frames():
    code = (
        "import subprocess, token_host as th\n"
        "frames = th.claim_stdout()\n"
        "print('noise'); subprocess.run(['echo', 'noise'])\n"
        "frames.write(th.encode_message(1)); frames.flush()\n"
    )
    result = subprocess.run(
        [sys.executable, "-c", code], capture_output=True, cwd=HERE, timeout=30
    )
    assert result.stdout == th.encode_message(1)
