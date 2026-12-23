"""Tests for token_host.py. They use temp dirs and fakes only: no Slack, no
launchd, and nothing under the real home folder. PlistBuddy and plutil are the
real ones, on plists in the temp home.

Run: uv run --with pytest pytest scripts/ -q
"""

import io
import json
import os
import plistlib
import socket
import stat
import struct
import subprocess
import sys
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


def request(*teams, d=D, user_agent=UA):
    return {
        "type": "tokens", "version": 2, "d": d, "user_agent": user_agent, "teams": list(teams)
    }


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
    assert exchange({"type": "ping"}) == {"ok": True, "version": 2}


# --- validation -------------------------------------------------------------


GOOD = team("T1", TOKEN_1)


def without(mapping, key):
    return {k: v for k, v in mapping.items() if k != key}


def checked(**changes):
    return request({**GOOD, "check": {**GOOD["check"], **changes}})


@pytest.mark.parametrize("message", [
    [],
    {},
    {"type": "other"},
    {"type": "ping", "extra": 1},
    {"type": "tokens", "version": 2, "d": D},
    {**request(GOOD), "extra": 1},
    without(request(GOOD), "user_agent"),
    request(GOOD, d=""),
    request(GOOD, d=5),
    request(GOOD, d="a;b"),
    request(GOOD, d="a b"),
    request(GOOD, d="a\r\nX: y"),
    request(GOOD, d="é"),
    request(GOOD, d="x" * (th.MAX_D + 1)),
    request(GOOD, user_agent=""),
    request(GOOD, user_agent=None),
    request(GOOD, user_agent="curl/8.1"),
    request(GOOD, user_agent=UA + "\n"),
    request(GOOD, user_agent=UA + " é"),
    request(GOOD, user_agent=" " + UA),
    request(GOOD, user_agent=UA + "x" * (th.MAX_USER_AGENT - len(UA) + 1)),
    {**request(GOOD), "teams": {}},
    request(*[team(f"T{i}", TOKEN_1) for i in range(th.MAX_TEAMS + 1)]),
    request("T1"),
    request({"id": "T1", "name": "a", "domain": "a"}),
    request(without(GOOD, "check")),
    request({**GOOD, "url": "https://x"}),
    request(GOOD, GOOD),
    request({**GOOD, "id": "U1"}),
    request({**GOOD, "id": "T1\n"}),
    request({**GOOD, "id": 1}),
    request({**GOOD, "name": None}),
    request({**GOOD, "name": "x" * 201}),
    request({**GOOD, "domain": "evil.com/"}),
    request({**GOOD, "domain": None}),
    request({**GOOD, "token": "xoxp-1"}),
    request({**GOOD, "token": "xoxc-1 2"}),
    request({**GOOD, "token": "xoxc-" + "1" * th.MAX_TOKEN}),
    request({**GOOD, "check": None}),
    request({**GOOD, "check": without(GOOD["check"], "error")}),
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
    path = setup(MAPPING)
    install_plist()
    before = path.read_bytes(), rt.plist_path().read_bytes()
    response = exchange(message)
    assert response["ok"] is False and response["error"]
    assert (path.read_bytes(), rt.plist_path().read_bytes()) == before


@pytest.mark.parametrize("message", [
    {"type": "tokens", "d": D, "teams": [without(GOOD, "check")]},  # the old extension
    without(request(GOOD), "version"),
    {**request(GOOD), "version": 1},
    {**request(GOOD), "version": "2"},
    {**request(GOOD), "version": 2.0},
])
def test_an_old_extension_is_told_to_reload(message):
    path = setup(MAPPING)
    before = path.read_bytes()
    response = exchange(message)
    assert response["ok"] is False and "reload it in chrome://extensions" in response["error"]
    assert path.read_bytes() == before


def test_limits_are_inclusive_and_an_unknown_domain_is_allowed():
    check = {"ok": True, "team_id": "T" * 32, "team": "x" * 200, "user": "x" * 200,
             "error": "x" * 200}
    teams = [team(f"T{i}", TOKEN_1, domain="", check=check) for i in range(th.MAX_TEAMS)]
    long_ua = UA + "x" * (th.MAX_USER_AGENT - len(UA))
    message = request(*teams, d="x" * th.MAX_D, user_agent=long_ua)
    assert th.parse_request(message)[0] == "tokens"


def test_the_helper_cannot_call_slack():
    for name in ("token_host.py", "refresh_tokens.py"):
        source = (HERE / name).read_text()
        for module in ("urllib.request", "http.client", "socket", "requests", "api/auth.test"):
            assert module not in source, (name, module)


# --- mapping and validation -------------------------------------------------


def test_tokens_are_saved_and_unused_teams_named_without_tokens():
    path = setup(MAPPING)
    response = exchange(
        request(team("T1", TOKEN_1, domain="arca"), team("T3", TOKEN_3, "Other", "other"))
    )
    results = by_workspace(response)
    assert results["hw"]["status"] == "updated" and results["hw"]["team"] == "Team T1"
    assert "not installed" in results["hw"]["detail"]  # restart skipped: no plist
    assert response["user_agent_updated"] is False
    assert results["pro"] == {
        "workspace": "pro", "team": "proc", "status": "not_signed_in", "detail": ""
    }
    assert set(results) == {"hw", "pro"}
    assert response["unused_teams"] == [{"name": "Other", "domain": "other"}]

    data = json.loads(path.read_text())["workspaces"]
    assert (data[0]["xoxc_token"], data[0]["xoxd_token"]) == (TOKEN_1, D)
    assert data[1:] == workspaces()["workspaces"][1:]
    assert len(list(path.parent.glob("workspaces.json.bak-*"))) == 1
    assert rt.load_settings(rt.config_dir() / "token-refresh.json")["workspaces"]["hw"] == {
        "team_id": "T1", "domain": "arca"
    }
    assert stat.S_IMODE(os.stat(th.log_path()).st_mode) == 0o600
    assert "hw: updated" in th.log_path().read_text()


@pytest.mark.parametrize("check, detail", [
    ({**check_of("T1"), "team_id": "T9"}, "another team"),
    ({**check_of("T1"), "team_id": ""}, "another team"),
    (check_of("T1", ok=False, error="invalid_auth"), "invalid_auth"),
    ({**check_of("T1"), "ok": False}, "not ok"),
    (check_of("T1", ok=False, error="no answer from Slack"), "no answer from Slack"),
    (check_of("T1", ok=False, error=f"bad d={D} {TOKEN_1}"), "the check in Chrome failed"),
])
def test_a_token_that_did_not_pass_the_check_writes_nothing(check, detail):
    path = setup(MAPPING)
    install_plist()  # and the service is left alone
    before = path.read_bytes(), rt.plist_path().read_bytes()
    response = exchange(request(team("T1", TOKEN_1, check=check)))
    result = by_workspace(response)["hw"]
    assert result["status"] == "invalid" and detail in result["detail"]
    assert response["user_agent_updated"] is False
    assert (path.read_bytes(), rt.plist_path().read_bytes()) == before
    assert not list(path.parent.glob("*.bak-*"))


def test_one_failed_check_does_not_stop_the_other_workspace():
    path = setup(MAPPING)
    failed = check_of("T2", ok=False, error="invalid_auth")
    response = exchange(request(GOOD, team("T2", TOKEN_2, check=failed)))
    results = by_workspace(response)
    assert (results["hw"]["status"], results["pro"]["status"]) == ("updated", "invalid")
    data = json.loads(path.read_text())["workspaces"]
    assert data[1] == workspaces()["workspaces"][1]


def test_an_unmapped_workspace_and_its_team_are_reported():
    setup({"pro": MAPPING["pro"]})
    response = exchange(request(GOOD, team("T2", TOKEN_2)))
    results = by_workspace(response)
    assert results["hw"]["status"] == "invalid"
    assert "token-refresh.json" in results["hw"]["detail"]
    assert results["pro"]["status"] == "updated"
    assert response["unused_teams"] == [{"name": "Arca", "domain": "arca"}]


def test_a_team_of_a_non_browser_workspace_is_not_called_unused():
    setup({**MAPPING, "bot": {"team_id": "T3"}})
    response = exchange(request(team("T3", TOKEN_3)))
    assert response["unused_teams"] == []


def test_the_known_domain_is_kept_when_the_team_has_none():
    setup(MAPPING)
    exchange(request(team("T1", TOKEN_1, domain="")))
    settings = rt.load_settings(rt.config_dir() / "token-refresh.json")
    assert settings["workspaces"]["hw"]["domain"] == "old"


def test_a_team_name_that_holds_secrets_is_cleaned():
    setup(MAPPING)
    name = f"x {TOKEN_1} d={D}\n"
    response = exchange(request(team("T3", TOKEN_3, name=name), GOOD))
    assert "<redacted>" in response["unused_teams"][0]["name"]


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

    def restart(names, reload=False):
        seen.append((names, reload))
        return ({"hw": state} if state else {}), "server.log"

    monkeypatch.setattr(rt, "restart_service", restart)
    result = by_workspace(exchange(request(GOOD)))["hw"]
    assert seen == [(["hw"], False)]
    assert result["status"] == status and detail in result["detail"]


def test_a_failed_restart_still_reports_the_saved_tokens(monkeypatch):
    path = setup(MAPPING)
    install_plist()

    def restart(names, reload=False):
        raise rt.Fail(f"the new tokens are saved, but the restart failed ({TOKEN_1})")

    monkeypatch.setattr(rt, "restart_service", restart)
    response = exchange(request(GOOD))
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

    def __call__(self, *args):
        self.calls.append(args)
        code = 0
        if args[0] == "bootout":
            self.loaded = False
        elif args[0] == "print":
            code = 0 if self.loaded else 113
        elif args[0] == "bootstrap" and self.bootstrap_fails:
            code = 5
        else:
            self.loaded = True
            with server_log().open("a") as f:
                f.write(json.dumps({"message": "Workspace is fully ready", "workspace": "hw"}) + "\n")
        return subprocess.CompletedProcess(args, code, "", "Input/output error" if code else "")


def use(monkeypatch, launchctl):
    """The real restart_service, on the fake launchd."""
    monkeypatch.setattr(rt, "launchctl", launchctl)
    monkeypatch.setattr(
        rt, "restart_service",
        lambda names, reload=False: REAL_RESTART(names, reload, sleep=lambda _: None),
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
    response = exchange(request(GOOD))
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
    response = exchange(request(GOOD))
    assert response["user_agent_updated"] is False
    assert by_workspace(response)["hw"]["status"] == "updated_and_working"
    assert rt.plist_path().read_bytes() == before
    assert launchctl.calls == [("kickstart", "-k", TARGET)]


def test_a_missing_custom_tls_is_set_and_reloads(monkeypatch):
    setup(MAPPING)
    install_plist(SLACK_MCP_USER_AGENT=UA)
    launchctl = use(monkeypatch, Launchctl())
    assert exchange(request(GOOD))["user_agent_updated"] is False
    assert plist_env()["SLACK_MCP_CUSTOM_TLS"] == "1"
    assert verbs(launchctl) == RELOAD


def test_custom_tls_is_not_added_next_to_a_proxy(monkeypatch):
    setup(MAPPING)
    install_plist(SLACK_MCP_PROXY="http://127.0.0.1:8888")
    use(monkeypatch, Launchctl())
    assert exchange(request(GOOD))["user_agent_updated"] is True
    assert "SLACK_MCP_CUSTOM_TLS" not in plist_env()


@pytest.mark.parametrize("user_agent", [
    UA + ' "quoted" it\'s back\\slash \\" $HOME `x` ; <&>  two',
    "Mozilla/5.0 '",
])
def test_a_user_agent_reaches_the_plist_unchanged(monkeypatch, user_agent):
    setup(MAPPING)
    install_plist(SLACK_MCP_USER_AGENT=OLD_UA)
    use(monkeypatch, Launchctl())
    assert exchange(request(GOOD, user_agent=user_agent))["user_agent_updated"] is True
    assert plist_env()["SLACK_MCP_USER_AGENT"] == user_agent


def test_a_plist_that_cannot_be_edited_stops_the_restart(monkeypatch):
    path = setup(MAPPING)
    install_plist(SLACK_MCP_USER_AGENT=OLD_UA)
    before = rt.plist_path().read_bytes()
    monkeypatch.setattr(rt, "PLISTBUDDY", "/usr/bin/false")
    # restart_service and launchctl stay the ones that fail the test.
    response = exchange(request(GOOD))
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
    response = exchange(request(GOOD))
    result = by_workspace(response)["hw"]
    assert result["status"] == "failed_to_start" and "make install-local" in result["detail"]
    assert response["user_agent_updated"] is True
    assert [c[0] for c in launchctl.calls] == ["bootout", "print", "bootstrap", "bootstrap"]


# --- errors -----------------------------------------------------------------


def test_unexpected_errors_are_redacted(monkeypatch):
    setup(MAPPING)

    def save(path, updates):
        token, d = updates["hw"]
        raise RuntimeError(f"Cookie: d={d} token {token}; bare {urllib.parse.unquote(d)}")

    monkeypatch.setattr(rt, "save_tokens", save)
    response = exchange(request(GOOD))
    assert response["ok"] is False and response["error"].startswith("RuntimeError")
    assert "RuntimeError" in th.log_path().read_text()


def test_a_cookie_no_pattern_knows_is_still_removed():
    setup(MAPPING)
    plain = "plaincookievalue0123"
    # Long enough that shortening it first would leave a part of the cookie.
    check = check_of("T1", ok=False, error="x" * 70 + plain)
    response = exchange(request(team("T1", TOKEN_1, check=check), d=plain))
    detail = by_workspace(response)["hw"]["detail"]
    assert "<redacted>" in detail and "plaincook" not in detail
    assert "plaincook" not in th.log_path().read_text()


def test_a_missing_workspaces_file_is_an_error():
    response = exchange(request(GOOD))
    assert response["ok"] is False and "not found" in response["error"]


# --- the real process -------------------------------------------------------


def run_host(temp_home, message):
    result = subprocess.run(
        [sys.executable, str(HERE / "token_host.py"), "chrome-extension://abc/"],
        input=th.encode_message(message),
        capture_output=True,
        env={"HOME": str(temp_home), "PATH": "/usr/bin:/bin"},
        timeout=30,
    )
    assert result.returncode == 0 and result.stderr == b""
    stream = io.BytesIO(result.stdout)
    answer = th.read_message(stream)
    assert stream.read() == b""
    return answer


def test_the_process_answers_with_one_frame(temp_home):
    assert run_host(temp_home, {"type": "ping"}) == {"ok": True, "version": 2}
    setup({})  # nothing is mapped, so nothing is saved
    answer = run_host(temp_home, request(GOOD))
    assert [r["status"] for r in answer["results"]] == ["invalid", "invalid"]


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
