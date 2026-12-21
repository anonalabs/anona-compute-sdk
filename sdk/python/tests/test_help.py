import json

import httpx
import pytest
from e2b.exceptions import InvalidArgumentException, NotFoundException

import anona_compute
from anona_compute import help as h

ENV = {"ANONA_HELP_URL": "https://api.example.test", "ANONA_HELP_TOKEN": "tok", "ANONA_SANDBOX_ID": "sbx_1"}


def _req(status="open", rid="r1"):
    return {"id": rid, "sandboxId": "sbx_1", "reason": "login needed", "message": "m", "status": status,
            "expiresAt": "2026-12-07T10:00:00Z"}


def _transport(statuses, seen):
    script = list(statuses)

    def handler(request: httpx.Request) -> httpx.Response:
        seen.append((request.method, request.url.path, request.url.query.decode(), dict(request.headers),
                     json.loads(request.content) if request.content else None))
        if request.method == "POST":
            return httpx.Response(201, json=_req(script.pop(0)))
        return httpx.Response(200, json=_req(script.pop(0)))

    return httpx.MockTransport(handler)


def test_inside_raises_then_waits_until_done():
    seen = []
    r = anona_compute.ask_for_help("login needed", "portal", env=ENV, transport=_transport(["open", "open", "done"], seen))
    assert r.done and not r.timed_out and r.id == "r1"
    assert [s[0] for s in seen] == ["POST", "GET", "GET"]
    assert seen[0][1] == "/v1/sandbox-help/requests"
    assert seen[0][4] == {"reason": "login needed", "timeoutSeconds": 900, "message": "portal"}
    assert seen[1][1] == "/v1/sandbox-help/requests/r1" and seen[1][2].startswith("wait=")
    # The sandbox token and its own ID are the only credentials, and no API key is sent.
    assert all(s[3]["x-anona-help-token"] == "tok" and s[3]["x-anona-sandbox"] == "sbx_1" for s in seen)
    assert all("x-api-key" not in s[3] for s in seen)


def test_inside_no_wait_returns_the_open_request():
    seen = []
    r = anona_compute.ask_for_help("mfa", wait=False, env=ENV, transport=_transport(["open"], seen))
    assert r.status == "open" and len(seen) == 1


def test_inside_timed_out_by_the_server():
    r = anona_compute.ask_for_help("mfa", env=ENV, transport=_transport(["open", "timed_out"], []))
    assert r.timed_out and not r.done


def test_inside_gives_up_at_the_client_deadline():
    clock = iter(range(0, 100000, 400))
    seen = []
    r = anona_compute.ask_for_help("mfa", timeout=600, env=ENV, transport=_transport(["open"] * 10, seen), _clock=lambda: next(clock))
    assert r.status == "open"  # still open: the caller decides, the request expires on its own
    assert len(seen) == 2


def test_inside_without_credentials_is_not_found(monkeypatch):
    monkeypatch.setattr(h, "_HELP_ENV_FILE", "/nonexistent/help.env")
    monkeypatch.setattr(h, "_SANDBOX_ID_FILE", "/nonexistent/sandbox-id")
    with pytest.raises(NotFoundException, match="not enabled"):
        anona_compute.ask_for_help("x", env={})


def test_inside_reads_the_help_file(tmp_path, monkeypatch):
    f = tmp_path / "help.env"
    f.write_text("ANONA_HELP_TOKEN=ft\nANONA_HELP_URL=https://h.example.test/\n")
    monkeypatch.setattr(h, "_HELP_ENV_FILE", str(f))
    assert h.sandbox_credentials({"ANONA_SANDBOX_ID": "sbx_2"}) == ("https://h.example.test", "ft", "sbx_2")


def test_inside_api_error_is_typed():
    t = httpx.MockTransport(lambda r: httpx.Response(404, json={"message": "route not found"}))
    with pytest.raises(NotFoundException):
        anona_compute.ask_for_help("x", env=ENV, transport=t)


@pytest.mark.parametrize(
    "kwargs",
    [{"reason": ""}, {"reason": "x" * 121}, {"reason": "x", "timeout": 5}, {"reason": "x", "message": "y" * 2001}],
)
def test_bad_arguments_make_no_request(kwargs):
    t = httpx.MockTransport(lambda r: pytest.fail("no request for a bad call"))
    with pytest.raises(InvalidArgumentException):
        anona_compute.ask_for_help(env=ENV, transport=t, **kwargs)


