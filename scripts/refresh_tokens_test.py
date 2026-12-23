"""Tests for refresh_tokens.py. They use temp dirs and fakes only: no Slack,
no browser, no launchd, and nothing under the real home folder.

Run: uv run --with pytest pytest scripts/refresh_tokens_test.py -q
"""

import json
import os
import stat
import urllib.parse

import pytest

import refresh_tokens as rt

D_OLD = "xoxd-old%2Fcookie%3D%3D"
D_NEW = "xoxd-new%2Fcookie%2Bvalue%3D%3D"


@pytest.fixture(autouse=True)
def temp_home(tmp_path, monkeypatch):
    home = tmp_path / "home"
    home.mkdir()
    monkeypatch.setenv("HOME", str(home))
    return home


def workspaces():
    return {
        "default_workspace": "pro",
        "workspaces": [
            {"name": "hw", "xoxc_token": "xoxc-old-hw", "xoxd_token": D_OLD, "note": "keep"},
            {"name": "pro", "xoxp_token": "xoxp-keep", "xoxc_token": "xoxc-old-pro",
             "xoxd_token": D_OLD},
            {"name": "bot", "xoxb_token": "xoxb-keep"},
        ],
        "extra": {"keep": True},
    }


def write(path, data, mode=0o600):
    path.write_text(json.dumps(data))
    os.chmod(path, mode)
    return path


def mode(path):
    return stat.S_IMODE(os.stat(path).st_mode)


def local_config(*teams):
    return json.dumps(
        {
            "teams": {
                t: {"token": f"xoxc-{t}-new", "name": f"Team {t}", "domain": domain,
                    "url": f"https://{domain}.slack.com/"}
                for t, domain in teams
            }
        }
    )


# --- localConfig_v2 ---------------------------------------------------------


def test_parse_local_config():
    teams = rt.parse_local_config(local_config(("T1", "one"), ("T2", "two")))
    assert teams["T1"] == {"id": "T1", "name": "Team T1", "domain": "one", "token": "xoxc-T1-new"}
    assert set(teams) == {"T1", "T2"}


@pytest.mark.parametrize("raw", [None, "", "not json", "[]", "{}", '{"teams": 3}'])
def test_parse_local_config_bad_input(raw):
    assert rt.parse_local_config(raw) == {}


def test_parse_local_config_never_takes_a_foreign_host():
    raw = json.dumps({"teams": {
        "T1": {"token": "xoxc-1", "domain": "evil.com/", "url": "https://evil.com/"},
        "T2": {"token": "xoxc-2", "url": "https://fine.slack.com/"},
        "T3": {"name": "no token"},
    }})
    teams = rt.parse_local_config(raw)
    assert teams["T1"]["domain"] == ""
    assert teams["T2"]["domain"] == "fine"
    assert "T3" not in teams


# --- workspaces file --------------------------------------------------------


def test_update_tokens_touches_only_token_fields():
    data = workspaces()
    new = rt.update_tokens(data, {"hw": ("xoxc-new", D_NEW)})
    assert data == workspaces()
    assert new["workspaces"][0] == {
        "name": "hw", "xoxc_token": "xoxc-new", "xoxd_token": D_NEW, "note": "keep"
    }
    assert new["workspaces"][1:] == data["workspaces"][1:]
    assert list(new) == list(data)
    assert list(new["workspaces"][0]) == list(data["workspaces"][0])


def test_save_tokens_backs_up_and_keeps_mode(tmp_path):
    path = write(tmp_path / "workspaces.json", workspaces())
    original = path.read_bytes()
    old_umask = os.umask(0)
    try:
        backup = rt.save_tokens(path, {"hw": ("xoxc-new", D_NEW)})
        second = rt.save_tokens(path, {"hw": ("xoxc-newer", D_NEW)})
    finally:
        os.umask(old_umask)
    assert backup.name.startswith("workspaces.json.bak-")
    assert backup.read_bytes() == original
    assert second != backup
    assert mode(path) == mode(backup) == mode(second) == 0o600
    assert json.loads(path.read_text())["workspaces"][0]["xoxc_token"] == "xoxc-newer"
    assert not list(tmp_path.glob("*.tmp"))


def test_failed_write_leaves_the_old_file(tmp_path, monkeypatch):
    path = write(tmp_path / "workspaces.json", workspaces())
    original = path.read_bytes()

    def boom(*_):
        raise OSError("disk full")

    monkeypatch.setattr(rt.os, "replace", boom)
    with pytest.raises(OSError):
        rt.write_json_private(path, {"a": 1})
    assert path.read_bytes() == original
    assert not list(tmp_path.glob("*.tmp")) and not list(tmp_path.glob(".*.tmp"))


