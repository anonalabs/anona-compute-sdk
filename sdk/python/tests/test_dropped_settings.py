"""Settings the stock SDK drops without a word are refused, or warned about, never dropped silently."""

import contextlib
import logging
import re
import threading
import warnings
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

import pytest
from e2b import Sandbox as StockSandbox
import e2b
from e2b import SandboxQuery
from e2b.connection_config import ApiParams
from e2b.exceptions import InvalidArgumentException, SandboxException
from e2b.sandbox import sandbox_api

import anona_compute
from anona_compute import _guard
from anona_compute.network import E2B_NETWORK_KEYS
from fake_gateway import API_KEY


def refused(gateway, call, match, kind=InvalidArgumentException):
    sent = len(gateway.requests)
    with pytest.raises(kind, match=match):
        call()
    assert len(gateway.requests) == sent, "a refused call must not reach the gateway"


@pytest.fixture(autouse=True)
def forget_warnings():
    _guard._warned.clear()


def reach(call):
    """Make the call. The fake gateway answers 404 on routes it does not have; the request still counts."""
    with contextlib.suppress(SandboxException):
        call()


def warned(gateway, call, *matches):
    """``call`` twice: both send a request, and each expected warning comes once."""
    with warnings.catch_warnings(record=True) as seen:
        warnings.simplefilter("always")
        for _ in range(2):
            sent = len(gateway.requests)
            reach(call)
            assert len(gateway.requests) > sent, "an ignored setting must not stop the request"
    messages = [str(w.message) for w in seen if w.category is anona_compute.AnonaSettingWarning]
    assert len(messages) == len(matches), messages
    for match in matches:
        assert any(re.search(match, m) for m in messages), (match, messages)


@pytest.fixture
def create(gateway, monkeypatch):
    monkeypatch.setenv("ANONA_API_KEY", API_KEY)
    return lambda **kw: anona_compute.Sandbox.create(api_url=gateway.url, **kw)


@pytest.mark.parametrize(
    "network, match",
    [
        ({"allowOut": ["a.com"]}, "allowOut: did you mean allow_out"),
        ({"denyOut": ["0.0.0.0/0"]}, "did you mean deny_out"),
        ({"deny_ouT": ["0.0.0.0/0"]}, "did you mean deny_out"),
        ({"allowPublicTraffic": False}, "did you mean allow_public_traffic"),
        ({"allow_internet_access": False}, "beside network"),
        ({"rules_l7": []}, "network does not take rules_l7"),
        ({"rules": {"a.com": [{"transform": {"headers": {}}, "methods": ["GET"]}]}}, r"rules\['a.com'\]\[0\] does not take methods"),
        ({"rules": {"a.com": [{"transforms": []}]}}, "did you mean transform"),
        ({"rules": {"a.com": [{"transform": {"header": {}}}]}}, "did you mean headers"),
        ({"egress_proxy": {"address": "p:1", "user": "u"}}, "egress_proxy does not take user"),
        ({"egress_proxy": {"address": "p:1", "tls": {"serverName": "a"}}}, "did you mean server_name"),
    ],
)
def test_create_refuses_unknown_network_keys(gateway, create, network, match):
    refused(gateway, lambda: create(network=network), match)


@pytest.mark.parametrize("types", ["installed", "missing"])
def test_create_refuses_lifecycle_with_nothing_known_set(gateway, create, monkeypatch, types):
    if types == "missing":
        monkeypatch.setattr(_guard, "typed_keys", lambda *names: None)
    refused(gateway, lambda: create(lifecycle={"on_timout": "pause"}), "on_timout")
    refused(gateway, lambda: create(lifecycle={"on_timout": "pause", "on_timeout": None}), "on_timout")
    refused(gateway, lambda: create(lifecycle={"on_timeout": {"actoin": "pause"}}), "lifecycle.on_timeout.*actoin")
    create(lifecycle={"on_timeout": {"action": "pause"}, "auto_resume": None})
    assert gateway.requests[-1][3]["autoPause"] is True


