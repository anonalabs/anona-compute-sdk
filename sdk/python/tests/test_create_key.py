"""The Idempotency-Key on create, against the fake gateway: a retry can never
make a second sandbox."""

from __future__ import annotations

import httpx
import pytest
from fake_gateway import API_KEY

import anona_compute
from anona_compute import _capacity


@pytest.fixture(autouse=True)
def env(monkeypatch):
    monkeypatch.setenv("ANONA_API_KEY", API_KEY)
    monkeypatch.delenv("ANONA_COMPUTE_CAPACITY_WAIT", raising=False)
    monkeypatch.setattr(_capacity, "_sleep", lambda s: None)


def keys(gateway):
    return [h.get("idempotency-key") for m, p, h, _ in gateway.requests if p == "/v2/sandboxes"]


# retries=0 leaves the retry to the capacity wait; the default is e2b's own retry.
@pytest.mark.parametrize("extra", [{"retries": 0}, {}])
def test_a_lost_answer_gets_the_recorded_sandbox(gateway, extra):
    gateway.lose = [503]
    sbx = anona_compute.Sandbox.create(api_url=gateway.url, **extra)
    first, second = keys(gateway)
    assert first and second == first
    assert list(gateway.sandboxes) == [sbx.sandbox_id] == [gateway.keys[first]]
    assert "Idempotency-Key" not in sbx.connection_config.headers


def test_a_504_then_a_409_are_retried_until_the_key_settles(gateway):
    gateway.lose = [504, 409]
    sbx = anona_compute.Sandbox.create(api_url=gateway.url, retries=0)
    sent = keys(gateway)
    assert len(sent) == 3 and len(set(sent)) == 1
    assert list(gateway.sandboxes) == [sbx.sandbox_id] == [gateway.keys[sent[0]]]


def test_the_last_error_is_raised_when_the_wait_runs_out(gateway, monkeypatch):
    now = [0.0]
    monkeypatch.setattr(_capacity, "_monotonic", lambda: now[0])
    monkeypatch.setattr(_capacity, "_sleep", lambda s: now.__setitem__(0, now[0] + s))
    gateway.lose = [504] + [409] * 20
    with pytest.raises(Exception, match="lost 409") as raised:
        anona_compute.Sandbox.create(api_url=gateway.url, retries=0, wait_for_capacity=3)
    assert now[0] == pytest.approx(3)
    assert len(set(keys(gateway))) == 1
    assert len(gateway.sandboxes) == 1
    key = keys(gateway)[0]
    assert raised.value.idempotency_key == key and key in str(raised.value)


@pytest.mark.parametrize("header", ["headers", "api_headers"])
def test_a_callers_key_does_not_stay_on_the_sandbox(gateway, header):
    mine = {header: {"Idempotency-Key": "my-key"}}
    made = anona_compute.Sandbox.create(api_url=gateway.url, **mine)
    connected = anona_compute.Sandbox.connect(made.sandbox_id, api_url=gateway.url, **mine)
    path = f"/sandboxes/{made.sandbox_id}/fork"
    made.fork()
    connected.fork()
    sent = [h.get("idempotency-key") for m, p, h, _ in gateway.requests if p == path]
    assert len(sent) == 2 and "my-key" not in sent and sent[0] != sent[1]


@pytest.mark.parametrize("status", [504, 409])
def test_connect_which_has_no_key_does_not_retry(gateway, status):
    sbx = anona_compute.Sandbox.create(api_url=gateway.url)
    path = f"/v2/sandboxes/{sbx.sandbox_id}/connect"
    gateway.fail(path, status, {"code": status, "message": "no"}, {"Should-Retry": "true", "Retry-After": "0"})
    with pytest.raises(Exception):
        anona_compute.Sandbox.connect(sbx.sandbox_id, api_url=gateway.url, retries=0)
    assert gateway.posts(path) == 1


def test_each_create_has_its_own_key(gateway):
    anona_compute.Sandbox.create(api_url=gateway.url)
    anona_compute.Sandbox.create(api_url=gateway.url)
    first, second = keys(gateway)
    assert first and second and first != second
    assert len(gateway.sandboxes) == 2


@pytest.mark.parametrize(
    "extra",
    [
        {"idempotency_key": "my-key"},
        {"headers": {"idempotency-key": "my-key"}},
        {"api_headers": {"IDEMPOTENCY-KEY": "my-key"}},
    ],
)
def test_a_callers_key_is_sent_as_it_is(gateway, extra):
    anona_compute.Sandbox.create(api_url=gateway.url, **extra)
    assert keys(gateway) == ["my-key"]


def test_a_dropped_answer_raises_and_sends_nothing_again(gateway):
    gateway.lose = ["drop"]
    with pytest.raises(httpx.HTTPError):
        anona_compute.Sandbox.create(api_url=gateway.url)
    assert len(keys(gateway)) == 1
    assert len(gateway.sandboxes) == 1


# No answer at all, with the wait on and off: the error is still httpx's, and its key gets the
# sandbox the first attempt made.
@pytest.mark.parametrize("wait", [None, 0])
def test_a_dropped_answer_names_its_key(gateway, wait):
    gateway.lose = ["drop"]
    with pytest.raises(httpx.HTTPError) as raised:
        anona_compute.Sandbox.create(api_url=gateway.url, wait_for_capacity=wait)
    [key] = keys(gateway)
    assert raised.value.idempotency_key == key and key in str(raised.value)
    again = anona_compute.Sandbox.create(api_url=gateway.url, idempotency_key=raised.value.idempotency_key)
    assert list(gateway.sandboxes) == [again.sandbox_id]


def test_the_desktop_create_sends_a_key(gateway):
    pytest.importorskip("e2b_desktop")  # the desktop extra; the public CI installs only [test]
    desktop = pytest.importorskip("anona_compute.desktop")
    gateway.fail("/v2/sandboxes", 400, {"code": 400, "message": "stop before the desktop starts"})
    with pytest.raises(Exception, match="stop before"):
        desktop.Sandbox.create(api_url=gateway.url)
    [key] = keys(gateway)
    assert key
