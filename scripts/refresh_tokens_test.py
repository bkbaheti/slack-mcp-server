"""Tests for refresh_tokens.py. They use temp dirs and fakes only: no Slack,
no browser, no launchd, and nothing under the real home folder.

Run: uv run --with pytest pytest scripts/refresh_tokens_test.py -q
"""

import json
import os
import signal
import socket
import stat
import subprocess
import sys
import time
from pathlib import Path

import pytest

import refresh_tokens as rt

HERE = Path(__file__).resolve().parent
REAL_SPAWN = rt.spawn_restart
D_OLD = "xoxd-old%2Fcookie%3D%3D"
D_NEW = "xoxd-new%2Fcookie%2Bvalue%3D%3D"


@pytest.fixture(autouse=True)
def temp_home(tmp_path, monkeypatch):
    home = tmp_path / "home"
    home.mkdir()
    monkeypatch.setenv("HOME", str(home))
    # Never the real launchd, and nothing on the network.
    monkeypatch.setattr(rt, "launchctl", lambda *a: pytest.fail("launchctl"))
    monkeypatch.setattr(rt, "spawn_restart", lambda *a: pytest.fail("spawn"))
    monkeypatch.setattr(socket.socket, "connect", lambda *a: pytest.fail("network"))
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


def test_save_tokens_adds_new_workspaces_at_the_end(tmp_path):
    path = write(tmp_path / "workspaces.json", workspaces())
    rt.save_tokens(path, {"new": ("xoxc-new", D_NEW)}, ["new"])
    data = json.loads(path.read_text())
    assert data["workspaces"][:3] == workspaces()["workspaces"]
    assert data["workspaces"][3] == {"name": "new", "xoxc_token": "xoxc-new", "xoxd_token": D_NEW}
    assert data["default_workspace"] == "pro"


@pytest.mark.parametrize("updates, added, why", [
    ({"gone": ("x", "y")}, [], "was removed"),
    ({"hw": ("x", "y")}, ["hw"], "was added"),
])
def test_save_tokens_writes_nothing_when_the_file_changed(tmp_path, updates, added, why):
    path = write(tmp_path / "workspaces.json", workspaces())
    before = path.read_bytes()
    with pytest.raises(rt.Fail, match=why):
        rt.save_tokens(path, updates, added)
    assert path.read_bytes() == before
    assert list(tmp_path.glob("*.bak-*")) == []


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


# --- Slack's answers --------------------------------------------------------


def test_auth_problem():
    assert rt.auth_problem({"ok": True, "team_id": "T1"}, "T1") == ""
    assert rt.auth_problem({"ok": True, "team_id": "T1"}, None) == ""
    assert rt.auth_problem({"ok": False, "error": "invalid_auth"}, "T1") == "invalid_auth"
    assert "another team" in rt.auth_problem({"ok": True, "team_id": "T2"}, "T1")
    assert rt.auth_problem({"ok": "true"}, None) == "not ok"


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
    assert rt.parse_log_line(line("Authenticated to Slack", "hw")) == ("hw", "authenticated", "")
    assert rt.parse_log_line(line("Something else", "hw")) is None
    assert rt.parse_log_line("{broken") is None


class Clock:
    def __init__(self):
        self.now = 0.0

    def __call__(self):
        return self.now

    def sleep(self, seconds):
        self.now += seconds


START = line("Creating HTTP server", None)


def test_watch_log_reads_only_new_lines_for_the_named_workspaces(tmp_path):
    log = tmp_path / "server.log"
    log.write_text(START + "\n" + line("Workspace is fully ready", "hw") + "\n")
    offset = log.stat().st_size
    with log.open("a") as f:
        f.write(START + "\n")
        f.write(line("Workspace is fully ready", "other") + "\n")
        f.write(line("Workspace is unavailable", "pro", error="invalid_auth") + "\n")
    clock = Clock()
    status = rt.watch_log(log, offset, ["hw", "pro"], 5, clock=clock, sleep=clock.sleep)
    assert status == {"pro": ("failed", "invalid_auth")}
    assert clock.now >= 5


def test_watch_log_ignores_the_old_process(tmp_path):
    log = tmp_path / "server.log"
    log.write_text(
        line("Workspace is fully ready", "hw") + "\n"
        + line("Workspace is unavailable", "pro", error="old tokens") + "\n"
    )
    clock = Clock()

    def sleep(seconds):
        clock.sleep(seconds)
        if clock.now == 2:
            with log.open("a") as f:
                f.write(START + "\n" + line("Workspace is fully ready", "pro") + "\n")
                f.write(line("Workspace is unavailable", "hw", error="new") + "\n")

    status = rt.watch_log(log, 0, ["hw", "pro"], 60, clock=clock, sleep=sleep)
    assert status == {"hw": ("failed", "new"), "pro": ("ready", "")}
    assert clock.now == 2


