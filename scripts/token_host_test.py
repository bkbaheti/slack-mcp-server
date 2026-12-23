"""Tests for token_host.py. They use temp dirs and fakes only: no Slack, no
launchd, and nothing under the real home folder.

Run: uv run --with pytest pytest scripts/ -q
"""

import io
import json
import os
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

D = "xoxd-new%2Fcookie%2Bvalue%3D%3D"
D_OLD = "xoxd-old%2Fcookie%3D%3D"
TOKEN_1 = "xoxc-111-222-aaaabbbb"
TOKEN_2 = "xoxc-333-444-ccccdddd"
TOKEN_3 = "xoxc-555-666-eeeeffff"
SECRETS = (D, D_OLD, "new/cookie+value", "aaaabbbb", "ccccdddd", "eeeeffff", "oldsecret")


@pytest.fixture(autouse=True)
def temp_home(tmp_path, monkeypatch):
    home = tmp_path / "home"
    home.mkdir()
    monkeypatch.setenv("HOME", str(home))
    # Never the real launchd, whatever a test does.
    monkeypatch.setattr(rt, "restart_service", lambda names: pytest.fail("restart"))
    return home


def team(team_id, token, name="Arca", domain="arca"):
    return {"id": team_id, "name": name, "domain": domain, "token": token}


def request(*teams, d=D):
    return {"type": "tokens", "d": d, "teams": list(teams)}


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


def install_plist():
    rt.plist_path().parent.mkdir(parents=True)
    rt.plist_path().write_text("fake")


MAPPING = {"hw": {"team_id": "T1", "domain": "old"}, "pro": {"team_id": "T2", "domain": "proc"}}


def accept(token, d, domain):
    ids = {TOKEN_1: "T1", TOKEN_2: "T2", TOKEN_3: "T3"}
    return {"ok": True, "team_id": ids[token], "team": "Team " + ids[token], "user": "me"}


def exchange(message, validate=accept):
    """One request through serve(); checks that nothing secret comes out."""
    out = io.BytesIO()
    assert th.serve(io.BytesIO(th.encode_message(message)), out, validate) == 0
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
    assert exchange({"type": "ping"}) == {"ok": True, "version": 1}


# --- validation -------------------------------------------------------------


GOOD = team("T1", TOKEN_1)


@pytest.mark.parametrize("message", [
    [],
    {},
    {"type": "other"},
    {"type": "ping", "extra": 1},
    {"type": "tokens", "d": D},
    {**request(GOOD), "extra": 1},
    request(GOOD, d=""),
    request(GOOD, d=5),
    request(GOOD, d="a;b"),
    request(GOOD, d="a b"),
    request(GOOD, d="a\r\nX: y"),
    request(GOOD, d="é"),
    request(GOOD, d="x" * (th.MAX_D + 1)),
    {"type": "tokens", "d": D, "teams": {}},
    request(*[team(f"T{i}", TOKEN_1) for i in range(th.MAX_TEAMS + 1)]),
    request("T1"),
    request({"id": "T1", "name": "a", "domain": "a"}),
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
])
def test_bad_requests_are_refused(message):
    path = setup(MAPPING)
    before = path.read_bytes()

    def validate(*_):
        raise AssertionError("must not call Slack")

    response = exchange(message, validate)
    assert response["ok"] is False and response["error"]
    assert path.read_bytes() == before


def test_limits_are_inclusive_and_an_unknown_domain_is_allowed():
    teams = [team(f"T{i}", TOKEN_1, domain="") for i in range(th.MAX_TEAMS)]
    assert th.parse_request(request(*teams, d="x" * th.MAX_D))[0] == "tokens"


# --- mapping and validation -------------------------------------------------


def test_tokens_are_saved_and_unused_teams_named_without_tokens():
    path = setup(MAPPING)
    calls = []

    def validate(token, d, domain):
        calls.append((token, d, domain))
        return accept(token, d, domain)

    response = exchange(
        request(team("T1", TOKEN_1, domain="arca"), team("T3", TOKEN_3, "Other", "other")),
        validate,
    )
    assert calls == [(TOKEN_1, D, "arca")]
    results = by_workspace(response)
    assert results["hw"]["status"] == "updated" and results["hw"]["team"] == "Team T1"
    assert "not installed" in results["hw"]["detail"]  # restart skipped: no plist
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


@pytest.mark.parametrize("answer, detail", [
    ({"ok": True, "team_id": "T9"}, "another team"),
    ({"ok": False, "error": "invalid_auth"}, "invalid_auth"),
    ({"ok": False, "error": f"bad cookie d={D} {TOKEN_1}"}, "did not accept"),
])
def test_a_rejected_token_writes_nothing(answer, detail):
    path = setup(MAPPING)
    before = path.read_bytes()
    response = exchange(request(GOOD), lambda *_: answer)
    result = by_workspace(response)["hw"]
    assert result["status"] == "invalid" and detail in result["detail"]
    assert path.read_bytes() == before
    assert not list(path.parent.glob("*.bak-*"))


def test_slack_out_of_reach():
    setup(MAPPING)

    def validate(*_):
        raise rt.Unreachable("URLError")

    result = by_workspace(exchange(request(GOOD), validate))["hw"]
    assert result["status"] == "invalid" and "could not reach Slack" in result["detail"]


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


def test_the_known_domain_is_used_when_the_team_has_none():
    setup(MAPPING)
    seen = []
    exchange(request(team("T1", TOKEN_1, domain="")),
             lambda t, d, domain: seen.append(domain) or accept(t, d, domain))
    assert seen == ["old"]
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
    install_plist()
    seen = []

    def restart(names):
        seen.append(names)
        return ({"hw": state} if state else {}), "server.log"

    monkeypatch.setattr(rt, "restart_service", restart)
    result = by_workspace(exchange(request(GOOD)))["hw"]
    assert seen == [["hw"]]
    assert result["status"] == status and detail in result["detail"]


def test_a_failed_restart_still_reports_the_saved_tokens(monkeypatch):
    path = setup(MAPPING)
    install_plist()

    def restart(names):
        raise rt.Fail(f"the new tokens are saved, but the restart failed ({TOKEN_1})")

    monkeypatch.setattr(rt, "restart_service", restart)
    result = by_workspace(exchange(request(GOOD)))["hw"]
    assert result["status"] == "failed_to_start" and "saved" in result["detail"]
    assert TOKEN_1 in path.read_text()


def test_unexpected_errors_are_redacted():
    setup(MAPPING)

    def validate(token, d, domain):
        raise RuntimeError(f"Cookie: d={d} token {token}; bare {urllib.parse.unquote(d)}")

    response = exchange(request(GOOD), validate)
    assert response["ok"] is False and response["error"].startswith("RuntimeError")
    assert "RuntimeError" in th.log_path().read_text()


def test_a_cookie_no_pattern_knows_is_still_removed():
    setup(MAPPING)
    plain = "plaincookievalue0123"

    def validate(token, d, domain):
        raise RuntimeError(f"header {d} rejected")

    response = exchange(request(GOOD, d=plain), validate)
    assert "<redacted>" in response["error"] and plain not in response["error"]
    assert plain not in th.log_path().read_text()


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
    assert run_host(temp_home, {"type": "ping"}) == {"ok": True, "version": 1}
    setup({})  # nothing is mapped, so Slack is not called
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