@pytest.mark.parametrize(
    "lifecycle, match",
    [
        ({"on_timeout": "pause", "onTimeout": "pause"}, "did you mean on_timeout"),
        ({"on_timout": "pause"}, "did you mean on_timeout"),
        ({"on_timeout": "pause", "autoResume": True}, "did you mean auto_resume"),
        ({"on_timeout": {"action": "pause", "Mode": "memory"}}, "lifecycle.on_timeout does not take Mode"),
        ({"on_timeout": {"actoin": "pause"}}, "did you mean action"),
    ],
)
def test_create_refuses_unknown_lifecycle_keys(gateway, create, lifecycle, match):
    refused(gateway, lambda: create(lifecycle=lifecycle), match)


def test_create_sends_what_e2b_knows(gateway, create):
    create(
        network={"deny_out": ["8.8.8.8/32"], "rules": {"a.com": [{"transform": {"headers": {"x": "y"}}}]}, "allowOut": None},
        lifecycle={"on_timeout": {"action": "pause"}},
    )
    body = gateway.requests[-1][3]
    assert body["network"]["denyOut"] == ["8.8.8.8/32"] and body["autoPause"] is True


def test_create_top_level_unknown_is_refused(gateway, create):
    for kw in ({"allowInternetAccess": False}, {"timeout_ms": 5}, {"envVars": {}}):
        refused(gateway, lambda: create(**kw), "unexpected keyword|does not take", TypeError)


def test_class_forms_raise_type_error_as_stock_does(gateway, sandbox):
    opts = {"api_url": gateway.url, "api_key": API_KEY}
    sid = sandbox.sandbox_id
    for call in (
        lambda: anona_compute.Sandbox.connect(sid, timeout_ms=5, **opts),
        lambda: anona_compute.Sandbox.fork(sid, network={}, **opts),
        lambda: anona_compute.Sandbox.pause(sid, Strict=True, **opts),
    ):
        refused(gateway, call, "unexpected keyword", TypeError)


@pytest.mark.parametrize(
    "name, args, kwargs",
    [
        ("pause", (), {"memory": False}),
        ("beta_pause", (), {"Mode": "memory"}),
        ("fork", (), {"envs": {"a": "b"}}),
        ("connect", (), {"idle_ms": 5}),
        ("get_info", (), {"timeout": 1}),
        ("get_metrics", (), {"since": 1}),
        ("create_snapshot", (), {"nmae": "a"}),
        ("update_network", ({},), {"timeout": 1}),
    ],
)
def test_instance_methods_warn_about_unknown_keywords(gateway, sandbox, name, args, kwargs):
    warned(gateway, lambda: getattr(sandbox, name)(*args, **kwargs), re.escape(next(iter(kwargs))))


@pytest.mark.parametrize(
    "name, args, kwargs, match",
    [
        ("kill", (), {"keep_snapshot": True}, "create_snapshot"),
        ("kill", (), {"keep_snapshott": True}, "create_snapshot"),
        ("kill", (), {"pause": True}, "kill.. does not take pause"),
        ("set_timeout", (300,), {"on_timeout": "pause"}, "lifecycle"),
        ("set_timeout", (300,), {"on_timout": "pause"}, "lifecycle"),
        ("set_timeout", (300,), {"on_timeout": {"actoin": "pause"}}, "lifecycle"),
        ("set_timeout", (300,), {"auto_pause": True}, "lifecycle"),
    ],
)
def test_kill_and_set_timeout_refuse_unknown_keywords(gateway, sandbox, name, args, kwargs, match):
    refused(gateway, lambda: getattr(sandbox, name)(*args, **kwargs), match, TypeError)
    refused(gateway, lambda: getattr(anona_compute.Sandbox, name)(sandbox, *args, **kwargs), match, TypeError)
    opts = {"api_url": gateway.url, "api_key": API_KEY}
    refused(gateway, lambda: getattr(anona_compute.Sandbox, name)(sandbox.sandbox_id, *args, **kwargs, **opts),
            "unexpected keyword", TypeError)


