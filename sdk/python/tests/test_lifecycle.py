"""The six minute request timeout of pause, connect, create and fork, and the
state read after a cut call, against the fake gateway. The timeout is read from
the connection config e2b builds its API client with."""

from __future__ import annotations

import httpx
import pytest
from e2b.sandbox_sync import sandbox_api
from fake_gateway import API_KEY

import anona_compute
from anona_compute import _lifecycle

SIX_MINUTES = 360.0


@pytest.fixture(autouse=True)
def fast_state_check(monkeypatch):
    monkeypatch.setenv("ANONA_API_KEY", API_KEY)
    monkeypatch.setattr(_lifecycle, "STATE_CHECK_DELAYS", (0.0, 0.001))


@pytest.fixture
def timeouts(monkeypatch):
    seen: list = []
    original = sandbox_api.get_api_client

    def spy(config, **kwargs):
        seen.append(config.request_timeout)
        return original(config, **kwargs)

    monkeypatch.setattr(sandbox_api, "get_api_client", spy)

    def of(call):
        seen.clear()
        call()
        return list(seen)

    return of


def make(gateway, **kwargs):
    return anona_compute.Sandbox.create(api_url=gateway.url, **kwargs)


def lifecycle_calls(gateway, sbx):
    cls, url, sid = type(sbx), gateway.url, sbx.sandbox_id
    return [
        lambda: sbx.pause(),
        lambda: sbx.beta_pause(),
        lambda: cls.pause(sid, api_url=url),
        lambda: sbx.connect(),
        lambda: cls.connect(sid, api_url=url),
        lambda: sbx.fork(),
        lambda: cls.fork(sid, api_url=url),
    ]


def test_six_minutes_by_default(gateway, timeouts):
    made = []
    assert timeouts(lambda: made.append(make(gateway))) == [SIX_MINUTES]
    for call in lifecycle_calls(gateway, made[0]):
        assert timeouts(call) == [SIX_MINUTES]


def test_other_calls_keep_their_timeout(gateway, timeouts):
    url = gateway.url
    sbx = make(gateway)
    connected = anona_compute.Sandbox.connect(sbx.sandbox_id, api_url=url)
    [instance_fork] = sbx.fork()
    [class_fork] = anona_compute.Sandbox.fork(sbx.sandbox_id, api_url=url)
    for made in (sbx, connected, instance_fork, class_fork):
        assert made.connection_config.request_timeout == 60.0
    assert timeouts(lambda: sbx.get_info()) == [60.0]


@pytest.mark.parametrize("seconds", [5.0, 60.0])
def test_callers_value_from_create_wins(gateway, timeouts, seconds):
    sbx = make(gateway, request_timeout=seconds)
    for call in (sbx.pause, sbx.connect, sbx.fork):
        assert timeouts(call) == [seconds]


def test_callers_value_on_the_call_wins(gateway, timeouts):
    url = gateway.url
    sbx = make(gateway)
    cls, sid = anona_compute.Sandbox, sbx.sandbox_id
    assert timeouts(lambda: sbx.pause(request_timeout=7)) == [7]
    assert timeouts(lambda: cls.connect(sid, api_url=url, request_timeout=8)) == [8]
    # 0 is e2b's "no timeout".
    assert timeouts(lambda: cls.pause(sid, api_url=url, request_timeout=0)) == [None]
    assert timeouts(lambda: make(gateway, request_timeout=0)) == [None]


def test_desktop_sandbox_too(gateway):
    pytest.importorskip("e2b_desktop")  # the desktop extra; the public CI installs only [test]
    DesktopSandbox = pytest.importorskip("anona_compute.desktop").Sandbox
    assert issubclass(DesktopSandbox, _lifecycle.LifecycleMixin)
    mro = DesktopSandbox.__mro__
    assert mro.index(_lifecycle.LifecycleMixin) < mro.index(anona_compute.sandbox.CapacityWaitMixin)


def pause_path(sbx):
    return f"/sandboxes/{sbx.sandbox_id}/pause"


def connect_path(sbx):
    return f"/v2/sandboxes/{sbx.sandbox_id}/connect"


def test_cut_pause_of_a_paused_sandbox_succeeds_and_is_sent_once(gateway):
    sbx = make(gateway)
    gateway.cuts[pause_path(sbx)] = True
    assert sbx.pause() is True
    gateway.cuts[pause_path(sbx)] = True
    assert anona_compute.Sandbox.pause(sbx.sandbox_id, api_url=gateway.url) is True
    assert gateway.posts(pause_path(sbx)) == 2


def test_cut_pause_of_a_running_sandbox_raises(gateway):
    sbx = make(gateway)
    gateway.cuts[pause_path(sbx)] = False
    with pytest.raises(httpx.RemoteProtocolError):
        sbx.pause()
    assert gateway.posts(pause_path(sbx)) == 1


def test_cut_connect_connects_exactly_once_more_for_the_traffic_token(gateway):
    sbx = make(gateway)
    sbx.pause()
    gateway.sandboxes[sbx.sandbox_id]["trafficToken"] = "traffic-token"
    gateway.cuts[connect_path(sbx)] = True
    connected = anona_compute.Sandbox.connect(sbx.sandbox_id, api_url=gateway.url)
    assert connected.traffic_access_token == "traffic-token"
    assert connected.connection_config.request_timeout == 60.0
    assert gateway.posts(connect_path(sbx)) == 2


@pytest.mark.parametrize("given, held", [(0, None), (600.0, 600.0)])
def test_the_extra_connect_leaves_the_callers_timeout(gateway, given, held):
    sbx = make(gateway)
    gateway.cuts[connect_path(sbx)] = True
    connected = anona_compute.Sandbox.connect(sbx.sandbox_id, api_url=gateway.url, request_timeout=given)
    assert connected.connection_config.request_timeout == held


def test_cut_connect_succeeds_without_the_token_when_the_extra_connect_fails(gateway):
    sbx = make(gateway)
    sbx.pause()
    gateway.sandboxes[sbx.sandbox_id]["trafficToken"] = "traffic-token"
    gateway.cuts[connect_path(sbx)] = True
    gateway.fail(connect_path(sbx), 500, {"code": 500, "message": "boom"})
    connected = anona_compute.Sandbox.connect(sbx.sandbox_id, api_url=gateway.url)
    assert connected.traffic_access_token is None
    assert connected.sandbox_id == sbx.sandbox_id
    assert connected.connection_config.sandbox_headers["X-Access-Token"] == "envd-token"
    assert connected.connection_config.request_timeout == 60.0
    assert gateway.posts(connect_path(sbx)) == 2
    gateway.cuts[connect_path(sbx)] = True
    assert sbx.connect() is sbx
    assert gateway.posts(connect_path(sbx)) == 4


def test_cut_connect_of_a_paused_sandbox_raises(gateway):
    sbx = make(gateway)
    sbx.pause()
    gateway.cuts[connect_path(sbx)] = False
    with pytest.raises(httpx.RemoteProtocolError):
        anona_compute.Sandbox.connect(sbx.sandbox_id, api_url=gateway.url)
    assert gateway.posts(connect_path(sbx)) == 1


def test_http_error_does_not_read_the_state(gateway):
    sbx = make(gateway)
    gateway.fail(pause_path(sbx), 500, {"code": 500, "message": "boom"})
    before = len(gateway.requests)
    with pytest.raises(Exception, match="boom"):
        sbx.pause()
    assert len(gateway.requests) == before + 1
