"""Help requests: an agent asks for a person, and waits.

On for every team. A deployment can still turn it off for a team; there every route answers ``404`` and
``ask_for_help`` raises ``NotFoundException``.

Gateway contract (Anona routes, not E2B):

- From outside the sandbox, with your API key: ``POST /v1/sandboxes/{id}/help-requests``,
  ``GET /v1/sandboxes/{id}/help-requests/{request}`` (``?wait=N`` long-polls, at most 50 s) and
  ``POST .../{request}/done``.
- From inside the sandbox, with the sandbox's own token (``ANONA_HELP_TOKEN``, at ``ANONA_HELP_URL``, set by
  the platform at create): ``POST /v1/sandbox-help/requests`` and ``GET /v1/sandbox-help/requests/{request}``.
  The token can only raise and read requests for its own sandbox; it carries no API key.

The team is told by webhook (event ``sandbox.help_requested``) or, with no webhook, by email, and a person
opens the live view, does the step, and marks the request done. ``ask_for_help`` waits for that.
"""

from __future__ import annotations

import os
import time
from dataclasses import dataclass, field
from typing import Any, Callable, Dict, Optional
from urllib.parse import quote

import httpx
from e2b.connection_config import ConnectionConfig
from e2b.exceptions import InvalidArgumentException, NotFoundException

from anona_compute._guard import refuses_unknown
from anona_compute._http import _error, get_json, post_json

#: Longest single long-poll the gateway honours (helprequests.MaxWait).
POLL_SECONDS = 45
#: Default time to wait for a person, and the longest a request may be given.
DEFAULT_TIMEOUT = 900
MAX_TIMEOUT = 14400
#: Longest ``reason`` and ``message`` the gateway accepts, in characters after trimming (helprequests.MaxReason,
#: helprequests.MaxMessage).
MAX_REASON = 120
MAX_MESSAGE = 2000

#: Slack on top of a long-poll's hold time before the client gives up on the response.
POLL_TIMEOUT_MARGIN = 20

_HELP_ENV_FILE = "/run/anona/help.env"
_SANDBOX_ID_FILE = "/run/anona/sandbox-id"


@dataclass
class HelpRequest:
    """One help request. ``status`` is ``open``, ``done`` or ``timed_out``."""

    id: str
    sandbox_id: str
    reason: str
    message: str
    status: str
    expires_at: str
    resolved_at: Optional[str] = None
    resolved_by: str = ""
    created_at: str = ""
    sandbox_name: str = ""
    #: Opens the sandbox's live view with control, so whoever holds it can drive the sandbox: treat it as a secret.
    #: Only the answer to a create has it, and it is left out of ``repr``.
    live_view_url: Optional[str] = field(default=None, repr=False, compare=False)

    @property
    def done(self) -> bool:
        return self.status == "done"

    @property
    def timed_out(self) -> bool:
        return self.status == "timed_out"

    @classmethod
    def _from(cls, d: Dict[str, Any]) -> "HelpRequest":
        return cls(
            id=d.get("id", ""),
            sandbox_id=d.get("sandboxId", ""),
            reason=d.get("reason", ""),
            message=d.get("message", ""),
            status=d.get("status", ""),
            expires_at=d.get("expiresAt", ""),
            resolved_at=d.get("resolvedAt") or None,
            resolved_by=d.get("resolvedBy", ""),
            created_at=d.get("createdAt", ""),
            sandbox_name=d.get("sandboxName", ""),
            live_view_url=d.get("liveViewUrl") or None,
        )


def _check(reason: str, message: Optional[str], timeout: float) -> int:
    if not isinstance(reason, str) or not reason.strip() or len(reason.strip()) > MAX_REASON:
        raise InvalidArgumentException(f"reason is required: short text of at most {MAX_REASON} characters")
    if message is not None and (not isinstance(message, str) or len(message.strip()) > MAX_MESSAGE):
        raise InvalidArgumentException(f"message must be text of at most {MAX_MESSAGE} characters")
    if isinstance(timeout, bool) or not isinstance(timeout, (int, float)) or not 30 <= timeout <= MAX_TIMEOUT:
        raise InvalidArgumentException(f"timeout must be 30 to {MAX_TIMEOUT} seconds")
    return int(timeout)


def _wait(
    get: Callable[[str, int], Dict[str, Any]],
    first: Dict[str, Any],
    timeout: int,
    clock: Callable[[], float],
) -> HelpRequest:
    """Long-poll ``get(request_id, wait_seconds)`` until the request is not open or ``timeout`` passes."""
    started = clock()
    cur = first
    while cur.get("status") == "open":
        left = timeout - (clock() - started)
        if left <= 0:
            break
        cur = get(cur["id"], max(1, min(POLL_SECONDS, int(left))))
    return HelpRequest._from(cur)


def _poll_timeout(config: ConnectionConfig, wait: int) -> Optional[float]:
    """Per-request timeout for a long-poll: the hold plus a margin, never below the client's own timeout."""
    if not wait:
        return None
    t = float(wait) + POLL_TIMEOUT_MARGIN
    own = config.request_timeout
    return max(t, float(own)) if own else t


_ALIASES = dict.fromkeys(("timeoutSeconds", "timeout_seconds"), "did you mean timeout?")