@pytest.mark.parametrize("name, args", [("kill", ()), ("set_timeout", (300,))])
def test_kill_and_set_timeout_only_warn_about_a_misspelled_connection_option(gateway, sandbox, name, args):
    warned(gateway, lambda: getattr(sandbox, name)(*args, request_timeot=5), "did you mean request_timeout")


@pytest.mark.parametrize("key", ["timeout_ms", "timeot", "timeouts"])
def test_connect_refuses_a_misspelled_timeout(gateway, sandbox, key):
    # Dropped, the sandbox would get the default deadline and could be deleted early.
    refused(gateway, lambda: sandbox.connect(**{key: 600}), "did you mean timeout", TypeError)


def test_list_snapshots_instance_warns(gateway, sandbox):
    warned(gateway, lambda: sandbox.list_snapshots(limt=1).next_items(), "did you mean limit")


@pytest.mark.parametrize("kwargs", [{"network": {"deny_out": []}}, {"allow_internet_access": False}, {"allowInternetAccess": False}])
def test_fork_refuses_network_settings(gateway, sandbox, kwargs):
    refused(gateway, lambda: sandbox.fork(**kwargs), "a fork has the settings of the sandbox it copies", TypeError)
    refused(gateway, lambda: anona_compute.Sandbox.fork(sandbox, **kwargs), "a fork has", TypeError)


def test_none_values_are_not_unknown(gateway, create, sandbox):
    opts = {"api_url": gateway.url, "api_key": API_KEY}
    with warnings.catch_warnings():
        warnings.simplefilter("error", anona_compute.AnonaSettingWarning)
        for call in (
            lambda: create(network={"nope": None, "rules": {"a.com": [{"nope": None}]}}, lifecycle={"on_timeout": "pause", "nope": None}),
            lambda: sandbox.fork(network=None, allow_internet_access=None),
            lambda: sandbox.update_network({"deny_out": ["8.8.8.8/32"], "nope": None}),
            lambda: anona_compute.Sandbox.list(metadata=None, **opts).next_items(),
            lambda: anona_compute.Sandbox.list_snapshots(metadata=None, **opts).next_items(),
            lambda: sandbox.kill(metadata=None),
        ):
            sent = len(gateway.requests)
            reach(call)
            assert len(gateway.requests) > sent
    # Nothing but unknown keys set to None would be an empty update, which clears the outbound policy.
    refused(gateway, lambda: sandbox.update_network({"denyOut": None}), "nothing is set")


def test_instance_methods_accept_logger(gateway, sandbox):
    with warnings.catch_warnings():
        warnings.simplefilter("error", anona_compute.AnonaSettingWarning)
        sent = len(gateway.requests)
        sandbox.set_timeout(60, logger=logging.getLogger("t"))
        sandbox.list_snapshots(logger=logging.getLogger("t")).next_items()
        assert len(gateway.requests) == sent + 2


def test_instance_methods_still_take_their_own_and_connection_options(gateway, sandbox):
    sandbox.set_timeout(60, request_timeout=5)
    anona_compute.Sandbox.set_timeout(sandbox, 60, headers={"x-a": "b"})
    sandbox.connect(timeout=60, wait_for_capacity=0, request_timeout=5)
    sandbox.fork(count=1, timeout=60)
    sandbox.create_snapshot(name="a", request_timeout=5)
    sandbox.list_snapshots(limit=1).next_items()
    refused(gateway, lambda: anona_compute.Sandbox.set_timeout(sandbox, 60, nope=1), "nope", TypeError)


def test_every_e2b_instance_method_taking_options_is_guarded():
    for name in ("connect", "fork", "kill", "set_timeout", "pause", "beta_pause", "get_info", "get_metrics",
                 "create_snapshot", "list_snapshots", "update_network"):
        assert isinstance(vars(anona_compute.Sandbox).get(name), _guard._Guarded), name


@pytest.mark.parametrize("kwargs", [{"metadata": {"job": "a"}}, {"state": ["running"]}, {"started_after": 1},
                                    {"startedAfter": 1}, {"template": "base"}])
