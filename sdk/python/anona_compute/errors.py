"""Typed errors for plan limits and rate limits.

The API refuses a request in two ways that both can answer ``429``, and they
need opposite handling:

- ``PlanLimitError``: the team is at one of its plan's limits (``error_code``
  ``plan_limit_exceeded``). Waiting does not clear it; stopping or deleting
  something, or upgrading the plan, does. ``retry_after`` is always ``None``.
  It is ``429`` for a limit on what runs at once (``concurrent_sandboxes``,
  ``concurrent_vcpu``, ``concurrent_at_max_size``) and ``403`` for every
  other limit (``templates``, ``api_keys``, ``paused_sandboxes``, ...).
- ``RateLimitedError``: too many requests in a short time (``error_code``
  ``rate_limited``). Retry after ``retry_after`` seconds.

Each concrete class also subclasses the E2B exception the same response
raised before, so ``except RateLimitException`` (and ``except
SandboxException`` / ``except AuthenticationException`` for a ``403``) keep
working.
"""

from __future__ import annotations

import email.utils
import json
import time
from typing import Any, Mapping, Optional

from e2b.exceptions import AuthenticationException, RateLimitException, SandboxException

PLAN_LIMIT_EXCEEDED = "plan_limit_exceeded"
RATE_LIMITED = "rate_limited"


class _LimitDetails:
    """Fields shared by ``PlanLimitError`` and ``RateLimitedError``."""

    error_code: Optional[str] = None
    """The API's ``error_code``: ``plan_limit_exceeded`` or ``rate_limited``."""
    limit_name: Optional[str] = None
    """Which limit, e.g. ``concurrent_sandboxes``, ``templates`` or ``creates_per_minute``."""
    limit: Optional[int] = None
    """The plan's value for the limit, in the limit's own unit."""
    current: Optional[int] = None
    """What is in use now (plan limits only)."""
    plan: Optional[str] = None
    """The team's plan id, e.g. ``free``."""
    status: int = 0
    """HTTP status of the refusal."""
    request_id: Optional[str] = None
    """The request id, for a support ticket."""
    retry_after: Optional[float] = None
    """Seconds to wait before retrying; ``None`` for a plan limit."""
    api_message: str = ""
    """The API's own message, without the status or request id."""


class PlanLimitError(_LimitDetails, Exception):
    """A refusal at a plan limit. Retrying as is will not succeed: free up
    the resource named by ``limit_name`` or upgrade ``plan``.

    Catch this class; the concrete one raised also subclasses the E2B
    exception older code caught for the same response."""

    error_code: Optional[str] = PLAN_LIMIT_EXCEEDED


class PlanLimitRateLimitError(PlanLimitError, RateLimitException):
    """A ``429`` plan limit (what runs at once). Also a ``RateLimitException``."""


class PlanLimitSandboxError(PlanLimitError, SandboxException):
    """A ``403`` plan limit from a sandbox call such as ``Sandbox.create``.
    Also a ``SandboxException``, which the E2B SDK raises for a ``403``."""


class PlanLimitAuthenticationError(PlanLimitError, AuthenticationException):
    """A ``403`` plan limit from an Anona endpoint (live view, SSH, help, ...).
    Also an ``AuthenticationException``, which those calls raise for a ``403``."""


class RateLimitedError(_LimitDetails, RateLimitException):
    """A ``429`` rate limit: retry after ``retry_after`` seconds. Also a
    ``RateLimitException``. Never a ``PlanLimitError``."""

    error_code: Optional[str] = RATE_LIMITED


def parse_retry_after(value: Optional[str], now: Optional[float] = None) -> Optional[float]:
    """Seconds in a ``Retry-After`` header: a number of seconds or an HTTP
    date. ``None`` when missing or unreadable."""
    v = (value or "").strip()
    if not v:
        return None
    try:
        secs = float(v)
    except ValueError:
        try:
            when = email.utils.parsedate_to_datetime(v)
        except (TypeError, ValueError):
            return None
        if when is None:
            return None
        secs = when.timestamp() - (time.time() if now is None else now)
    if secs != secs:  # NaN
        return None
    return max(secs, 0.0)


def _int(v: Any) -> Optional[int]:
    return v if isinstance(v, int) and not isinstance(v, bool) else None


def _str(v: Any) -> Optional[str]:
    return v if isinstance(v, str) and v else None


def _header(headers: Any, name: str) -> Optional[str]:
    if headers is None:
        return None
    try:
        v = headers.get(name)
        if v is None and isinstance(headers, Mapping):
            low = name.lower()
            v = next((val for k, val in headers.items() if str(k).lower() == low), None)
        return None if v is None else str(v)
    except Exception:
        return None


def _body(content: Any) -> dict:
    try:
        parsed = json.loads(content or b"")
    except (ValueError, TypeError):
        return {}
    return parsed if isinstance(parsed, dict) else {}


_PLAN_LIMIT_CLASS = {
    RateLimitException: PlanLimitRateLimitError,
    SandboxException: PlanLimitSandboxError,
    AuthenticationException: PlanLimitAuthenticationError,
}


def upgrade(
    old: Exception,
    status: int,
    body: Mapping[str, Any],
    headers: Any,
    message: Optional[str] = None,
) -> Exception:
    """The typed error for a response that raised ``old``, or ``old`` itself.

    Only an exception of exactly ``RateLimitException``, ``SandboxException``
    or ``AuthenticationException`` is replaced, by a subclass of the same
    class, so what ``old`` was caught by still catches the result. ``message``
    is the replacement's text; by default it is built from the response."""
    old_cls = type(old)
    code = _str(body.get("error_code"))
    request_id = _header(headers, "X-Request-Id") or _str(body.get("requestId"))
    api_message = str(body.get("message") or "")
    suffix = f" (request {request_id})" if request_id else ""
    err: Any
    if code == PLAN_LIMIT_EXCEEDED and old_cls in _PLAN_LIMIT_CLASS:
        cls = _PLAN_LIMIT_CLASS[old_cls]
        err = cls(message or f"{status}: {api_message or 'plan limit reached'}{suffix}")
        err.current = _int(body.get("current"))
        err.retry_after = None
    elif status == 429 and old_cls is RateLimitException and code != PLAN_LIMIT_EXCEEDED:
        err = RateLimitedError(message or f"{old}{suffix}")
        err.retry_after = parse_retry_after(_header(headers, "Retry-After"))
    else:
        return old
    err.error_code = code
    err.limit_name = _str(body.get("limit_name"))
    err.limit = _int(body.get("limit"))
    err.plan = _str(body.get("plan"))
    err.status = status
    err.request_id = request_id
    err.api_message = api_message
    if isinstance(err, SandboxException):
        err.status_code = status
    return err


def upgrade_from_response(old: Exception, res: Any) -> Exception:
    """``upgrade`` for an E2B API response (``status_code``, ``headers``, ``content``)."""
    return upgrade(
        old,
        int(getattr(res, "status_code", 0) or 0),
        _body(getattr(res, "content", b"")),
        getattr(res, "headers", None),
    )