def test_write_follows_a_symlink(tmp_path):
    target = write(tmp_path / "real.json", workspaces())
    link = tmp_path / "workspaces.json"
    link.symlink_to(target)
    rt.save_tokens(link, {"hw": ("xoxc-new", D_NEW)})
    assert link.is_symlink()
    assert "xoxc-new" in target.read_text()


def test_select_targets():
    data = workspaces()
    assert rt.select_targets(data, None) == ["hw", "pro"]
    assert rt.select_targets(data, ["pro", "pro"]) == ["pro"]
    with pytest.raises(rt.Fail, match="unknown workspace nope"):
        rt.select_targets(data, ["nope"])


# --- redact -----------------------------------------------------------------


@pytest.mark.parametrize("secret", [
    "xoxc-123-456-abcdef",
    "xoxd-abc%2Fdef%3D%3D",
    "xoxd-abc/def+ghi==",
    "xoxp-1-2-3",
    "xoxb-1-2-3",
    "xoxd%2Dabc%2Fdef",
    "abc%2Fdef%2Bghi%3D%3Dsecretpart",
])
def test_redact(secret):
    for text in (f"token={secret}&x=1", f"Cookie: d={secret}; y", f"b'{secret}'", secret):
        out = rt.redact(text)
        assert secret not in out
        assert "abc" not in out and "1-2-3" not in out and "secretpart" not in out


def test_redact_keeps_ordinary_text():
    text = "authentication failed (invalid_auth) team_id=T1"
    assert rt.redact(text) == text


# --- settings file ----------------------------------------------------------


def test_settings_round_trip(temp_home):
    path = rt.config_dir() / "token-refresh.json"
    assert rt.load_settings(path) == {"workspaces": {}}
    settings = {"workspaces": {"hw": {"team_id": "T1", "domain": "one"}}}
    rt.save_settings(path, settings)
    assert rt.load_settings(path) == settings
    assert mode(path) == 0o600
    assert mode(path.parent) == 0o700


def test_broken_settings_are_reported(tmp_path):
    path = tmp_path / "s.json"
    path.write_text("{")
    with pytest.raises(rt.Fail, match="delete it"):
        rt.load_settings(path)


# --- auth.test --------------------------------------------------------------


def test_auth_test_uses_the_domain_then_falls_back():
    calls = []

    def post(url, token, d):
        calls.append(url)
        if "one.slack.com" in url:
            raise rt.Unreachable("HTTP 500")
        return {"ok": True}

    assert rt.auth_test("xoxc-1", D_NEW, "one", post=post) == {"ok": True}
    assert calls == ["https://one.slack.com/api/auth.test", "https://slack.com/api/auth.test"]


def test_auth_test_ignores_a_bad_domain():
    calls = []
    rt.auth_test("xoxc-1", D_NEW, "evil.com/", post=lambda u, t, d: calls.append(u) or {})
    assert calls == ["https://slack.com/api/auth.test"]


def test_auth_test_rejects_a_missing_cookie_without_calling():
    def post(*_):
        raise AssertionError("must not call")

    assert rt.auth_test("xoxc-1", "", post=post)["ok"] is False
    assert rt.auth_test("xoxc-1", "a\r\nb", post=post)["ok"] is False


def test_auth_problem():
    assert rt.auth_problem({"ok": True, "team_id": "T1"}, "T1") == ""
    assert rt.auth_problem({"ok": True, "team_id": "T1"}, None) == ""
    assert rt.auth_problem({"ok": False, "error": "invalid_auth"}, "T1") == "invalid_auth"
    assert "another team" in rt.auth_problem({"ok": True, "team_id": "T2"}, "T1")
    assert rt.auth_problem({"ok": "true"}, None) == "not ok"


def test_http_post_sends_the_cookie_as_stored_and_hides_errors(monkeypatch):
    seen = {}

    class Opener:
        def open(self, request, timeout):
            seen["cookie"] = request.get_header("Cookie")
            seen["body"] = urllib.parse.parse_qs(request.data.decode())
            seen["url"] = request.full_url
            raise ValueError(f"Invalid header value {D_NEW} xoxc-1")

    monkeypatch.setattr(rt.urllib.request, "build_opener", lambda *a: Opener())
    with pytest.raises(rt.Unreachable) as error:
        rt.http_post("https://slack.com/api/auth.test", "xoxc-1", D_NEW)
    assert seen["cookie"] == f"d={D_NEW}"
    assert seen["body"] == {"token": ["xoxc-1"]}
    assert "xox" not in seen["url"] and "xox" not in str(error.value)
    assert error.value.__suppress_context__