def test_watch_log_waits_past_a_retry_and_a_half_written_line(tmp_path):
    log = tmp_path / "server.log"
    ready = line("Workspace is fully ready", "hw")
    retry = line("Workspace did not start, retrying", "hw")
    log.write_text(START + "\n" + retry + "\n" + ready[:20])
    clock = Clock()

    def sleep(seconds):
        clock.sleep(seconds)
        if clock.now == 1:
            with log.open("a") as f:
                f.write(ready[20:] + "\n")

    assert rt.watch_log(log, 0, ["hw"], 60, clock=clock, sleep=sleep) == {"hw": ("ready", "")}
    assert clock.now == 1


def test_log_users_takes_the_last_sign_in(tmp_path):
    console = (
        '2026-12-23T10:00:03Z | INFO | a.go:1 | Authenticated to Slack | '
        '{"app": "slack-mcp-server", "workspace": "pro", "team_id": "T2", "user": "a | b"}'
    )
    log = server_log(
        tmp_path / "server.log",
        line("Authenticated to Slack", "hw", team_id="T1", user="first"),
        line("Authenticated to Slack", "hw", team_id="T1", user="braj"),
        line("Creating HTTP server", None),
        line("Workspace is unavailable", "hw", error="Authenticated to Slack"),
        console,
        line("Authenticated to Slack", None, team_id="T1", user="single"),
    )
    assert rt.log_users(log) == {"hw": ("T1", "braj"), "pro": ("T2", "a | b")}


# --- backups and the lock ---------------------------------------------------


def test_prune_backups_keeps_the_newest(tmp_path):
    path = write(tmp_path / "workspaces.json", workspaces())
    stamps = ["20260101-000000", "20260101-000000-2", "20260101-000000-10", "20260102-000000",
              "20260103-000000", "20260104-000000", "20260105-000000"]
    for stamp in stamps:
        path.with_name(f"workspaces.json.bak-{stamp}").write_text("x")
    other = tmp_path / "other.json.bak-20200101-000000"
    other.write_text("x")
    # the one just taken is kept, also when the clock went back
    newest = path.with_name("workspaces.json.bak-20200101-000000")
    newest.write_text("x")
    rt.prune_backups(path, newest)
    left = sorted(f.name.split(".bak-")[1] for f in tmp_path.glob("workspaces.json.bak-*"))
    assert left == sorted(["20200101-000000", *stamps[3:]])
    assert other.exists() and path.exists()


def test_file_lock(tmp_path):
    path = tmp_path / "workspaces.json"
    first = rt.FileLock(path)
    with pytest.raises(rt.Fail, match="another save is still running"):
        rt.FileLock(path, wait=0.2)
    first.release()
    first.release()  # twice is fine
    with rt.FileLock(path, wait=0):
        pass


# --- the restart ------------------------------------------------------------


def test_the_restart_runs_apart_and_outlives_the_host(tmp_path, temp_home):
    """The real child, with a fake launchctl: the only one in PATH, so the real
    service cannot be touched."""
    bin_dir = tmp_path / "bin"
    bin_dir.mkdir()
    calls = tmp_path / "calls"
    fake = bin_dir / "launchctl"
    fake.write_text(
        "#!/bin/sh\n"
        f'echo "$1" >>"{calls}"\n'
        'case "$1" in bootout) /bin/sleep 1 ;; print) exit 113 ;; esac\n'
        "exit 0\n"
    )
    fake.chmod(0o755)
    host = (
        "import os, sys, time\n"
        f"sys.path.insert(0, {str(HERE)!r})\n"
        "import refresh_tokens as rt\n"
        "child = rt.spawn_restart(True)\n"
        "print(child.pid, os.getsid(child.pid), os.getsid(0), flush=True)\n"
        "time.sleep(30)\n"
    )
    parent = subprocess.Popen(
        [sys.executable, "-c", host],
        env={"HOME": str(temp_home), "PATH": str(bin_dir)},
        stdout=subprocess.PIPE,
        start_new_session=True,
    )
    try:
        pid, child_session, host_session = map(int, parent.stdout.readline().split())
        assert child_session == pid != host_session
        deadline = time.monotonic() + 10
        while not calls.exists() and time.monotonic() < deadline:
            time.sleep(0.05)
        assert calls.read_text().split() == ["bootout"]
    finally:
        os.killpg(parent.pid, signal.SIGKILL)  # the host dies between the two steps
        parent.wait()
        parent.stdout.close()
    deadline = time.monotonic() + 10
    while "bootstrap" not in calls.read_text() and time.monotonic() < deadline:
        time.sleep(0.05)
    assert calls.read_text().split() == ["bootout", "print", "bootstrap"]


@pytest.mark.parametrize("mode, reload", [("reload", True), ("kickstart", False)])
def test_the_restart_option_runs_the_steps(monkeypatch, mode, reload):
    seen = []
    monkeypatch.setattr(rt, "run_restart", lambda r: seen.append(r) or 7)
    assert rt.main(["--restart-service", mode]) == 7
    assert seen == [reload]


# --- the log report ---------------------------------------------------------