def test_list_refuses_filters_outside_query(gateway, sandbox, kwargs):
    opts = {"api_url": gateway.url, "api_key": API_KEY}
    key = next(iter(kwargs))
    refused(gateway, lambda: anona_compute.Sandbox.list(**kwargs, **opts), f"{key}: pass it in query: query=SandboxQuery")
    refused(gateway, lambda: anona_compute.Sandbox.list_snapshots(**kwargs, **opts), "cannot be filtered")
    refused(gateway, lambda: sandbox.list_snapshots(**kwargs), "cannot be filtered")


def test_list_warns_about_other_unknown_keys(gateway, sandbox):
    opts = {"api_url": gateway.url, "api_key": API_KEY}
    warned(gateway, lambda: anona_compute.Sandbox.list(limt=1, **opts).next_items(), "did you mean limit")
    warned(gateway, lambda: anona_compute.Sandbox.list_snapshots(sandbox="x", **opts).next_items(), "does not take sandbox")


@pytest.mark.parametrize(
    "call, match",
    [
        (lambda s, o: s.live.token(readOnly=True), 'use scope="view"'),
        (lambda s, o: s.live.url(read_only=True), 'use scope="view"'),
        (lambda s, o: s.live.url(channels=["pty"]), "did you mean mode"),
        (lambda s, o: s.live.desktop_url(readOnly=True), "use control=False"),
        (lambda s, o: s.live.desktop_url(scope="view"), "use control=False"),
        (lambda s, o: s.live.revoke_all(nope=1), "nope"),
        (lambda s, o: s.create_preview_link(3000, ttlSeconds=60), "did you mean ttl"),
        (lambda s, o: anona_compute.Sandbox.create_sandbox_preview_link(s.sandbox_id, 3000, ttl_seconds=60, **o), "did you mean ttl"),
        (lambda s, o: s.ssh.certificate("ssh-ed25519 AAAA", ttl=60), "ttl"),
        (lambda s, o: s.ask_for_help("x", timeout_seconds=60), "did you mean timeout"),
        (lambda s, o: s.help.ask("x", timeoutSeconds=60), "did you mean timeout"),
        (lambda s, o: s.help.request("x", nope=1), "nope"),
        (lambda s, o: anona_compute.ask_for_help("x", nope=1), "nope"),
    ],
)
def test_links_and_tokens_refuse_unknown_keywords(gateway, sandbox, call, match):
    refused(gateway, lambda: call(sandbox, {"api_url": gateway.url, "api_key": API_KEY}), match, TypeError)


def test_link_options_set_to_none_pass(gateway, sandbox):
    opts = {"api_url": gateway.url, "api_key": API_KEY}
    for call in (
        lambda: sandbox.live.token(readOnly=None),
        lambda: sandbox.live.desktop_url(control=False, scope=None),
        lambda: sandbox.create_preview_link(3000, ttlSeconds=None),
        lambda: anona_compute.Sandbox.create_sandbox_preview_link(sandbox.sandbox_id, 3000, ttl_seconds=None, **opts),
    ):
        sent = len(gateway.requests)
        call()
        assert len(gateway.requests) == sent + 1


def test_tailscale_false_removes_the_metadata_request(gateway, create):
    copied = {"anona.tailscale": "true", "job": "a"}
    create(metadata=copied, tailscale=False)
    assert gateway.requests[-1][3]["metadata"] == {"job": "a"}
    assert "anona.tailscale" in copied, "the caller's dict is not changed"
    create(metadata=copied)
    assert gateway.requests[-1][3]["metadata"] == copied


def test_update_network_checks_rules_too(gateway, sandbox):
    refused(gateway, lambda: sandbox.update_network({"rules": {"a.com": [{"match": 1}]}}), "does not take match")


def test_known_keys_come_from_the_installed_e2b():
    assert E2B_NETWORK_KEYS == set(sandbox_api.SandboxNetworkUpdate.__annotations__)
    assert _guard.CONNECTION_KEYS == set(ApiParams.__annotations__)
    for name in ("SandboxNetworkOpts", "SandboxNetworkRule", "SandboxNetworkTransform", "SandboxEgressProxyOpts",
                 "SandboxEgressProxyTLSOpts", "SandboxLifecycle", "SandboxOnTimeoutPause", "SandboxOnTimeoutKill"):
        assert _guard.typed_keys(name), f"e2b no longer has {name}: the check would refuse every key"