def test_reason_limit_matches_the_gateway():
    # The gateway trims, then counts characters (helprequests.MaxReason = 120).
    seen = []

    def handler(r):
        seen.append(r)
        return httpx.Response(201, json=_req("open"))

    reason = "  " + "\u00e9" * 120 + "  "
    anona_compute.ask_for_help(reason, wait=False, env=ENV, transport=httpx.MockTransport(handler))
    assert len(seen) == 1


def test_outside_uses_the_api_key_and_waits(sandbox, monkeypatch):
    calls = []
    script = ["open", "done"]

    def post(config, path, body=None):
        calls.append(("POST", path, body))
        return _req(script.pop(0))

    def get(config, path, timeout=None):
        calls.append(("GET", path, None))
        return _req(script.pop(0))

    monkeypatch.setattr(h, "post_json", post)
    monkeypatch.setattr(h, "get_json", get)
    r = sandbox.ask_for_help("login needed", "portal")
    assert r.done
    assert calls[0] == ("POST", f"/v1/sandboxes/{sandbox.sandbox_id}/help-requests",
                        {"reason": "login needed", "timeoutSeconds": 900, "message": "portal"})
    assert calls[1][1].startswith(f"/v1/sandboxes/{sandbox.sandbox_id}/help-requests/r1?wait=")


def test_outside_done_marks_it(sandbox, monkeypatch):
    calls = []
    monkeypatch.setattr(h, "post_json", lambda c, p, b=None: calls.append(p) or _req("done"))
    assert sandbox.help.done("r1").done
    assert calls == [f"/v1/sandboxes/{sandbox.sandbox_id}/help-requests/r1/done"]


def test_inside_works_without_a_sandbox_id_and_sends_no_header(monkeypatch):
    monkeypatch.setattr(h, "_HELP_ENV_FILE", "/nonexistent/help.env")
    monkeypatch.setattr(h, "_SANDBOX_ID_FILE", "/nonexistent/sandbox-id")
    env = {"ANONA_HELP_URL": "https://api.example.test", "ANONA_HELP_TOKEN": "row.mac"}
    assert h.sandbox_credentials(env) == ("https://api.example.test", "row.mac", "")
    seen = []
    r = anona_compute.ask_for_help("login needed", env=env, transport=_transport(["open", "done"], seen))
    assert r.done
    assert all(s[3]["x-anona-help-token"] == "row.mac" and "x-anona-sandbox" not in s[3] for s in seen)


def test_request_reads_created_at_sandbox_name_and_keeps_the_live_view_url_out_of_repr():
    full = dict(_req(), createdAt="2026-12-07T09:00:00Z", sandboxName="demo", liveViewUrl="https://x.test/live#t=secret")
    r = h.HelpRequest._from(full)
    assert r.created_at == "2026-12-07T09:00:00Z" and r.sandbox_name == "demo"
    assert r.live_view_url == "https://x.test/live#t=secret"
    assert "secret" not in repr(r) and "live_view_url" not in repr(r)
    bare = h.HelpRequest._from(_req())
    assert bare.created_at == "" and bare.sandbox_name == "" and bare.live_view_url is None


def test_outside_long_poll_outlasts_a_short_client_timeout(sandbox, monkeypatch):
    # A 3 s client timeout must not cut the server's 45 s hold short.
    sandbox.connection_config.request_timeout = 3
    seen = []
    script = ["done"]

    def get(config, path, timeout=None):
        seen.append(timeout)
        return _req(script.pop(0))

    monkeypatch.setattr(h, "post_json", lambda c, p, b=None: _req("open"))
    monkeypatch.setattr(h, "get_json", get)
    assert sandbox.help.ask("login needed").done
    assert seen and all(t >= 65 for t in seen)


def test_poll_timeout_never_shorter_than_the_client_timeout():
    class C:
        request_timeout = 300

    assert h._poll_timeout(C(), 45) == 300
    assert h._poll_timeout(C(), 0) is None
    C.request_timeout = 3
    assert h._poll_timeout(C(), 45) == 65
