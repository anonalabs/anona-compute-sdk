"""The capacity wait on fork, against the fake gateway. ``retries=0`` turns off
the E2B SDK's own short retry, so every answer reaches the wait."""

from __future__ import annotations

import warnings

import pytest
from fake_gateway import API_KEY

import anona_compute
from anona_compute import _capacity
from anona_compute._lifecycle import LifecycleMixin

BUSY = {"code": 503, "error_code": "sandbox_busy", "message": "this fork was not started"}
RETRY = {"Should-Retry": "true", "Retry-After": "1"}


@pytest.fixture(autouse=True)
def clock(monkeypatch):
    now = [0.0]
    monkeypatch.setenv("ANONA_API_KEY", API_KEY)
    monkeypatch.delenv("ANONA_COMPUTE_CAPACITY_WAIT", raising=False)
    monkeypatch.setattr(_capacity, "_monotonic", lambda: now[0])
    monkeypatch.setattr(_capacity, "_sleep", lambda s: now.__setitem__(0, now[0] + s))
    return now


@pytest.fixture
def made(gateway):
    sbx = anona_compute.Sandbox.create(api_url=gateway.url, retries=0)
    return sbx, f"/sandboxes/{sbx.sandbox_id}/fork"


def keys(gateway, path):
    return [h.get("idempotency-key") for m, p, h, _ in gateway.requests if p == path]


@pytest.mark.parametrize("by_id", [False, True])
def test_retries_a_retryable_503_with_the_same_key(gateway, made, by_id):
    sbx, path = made
    waits = []

    def fork(**kw):
        if by_id:
            return anona_compute.Sandbox.fork(sbx.sandbox_id, api_url=gateway.url, retries=0, **kw)
        return sbx.fork(**kw)

    gateway.fail(path, 503, BUSY, RETRY)
    with warnings.catch_warnings():
        warnings.simplefilter("error", anona_compute.AnonaSettingWarning)
        [copy] = fork(on_capacity_wait=waits.append)
    assert isinstance(copy, anona_compute.Sandbox)
    assert gateway.posts(path) == 2 and len(waits) == 1
    first, second = keys(gateway, path)
    assert first and second == first
    assert "Idempotency-Key" not in copy.connection_config.headers
    assert "Idempotency-Key" not in sbx.connection_config.headers
    fork()
    assert keys(gateway, path)[2] != first


@pytest.mark.parametrize("status, headers", [(503, {}), (503, {"Should-Retry": "false"}), (504, {"Should-Retry": "false"})])
def test_other_answers_are_not_retried(gateway, made, status, headers):
    sbx, path = made
    gateway.fail(path, status, {"code": status, "message": "no"}, headers)
    with pytest.raises(Exception):
        sbx.fork()
    assert gateway.posts(path) == 1


def test_a_504_and_a_409_are_retried_with_the_same_key(gateway, made):
    sbx, path = made
    gateway.fail(path, 504, {"code": 504, "message": "no answer"}, RETRY)
    busy = {"code": 409, "error_code": "idempotency_in_progress", "message": "not finished"}
    gateway.fail(path, 409, busy, RETRY)
    [copy] = sbx.fork()
    assert isinstance(copy, anona_compute.Sandbox)
    sent = keys(gateway, path)
    assert len(sent) == 3 and len(set(sent)) == 1


@pytest.mark.parametrize("header", ["headers", "api_headers"])
def test_a_callers_key_is_left_off_the_copies(gateway, made, header):
    sbx, _ = made
    mine = {header: {"idempotency-key": "my-key"}}
    [copy] = anona_compute.Sandbox.fork(sbx.sandbox_id, api_url=gateway.url, **mine)
    copy.fork()
    # This fake's copy has its parent's id, so both forks are on one path.
    first, later = keys(gateway, f"/sandboxes/{copy.sandbox_id}/fork")
    assert first == "my-key" and later and later != "my-key"


def test_the_instance_fork_runs_the_lifecycle_step_once(gateway, made, monkeypatch):
    sbx, _ = made
    settled = []
    real = LifecycleMixin._settle
    monkeypatch.setattr(LifecycleMixin, "_settle", staticmethod(lambda s, given: settled.append(s) or real(s, given)))
    copies = sbx.fork(count=2)
    assert settled == copies


def test_a_partly_failed_fork_is_returned_as_it_is(gateway, made):
    sbx, path = made
    body = [{"sandbox": gateway.sandbox_json(sbx.sandbox_id)}, {"error": {"code": 503, "message": "no room"}}]
    gateway.fail(path, 201, body)
    one, two = sbx.fork(count=2)
    assert isinstance(one, anona_compute.Sandbox) and isinstance(two, Exception)
    assert gateway.posts(path) == 1


def test_the_deadline_is_respected(gateway, made, clock):
    sbx, path = made
    gateway.fail(path, 503, BUSY, RETRY, times=100)
    with pytest.raises(Exception, match="not started"):
        sbx.fork(wait_for_capacity=3)
    assert clock[0] == pytest.approx(3)
    assert 4 <= gateway.posts(path) <= 5


def test_zero_turns_the_wait_off(gateway, made):
    sbx, path = made
    gateway.fail(path, 503, BUSY, RETRY)
    with pytest.raises(Exception, match="not started"):
        sbx.fork(wait_for_capacity=0)
    assert gateway.posts(path) == 1


FULL = {"code": 503, "error_code": "sandbox_capacity_unavailable", "message": "no room"}


def test_fork_waits_two_minutes_by_default(gateway, made, clock):
    """A copy can only start on its source's server, so a fork's default wait is
    2 minutes, not a create's 10; the variable still sets it."""
    sbx, path = made
    gateway.fail(path, 503, FULL, {"Should-Retry": "true", "Retry-After": "30"}, times=100)
    with pytest.raises(Exception):
        sbx.fork()
    assert clock[0] == pytest.approx(anona_compute.DEFAULT_FORK_WAIT_FOR_CAPACITY)
    assert anona_compute.DEFAULT_FORK_WAIT_FOR_CAPACITY == 120.0


def test_fork_wait_can_be_switched_off(gateway, made, clock):
    sbx, path = made
    gateway.fail(path, 503, FULL, {"Should-Retry": "true", "Retry-After": "30"}, times=100)
    with pytest.raises(Exception):
        sbx.fork(wait_for_capacity=0)
    assert gateway.posts(path) == 1 and clock[0] == 0