def test_importing_us_leaves_plain_e2b_template_alone():
    """anona_compute is imported for this whole module; E2B's own Template must behave as without it.
    (Its copy_items drops an item key it does not know, such as Mode: that is E2B's behaviour, not ours to change.)"""
    import subprocess
    import sys

    probe = (
        "import e2b, json, sys\n"
        "if sys.argv[1] == 'with': import anona_compute\n"
        "b = e2b.Template().from_base_image()\n"
        "b.copy_items([{'src': 'a', 'dest': '/a', 'Mode': 0o600}])\n"
        "print(json.dumps(b._template._instructions[-1]['args']))\n"
    )
    out = {w: subprocess.run([sys.executable, "-c", probe, w], capture_output=True, text=True, check=True).stdout
           for w in ("with", "without")}
    assert out["with"] == out["without"]
    assert anona_compute.Sandbox is not e2b.Sandbox
    from e2b.template.main import TemplateBuilder

    assert not hasattr(TemplateBuilder.copy_items, "_anona_wrapped")


def test_desktop_sandbox_is_guarded_too(gateway, monkeypatch):
    pytest.importorskip("e2b_desktop")
    from anona_compute.desktop import Sandbox as Desktop

    monkeypatch.setenv("ANONA_API_KEY", API_KEY)
    refused(gateway, lambda: Desktop.create(api_url=gateway.url, network={"allowOut": []}), "allow_out")
    assert isinstance(vars(Desktop).get("kill"), _guard._Guarded)


def test_extras_go_through_the_callers_proxy(gateway, sandbox):
    seen = []

    class Proxy(BaseHTTPRequestHandler):
        def log_message(self, *args):
            pass

        def do_GET(self):
            seen.append(self.path)
            body = b'{"sandboxID": "s", "allowPublicTraffic": false}'
            self.send_response(200)
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)

    server = ThreadingHTTPServer(("127.0.0.1", 0), Proxy)
    threading.Thread(target=server.serve_forever, daemon=True).start()
    try:
        proxy = f"http://127.0.0.1:{server.server_address[1]}"
        anona_compute.Sandbox.get_sandbox_access("s", api_url="http://api.invalid", api_key=API_KEY, proxy=proxy)
        made = anona_compute.Sandbox.create(api_url=gateway.url, api_key=API_KEY)
        made.connection_config.proxy = proxy
        made.get_access()
    finally:
        server.shutdown()
        server.server_close()
    assert seen == ["http://api.invalid/v1/sandboxes/s/access", f"{gateway.url}/v1/sandboxes/{made.sandbox_id}/access"]


@pytest.mark.parametrize("types", ["installed", "missing"])
def test_network_with_nothing_known_set_is_refused(gateway, sandbox, create, monkeypatch, types):
    """Whatever the installed E2B can say, settings that would all be dropped are refused, not turned into an
    empty update (which clears the outbound policy) or a sandbox with the default network."""
    if types == "missing":
        monkeypatch.setattr(_guard, "typed_keys", lambda *names: None)
    refused(gateway, lambda: sandbox.update_network({"deny_outt": ["8.8.8.8/32"]}), "deny_outt|nothing is set")
    refused(gateway, lambda: sandbox.update_network({"deny_outt": ["8.8.8.8/32"], "deny_out": None}), "deny_outt|nothing is set")
    refused(gateway, lambda: sandbox.update_network({"deny_out": None}), "nothing is set")
    refused(gateway, lambda: create(network={"deny_outt": ["8.8.8.8/32"]}), "deny_outt")
    refused(gateway, lambda: create(network={"deny_outt": ["8.8.8.8/32"], "allow_out": None}), "deny_outt")
    sent = len(gateway.requests)
    create(network={"allow_out": None})
    assert len(gateway.requests) > sent
