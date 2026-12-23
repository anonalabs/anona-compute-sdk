"""Plan limits and rate limits come back as typed errors, against the fake gateway.

The bodies and headers are what the gateway writes: ``e2b.WritePlanLimit``
(``Should-Retry: false``, no ``Retry-After``) and the middleware's
``planRate`` (``Retry-After``, ``Should-Retry: false``).
"""

import asyncio
import email.utils
import time

import e2b
import pytest
from e2b.exceptions import AuthenticationException, RateLimitException, SandboxException

import anona_compute
from anona_compute import PlanLimitError, RateLimitedError
from anona_compute.errors import parse_retry_after
from fake_gateway import API_KEY

CREATE = "/v2/sandboxes"
NO_RETRY = {"Should-Retry": "false", "X-Request-Id": "req-123"}


def plan_limit(status, name, limit, current, message):
    return {
        "code": status,
        "message": message,
        "error_code": "plan_limit_exceeded",
        "limit_name": name,
        "limit": limit,
        "current": current,
        "plan": "free",
        "requestId": "req-123",
    }


TEMPLATES = plan_limit(403, "templates", 3, 3, "the Free plan allows 3 templates; delete one or upgrade")
CONCURRENT = plan_limit(
    429, "concurrent_sandboxes", 5, 5, "the Free plan allows 5 sandboxes at once; stop one or upgrade"
)
RATE = {
    "code": 429,
    "message": "sandbox create rate limit reached: the Free plan allows 10 sandbox creates a minute "
    "(creates_per_minute); retry in 7s, or upgrade the plan",
    "error_code": "rate_limited",
    "limit_name": "creates_per_minute",
    "limit": 10,
    "plan": "free",
    "requestId": "req-456",
}


@pytest.fixture
def key(monkeypatch):
    monkeypatch.setenv("ANONA_API_KEY", API_KEY)


def create(gateway, **kw):
    # retries=0: the E2B SDK's own retry is not under test; wait 0: neither is the capacity wait.
    return anona_compute.Sandbox.create(api_url=gateway.url, retries=0, wait_for_capacity=0, **kw)


def assert_plan_limit(err, status, name, limit, current):
    assert isinstance(err, PlanLimitError)
    assert not isinstance(err, RateLimitedError)
    assert err.error_code == "plan_limit_exceeded"
    assert err.limit_name == name
    assert (err.limit, err.current, err.plan) == (limit, current, "free")
    assert err.status == status
    assert err.request_id == "req-123"
    assert err.retry_after is None
    assert str(err).startswith(f"{status}: ")
    assert "(request req-123)" in str(err)


def test_403_plan_limit_on_create(gateway, key):
    gateway.fail(CREATE, 403, TEMPLATES, NO_RETRY)
    with pytest.raises(SandboxException) as info:  # what a 403 on create raised before
        create(gateway)
    err = info.value
    assert_plan_limit(err, 403, "templates", 3, 3)
    assert isinstance(err, anona_compute.PlanLimitSandboxError)
    assert err.status_code == 403
    assert "delete one or upgrade" in str(err)
    assert gateway.posts(CREATE) == 1


def test_403_plan_limit_on_an_anona_endpoint(sandbox, gateway):
    path = f"/v1/sandboxes/{sandbox.sandbox_id}/viewer-tokens"
    gateway.fail(path, 403, TEMPLATES, NO_RETRY)
    with pytest.raises(AuthenticationException) as info:  # what _http raised for a 403 before
        sandbox.live.token()
    err = info.value
    assert_plan_limit(err, 403, "templates", 3, 3)
    assert isinstance(err, anona_compute.PlanLimitAuthenticationError)
    assert str(err) == f"403: {TEMPLATES['message']} (request req-123)"


def test_429_plan_limit_on_create_is_still_a_rate_limit_exception(gateway, key):
    gateway.fail(CREATE, 429, CONCURRENT, NO_RETRY, times=5)
    with pytest.raises(RateLimitException) as info:  # old handlers still catch it
        create(gateway)
    err = info.value
    assert_plan_limit(err, 429, "concurrent_sandboxes", 5, 5)
    assert isinstance(err, anona_compute.PlanLimitRateLimitError)
    assert err.status_code == 429
    assert "try again later" not in str(err)  # E2B's wording; waiting will not fix this
    assert gateway.posts(CREATE) == 1  # raised at once, never waited on