class Help:
    """``sandbox.help``: ask a person for help from outside the sandbox, with your API key."""

    def __init__(self, sandbox_id: str, config: ConnectionConfig):
        self._sandbox_id = sandbox_id
        self._config = config

    @property
    def _path(self) -> str:
        return f"/v1/sandboxes/{quote(self._sandbox_id, safe='')}/help-requests"

    @refuses_unknown(_ALIASES)
    def request(self, reason: str, message: Optional[str] = None, timeout: float = DEFAULT_TIMEOUT) -> HelpRequest:
        """Raise a request and return at once. ``timeout`` is how long it stays open."""
        t = _check(reason, message, timeout)
        body: Dict[str, Any] = {"reason": reason.strip(), "timeoutSeconds": t}
        if message:
            body["message"] = message
        return HelpRequest._from(post_json(self._config, self._path, body) or {})

    def get(self, request_id: str, wait: int = 0) -> HelpRequest:
        """Read a request; ``wait`` seconds (at most 50) long-polls while it is open."""
        suffix = f"?wait={int(wait)}" if wait else ""
        return HelpRequest._from(get_json(self._config, f"{self._path}/{quote(request_id, safe='')}{suffix}",
                     _poll_timeout(self._config, int(wait))) or {})

    def done(self, request_id: str) -> HelpRequest:
        """Mark a request done, which releases the agent waiting on it. Needs a key allowed to manage integrations."""
        return HelpRequest._from(post_json(self._config, f"{self._path}/{quote(request_id, safe='')}/done", {}) or {})

    @refuses_unknown(_ALIASES)
    def ask(
        self,
        reason: str,
        message: Optional[str] = None,
        wait: bool = True,
        timeout: float = DEFAULT_TIMEOUT,
        _clock: Callable[[], float] = time.monotonic,
    ) -> HelpRequest:
        """Raise a request and, with ``wait=True``, wait until a person marks it done or ``timeout`` passes.

        Returns the request: check ``.done`` or ``.timed_out``. With ``wait=False`` it returns the open request.
        """
        req = self.request(reason, message, timeout)
        if not wait:
            return req
        first = {"id": req.id, "status": req.status, "sandboxId": req.sandbox_id, "reason": req.reason,
                 "message": req.message, "expiresAt": req.expires_at}
        return _wait(
            lambda rid, w: _raw_get(self._config, f"{self._path}/{quote(rid, safe='')}?wait={w}", w),
            first,
            _check(reason, message, timeout),
            _clock,
        )


def _raw_get(config: ConnectionConfig, path: str, wait: int = 0) -> Dict[str, Any]:
    return get_json(config, path, _poll_timeout(config, wait)) or {}


# ---------------------------------------------------------------- inside the sandbox

def _read_env_file(path: str) -> Dict[str, str]:
    out: Dict[str, str] = {}
    try:
        with open(path) as f:
            for line in f:
                k, sep, v = line.rstrip("\n").partition("=")
                if sep:
                    out[k] = v
    except OSError:
        pass
    return out


def sandbox_credentials(env: Optional[Dict[str, str]] = None) -> Optional[tuple]:
    """``(url, token, sandbox_id)`` from inside a sandbox that may ask for help, else ``None``.

    ``sandbox_id`` is ``""`` when the guest does not know it; the token names the sandbox itself."""
    env = dict(os.environ if env is None else env)
    url, token = env.get("ANONA_HELP_URL", ""), env.get("ANONA_HELP_TOKEN", "")
    if not (url and token):
        f = _read_env_file(_HELP_ENV_FILE)
        url, token = url or f.get("ANONA_HELP_URL", ""), token or f.get("ANONA_HELP_TOKEN", "")
    sandbox = env.get("ANONA_SANDBOX_ID", "")
    if not sandbox:
        sandbox = _first_line(_SANDBOX_ID_FILE)
    if not (url and token):
        return None
    return url.rstrip("/"), token, sandbox


def _first_line(path: str) -> str:
    try:
        with open(path) as f:
            return f.readline().strip()
    except OSError:
        return ""


@refuses_unknown(_ALIASES)
def ask_for_help(
    reason: str,
    message: Optional[str] = None,
    wait: bool = True,
    timeout: float = DEFAULT_TIMEOUT,
    *,
    env: Optional[Dict[str, str]] = None,
    transport: Optional[httpx.BaseTransport] = None,
    _clock: Callable[[], float] = time.monotonic,
) -> HelpRequest:
    """From inside a sandbox: ask a person for help and wait until they mark it done.

    Uses ``ANONA_HELP_TOKEN`` and ``ANONA_HELP_URL``, which the platform puts in the sandbox when help
    requests are on for your team; no API key is needed or used. Raises ``NotFoundException`` when they are
    not there (not enabled for this sandbox, or it was created before it was). Never put a password or code
    in ``reason`` or ``message``: the person types it themselves in the live view.
    """
    creds = sandbox_credentials(env)
    if creds is None:
        raise NotFoundException("help requests are not enabled for this sandbox")
    url, token, sandbox = creds
    t = _check(reason, message, timeout)
    headers = {"X-Anona-Help-Token": token, "Accept": "application/json"}
    if sandbox:  # optional: the token already names the sandbox
        headers["X-Anona-Sandbox"] = sandbox
    with httpx.Client(base_url=url, headers=headers, timeout=POLL_SECONDS + 20, transport=transport) as c:

        def call(method: str, path: str, body: Optional[Dict[str, Any]] = None) -> Dict[str, Any]:
            resp = c.request(method, path, json=body)
            if resp.status_code >= 400:
                raise _error(resp)
            return resp.json()

        body: Dict[str, Any] = {"reason": reason.strip(), "timeoutSeconds": t}
        if message:
            body["message"] = message
        first = call("POST", "/v1/sandbox-help/requests", body)
        if not wait:
            return HelpRequest._from(first)
        return _wait(lambda rid, w: call("GET", f"/v1/sandbox-help/requests/{quote(rid, safe='')}?wait={w}"), first, t, _clock)