def at(second, message, name=None, **extra):
    record = {"level": "info", "timestamp": f"2026-12-23T10:00:{second:02d}Z",
              "message": message, **extra}
    if name:
        record["workspace"] = name
    return json.dumps(record)


def server_log(path, *lines):
    path.write_text("".join(f"{x}\n" for x in lines))
    return path


def test_log_states_reads_only_the_last_start(tmp_path):
    log = server_log(
        tmp_path / "server.log",
        at(1, "Creating HTTP server"),
        at(2, "Workspace is fully ready", "old"),
        at(2, "Workspace is fully ready", "pro"),
        # This line of the new start comes before its marker, at the same time.
        at(5, "Workspace is unavailable and will not be retried", "cfg", error="bad config"),
        at(5, "Creating HTTP server"),
        at(6, "Authenticated to Slack", "hw", team="One"),
        at(7, "Workspace did not start, retrying in the background", "pro", error="timeout"),
        at(8, "Workspace is fully ready", "hw"),
        "not a log line",
        "{broken",
    )
    assert rt.log_states(log) == {
        "cfg": ("failed", "bad config"),
        "hw": ("ready", ""),
        "pro": ("retrying", "timeout"),
    }


def test_log_states_reads_the_console_format(tmp_path):
    def console(second, message, fields='{"app": "slack-mcp-server", "workspace": "hw"}'):
        return f"2026-12-23T10:00:{second:02d}Z | INFO | a.go:1 | {message} | {fields}"

    log = server_log(
        tmp_path / "server.log",
        console(1, "Workspace is fully ready"),
        console(2, "Creating HTTP server", '{"app": "slack-mcp-server"}'),
        console(3, "Authenticated to Slack"),
    )
    assert rt.log_states(log) == {"hw": ("authenticated", "")}


def test_check(tmp_path, capsys):
    log = server_log(
        tmp_path / "server.log",
        at(1, "Creating HTTP server"),
        at(2, "Workspace is fully ready", "hw"),
        at(2, "Authenticated to Slack", "new"),
        at(3, "Workspace is unavailable", "pro", error="invalid_auth xoxc-123-abc"),
        at(3, "Workspace did not start, retrying", "slow", error="timeout"),
    )
    assert rt.check(["hw", "new"], log) == 0
    for name in ("pro", "slow", "silent"):
        assert rt.check(["hw", name], log) == 1
    out = capsys.readouterr().out
    assert "hw: signed in and ready" in out
    assert "new: signed in, not reported ready yet" in out
    assert "pro: unavailable (invalid_auth <redacted>)" in out
    assert "slow: did not start, the server is retrying (timeout)" in out
    assert "silent: nothing in the log since the server last started" in out
    assert "xox" not in out


def test_check_without_a_log(tmp_path):
    with pytest.raises(rt.Fail, match="cannot read the server log"):
        rt.check(["hw"], tmp_path / "none.log")


# --- the whole command ------------------------------------------------------


@pytest.fixture
def service_file(tmp_path, monkeypatch):
    path = write(tmp_path / "workspaces.json", workspaces())
    monkeypatch.setattr(rt, "service_workspaces_file", lambda: path)
    monkeypatch.setattr(rt, "restart_service", lambda *a, **k: pytest.fail("restart"))
    return path


def test_without_check_it_only_points_to_the_extension(service_file, monkeypatch, capsys):
    before = service_file.read_bytes()
    monkeypatch.setattr(rt, "load_workspaces", lambda _: pytest.fail("read the file"))
    assert rt.main([]) == 0
    assert "Chrome extension" in capsys.readouterr().out
    assert service_file.read_bytes() == before


def test_check_command_reads_the_server_log_only(service_file, capsys):
    before = service_file.read_bytes()
    rt.default_log_path().parent.mkdir(parents=True)
    server_log(
        rt.default_log_path(),
        at(1, "Creating HTTP server"),
        at(2, "Workspace is fully ready", "hw"),
    )
    assert rt.main(["--check", "--only", "hw"]) == 0
    assert rt.main(["--check", "--file", str(service_file)]) == 1  # nothing about pro
    out = capsys.readouterr().out
    assert "hw: signed in and ready" in out and "pro: nothing in the log" in out
    assert "bot" not in out
    assert service_file.read_bytes() == before


def test_help_says_that_slack_is_not_called(capsys):
    with pytest.raises(SystemExit):
        rt.main(["--help"])
    text = " ".join(capsys.readouterr().out.split())
    assert "server log" in text and "Slack is not called" in text
    assert "restart-service" not in text


def test_unexpected_errors_are_redacted(service_file, monkeypatch, capsys):
    def broken(*a, **k):
        raise RuntimeError(f"Cookie: d={D_NEW} token xoxc-123-abc")

    monkeypatch.setattr(rt, "load_workspaces", broken)
    assert rt.main(["--check"]) == 1
    err = capsys.readouterr().err
    assert "RuntimeError" in err and "xox" not in err and "cookie%2B" not in err