def test_429_plan_limit_is_raised_at_once_with_the_wait_on(gateway, key):
    gateway.fail(CREATE, 429, CONCURRENT, NO_RETRY, times=5)
    with pytest.raises(PlanLimitError):
        anona_compute.Sandbox.create(api_url=gateway.url, retries=0, wait_for_capacity=600)
    assert gateway.posts(CREATE) == 1


def test_429_rate_limit_on_create(gateway, key):
    gateway.fail(CREATE, 429, RATE, {"Should-Retry": "false", "Retry-After": "7"})
    with pytest.raises(RateLimitException) as info:
        create(gateway)
    err = info.value
    assert isinstance(err, RateLimitedError)
    assert not isinstance(err, PlanLimitError)
    assert err.retry_after == 7
    assert err.error_code == "rate_limited"
    assert err.limit_name == "creates_per_minute"
    assert (err.limit, err.current, err.plan) == (10, None, "free")
    assert (err.status, err.status_code) == (429, 429)
    assert err.request_id == "req-456"
    assert "retry in 7s" in str(err)
    assert "(request req-456)" in str(err)


def test_429_rate_limit_on_an_anona_endpoint(sandbox, gateway):
    path = f"/v1/sandboxes/{sandbox.sandbox_id}/viewer-tokens"
    gateway.fail(path, 429, RATE, {"Retry-After": "7", "X-Request-Id": "req-456"})
    with pytest.raises(RateLimitedError) as info:
        sandbox.live.token()
    err = info.value
    assert isinstance(err, RateLimitException)
    assert not isinstance(err, PlanLimitError)
    assert err.retry_after == 7
    assert err.limit_name == "creates_per_minute"
    assert str(err) == f"429: {RATE['message']} (request req-456)"


def test_unrelated_403_is_a_plain_authentication_error(sandbox, gateway):
    path = f"/v1/sandboxes/{sandbox.sandbox_id}/viewer-tokens"
    gateway.fail(path, 403, {"code": 403, "message": "API key is not allowed here"})
    with pytest.raises(AuthenticationException) as info:
        sandbox.live.token()
    assert type(info.value) is AuthenticationException
    assert not isinstance(info.value, PlanLimitError)


def test_unrelated_403_on_create_is_a_plain_sandbox_exception(gateway, key):
    gateway.fail(CREATE, 403, {"code": 403, "message": "team is disabled"})
    with pytest.raises(SandboxException) as info:
        create(gateway)
    assert type(info.value) is SandboxException
    assert info.value.status_code == 403


def test_bad_key_is_a_plain_authentication_error(gateway, monkeypatch):
    monkeypatch.setenv("ANONA_API_KEY", "e2b_" + "f" * 40)
    with pytest.raises(AuthenticationException) as info:
        create(gateway)
    assert type(info.value) is AuthenticationException


@pytest.mark.parametrize(
    "status,code",
    [(402, "credit_exhausted"), (403, "sandbox_quota_exceeded"), (403, "public_ports_paid_only")],
)
def test_other_error_codes_are_not_plan_limits(gateway, key, status, code):
    gateway.fail(CREATE, status, {"code": status, "message": "no", "error_code": code}, NO_RETRY)
    with pytest.raises(SandboxException) as info:
        create(gateway)
    assert type(info.value) is SandboxException


def test_async_create_gets_the_typed_error(gateway, key):
    gateway.fail(CREATE, 429, CONCURRENT, NO_RETRY)

    async def run():
        await e2b.AsyncSandbox.create(api_url=gateway.url, api_key=API_KEY, retries=0)

    with pytest.raises(RateLimitException) as info:
        asyncio.run(run())
    assert_plan_limit(info.value, 429, "concurrent_sandboxes", 5, 5)


def test_parse_retry_after():
    assert parse_retry_after("7") == 7
    assert parse_retry_after("1.5") == 1.5
    assert parse_retry_after("-3") == 0
    assert parse_retry_after(None) is None
    assert parse_retry_after("") is None
    assert parse_retry_after("soon") is None
    now = time.time()
    date = email.utils.formatdate(now + 30, usegmt=True)
    assert 28 <= parse_retry_after(date, now=now) <= 31


def test_error_code_constants_are_exported():
    assert anona_compute.PLAN_LIMIT_EXCEEDED == "plan_limit_exceeded"
    assert anona_compute.RATE_LIMITED == "rate_limited"
    assert PlanLimitError.error_code == anona_compute.PLAN_LIMIT_EXCEEDED
    assert anona_compute.RateLimitedError.error_code == anona_compute.RATE_LIMITED