def test_check(capsys):
    data = workspaces()
    settings = {"workspaces": {"hw": {"team_id": "T1", "domain": "one"}}}

    def validate(token, d, domain):
        if token == "xoxc-old-hw":
            return {"ok": True, "team_id": "T1", "team": "One", "user": "me"}
        return {"ok": False, "error": "invalid_auth"}

    assert rt.check(data, ["hw"], settings, validate=validate) == 0
    assert rt.check(data, ["hw", "pro", "bot"], settings, validate=validate) == 1
    out = capsys.readouterr().out
    assert "hw: valid (team One, user me)" in out
    assert "pro: invalid (invalid_auth)" in out
    assert "bot: no browser token" in out
    assert "xox" not in out


# --- log watching -----------------------------------------------------------


def line(message, name, **extra):
    return json.dumps({"level": "info", "message": message, "workspace": name, **extra})


def test_parse_log_line():
    assert rt.parse_log_line(line("Workspace is fully ready", "hw")) == ("hw", "ready", "")
    assert rt.parse_log_line(
        line("Workspace did not start, retrying in the background", "hw", error="timeout")
    ) == ("hw", "retrying", "timeout")
    name, state, error = rt.parse_log_line(
        line("Workspace is unavailable and will not be retried, the others run", "pro",
             error="bad xoxc-123-abc")
    )
    assert (name, state) == ("pro", "failed") and "xoxc" not in error
    console = (
        '2026-12-22T10:00:00Z | INFO | a.go:1 | Workspace is fully ready | '
        '{"app": "slack-mcp-server", "workspace": "hw"}'
    )
    assert rt.parse_log_line(console) == ("hw", "ready", "")
    assert rt.parse_log_line(line("Something else", "hw")) is None
    assert rt.parse_log_line("{broken") is None


class Clock:
    def __init__(self):
        self.now = 0.0

    def __call__(self):
        return self.now

    def sleep(self, seconds):
        self.now += seconds


def test_watch_log_reads_only_new_lines_for_the_named_workspaces(tmp_path):
    log = tmp_path / "server.log"
    log.write_text(line("Workspace is fully ready", "hw") + "\n")
    offset = log.stat().st_size
    with log.open("a") as f:
        f.write(line("Workspace is fully ready", "other") + "\n")
        f.write(line("Workspace is unavailable", "pro", error="invalid_auth") + "\n")
    clock = Clock()
    status = rt.watch_log(log, offset, ["hw", "pro"], 5, clock=clock, sleep=clock.sleep)
    assert status == {"pro": ("failed", "invalid_auth")}
    assert clock.now >= 5


def test_watch_log_waits_past_a_retry_and_a_half_written_line(tmp_path):
    log = tmp_path / "server.log"
    ready = line("Workspace is fully ready", "hw")
    log.write_text(line("Workspace did not start, retrying", "hw") + "\n" + ready[:20])
    clock = Clock()

    def sleep(seconds):
        clock.sleep(seconds)
        if clock.now == 1:
            with log.open("a") as f:
                f.write(ready[20:] + "\n")

    assert rt.watch_log(log, 0, ["hw"], 60, clock=clock, sleep=sleep) == {"hw": ("ready", "")}
    assert clock.now == 1


# --- the whole command ------------------------------------------------------


@pytest.fixture
def service_file(tmp_path, monkeypatch):
    path = write(tmp_path / "workspaces.json", workspaces())
    monkeypatch.setattr(rt, "service_workspaces_file", lambda: path)
    monkeypatch.setattr(rt, "restart_service", lambda names: pytest.fail("restart"))
    return path


def test_without_check_it_only_points_to_the_extension(service_file, monkeypatch, capsys):
    before = service_file.read_bytes()
    monkeypatch.setattr(rt, "load_workspaces", lambda _: pytest.fail("read the file"))
    assert rt.main([]) == 0
    assert "Chrome extension" in capsys.readouterr().out
    assert service_file.read_bytes() == before


def test_check_command_only_reads(service_file, monkeypatch, capsys):
    before = service_file.read_bytes()
    seen = []

    def validate(data, targets, settings):
        seen.extend(targets)
        return 0

    monkeypatch.setattr(rt, "check", validate)
    assert rt.main(["--check", "--only", "hw"]) == 0
    assert rt.main(["--check", "--file", str(service_file)]) == 0
    assert seen == ["hw", "hw", "pro"]
    assert service_file.read_bytes() == before


def test_unexpected_errors_are_redacted(service_file, monkeypatch, capsys):
    def broken(*a, **k):
        raise RuntimeError(f"Cookie: d={D_NEW} token xoxc-123-abc")

    monkeypatch.setattr(rt, "load_workspaces", broken)
    assert rt.main(["--check"]) == 1
    err = capsys.readouterr().err
    assert "RuntimeError" in err and "xox" not in err and "cookie%2B" not in err
