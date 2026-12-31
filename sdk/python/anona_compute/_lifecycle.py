"""``LifecycleMixin``: a longer request timeout for pause, connect, create and fork.

These calls can take longer than E2B's 60 s request timeout when many sandboxes
are busy. They get six minutes unless the caller set a request timeout. A pause
or connect whose connection is cut is then checked against the sandbox's state
before it is reported as failed. A pause is never sent again. A connect that did
take effect is sent once more, to get what only its answer carries (the traffic
access token); the sandbox is running, so it changes nothing else.

It sits in front of ``CapacityWaitMixin`` in the class order.
"""

from __future__ import annotations

import time
from typing import Any, Callable, Mapping, Optional, TypeVar
from urllib.parse import quote

import e2b
import httpx
from e2b.connection_config import REQUEST_TIMEOUT, ApiParams, ConnectionConfig
from e2b.sandbox.utils import class_method_variant
from packaging.version import Version

from anona_compute._http import get_json

LIFECYCLE_TIMEOUT = 360.0
"""Seconds: the request timeout of pause, connect, create and fork when the caller set none."""

# How the state is read after a cut call. Tests shorten it.
STATE_CHECK_DELAYS = (0.0, 1.0, 2.0, 4.0, 8.0, 8.0)
STATE_CHECK_BUDGET = 30.0
STATE_CHECK_TIMEOUT = 5.0
RECONNECT_TIMEOUT = 30.0
"""The longest the one extra connect may take."""

_sleep: Callable[[float], None] = time.sleep
_monotonic: Callable[[], float] = time.monotonic

# The request may have reached the server and the answer was lost. A connection
# that never opened (ConnectError, ConnectTimeout, ...) is not one of these.
_CUT = (httpx.ReadTimeout, httpx.ReadError, httpx.WriteTimeout, httpx.WriteError, httpx.RemoteProtocolError)

T = TypeVar("T")


def _reached(config: ConnectionConfig, sandbox_id: str, want: str) -> Optional[dict]:
    """``GET /sandboxes/{id}`` once the sandbox is in ``want``, or ``None`` if that is not seen in time."""
    end = _monotonic() + STATE_CHECK_BUDGET
    for delay in STATE_CHECK_DELAYS:
        if _monotonic() + delay >= end:
            break
        _sleep(delay)
        try:
            body = get_json(
                config,
                f"/sandboxes/{quote(sandbox_id, safe='')}",
                timeout=max(0.001, min(STATE_CHECK_TIMEOUT, end - _monotonic())),
            )
        except Exception:  # the read failed too; try again
            continue
        # ``pausing``: a pause has begun and is not finished, though the state reads paused.
        if body and body.get("state") == want and not body.get("pausing"):
            return body
    return None


def _or_state(
    action: Callable[[], T],
    config: Callable[[], ConnectionConfig],
    sandbox_id: str,
    want: str,
    recovered: Callable[[dict], T],
) -> T:
    """Run ``action``. If its connection is cut and the sandbox turns out to be in
    ``want``, return ``recovered(body)``; otherwise raise the original error."""
    try:
        return action()
    except _CUT:
        body = _reached(config(), sandbox_id, want)
        if body is None:
            raise
        return recovered(body)


def _reconnect_timeout(own: Optional[float]) -> float:
    """The request timeout of the one extra connect: the caller's if it is shorter."""
    return min(own or RECONNECT_TIMEOUT, RECONNECT_TIMEOUT)


def _connection_opts(kwargs: Mapping[str, Any]) -> dict:
    return {k: v for k, v in kwargs.items() if k in ApiParams.__annotations__}


class LifecycleMixin(e2b.Sandbox):
    # The request timeout the caller gave when this object was made, if any.
    _anona_request_timeout: Optional[float] = None

    @classmethod
    def _given_timeout(cls, kwargs: Mapping[str, Any]) -> Optional[float]:
        """The caller's request timeout for a class-level call, or ``None``."""
        own = kwargs.get("request_timeout")
        return own if own is not None else cls._bound_api_params.get("request_timeout")

    def _own_timeout(self, kwargs: Mapping[str, Any]) -> Optional[float]:
        """The caller's request timeout for a call on this sandbox: the call's, else the one it was made with."""
        own = kwargs.get("request_timeout")
        if own is not None:
            return own
        bound = self.connection_config.request_timeout
        if bound != REQUEST_TIMEOUT:
            return 0 if bound is None else bound
        return self._anona_request_timeout

    @staticmethod
    def _settle(sandbox: Any, given: Optional[float]) -> Any:
        """Keep the longer timeout off the later calls of a sandbox made with it."""
        sandbox._anona_request_timeout = given
        # 0 is e2b's "no timeout", which the config holds as None.
        sandbox.connection_config.request_timeout = REQUEST_TIMEOUT if given is None else (given or None)
        return sandbox

    def _timed(self, kwargs: dict) -> dict:
        own = self._own_timeout(kwargs)
        return {**kwargs, "request_timeout": LIFECYCLE_TIMEOUT if own is None else own}

    # create

    @classmethod
    def _create(cls, *args: Any, **kwargs: Any):  # type: ignore[override]
        given = cls._given_timeout(kwargs)
        if given is None:
            kwargs["request_timeout"] = LIFECYCLE_TIMEOUT
        return cls._settle(super()._create(*args, **kwargs), given)

    # connect

    @classmethod
    def _cls_connect_sandbox(cls, *args: Any, **kwargs: Any):  # type: ignore[override]
        parent = super()
        given = cls._given_timeout(kwargs)
        sandbox_id = args[0] if args else kwargs["sandbox_id"]
        timed = {**kwargs, "request_timeout": LIFECYCLE_TIMEOUT} if given is None else kwargs

        def params() -> ApiParams:
            return cls._resolve_api_params(**_connection_opts(kwargs))

        def connected(body: dict):
            try:
                again = {**kwargs, "request_timeout": _reconnect_timeout(given), "wait_for_capacity": 0}
                return parent._cls_connect_sandbox(*args, **again)
            except Exception:  # the sandbox runs; answer from the state read
                pass
            headers = {"E2b-Sandbox-Id": sandbox_id, "E2b-Sandbox-Port": str(ConnectionConfig.envd_port)}
            token = body.get("envdAccessToken")
            if token:
                headers["X-Access-Token"] = token
            return cls(
                sandbox_id=sandbox_id,
                sandbox_domain=body.get("domain"),
                envd_version=Version(body["envdVersion"]),
                envd_access_token=token,
                # The state read does not carry the traffic access token.
                traffic_access_token=None,
                connection_config=ConnectionConfig(
                    extra_sandbox_headers=headers, logger=kwargs.get("logger"), **params()
                ),
            )

        sandbox = _or_state(
            lambda: parent._cls_connect_sandbox(*args, **timed),
            lambda: ConnectionConfig(**params()),
            sandbox_id,
            "running",
            connected,
        )
        return cls._settle(sandbox, given)

    @class_method_variant("_cls_connect_sandbox")
    def connect(self, *args: Any, **kwargs: Any):  # type: ignore[override]
        parent = super()
        timed = self._timed(kwargs)

        def connected(_body: dict):
            # Once more, so that a new ``timeout`` is applied. The sandbox runs either way.
            try:
                again = {**timed, "request_timeout": _reconnect_timeout(timed["request_timeout"]), "wait_for_capacity": 0}
                parent.connect(*args, **again)
            except Exception:
                pass
            return self

        return _or_state(
            lambda: parent.connect(*args, **timed),
            lambda: ConnectionConfig(**self.connection_config.get_api_params(**_connection_opts(kwargs))),
            self.sandbox_id,
            "running",
            connected,
        )

    # pause (``beta_pause`` comes through here too)

    @classmethod
    def _cls_pause(cls, *args: Any, **kwargs: Any):  # type: ignore[override]
        parent = super()
        sandbox_id = args[0] if args else kwargs["sandbox_id"]
        timed = {**kwargs, "request_timeout": LIFECYCLE_TIMEOUT} if cls._given_timeout(kwargs) is None else kwargs
        return _or_state(
            lambda: parent._cls_pause(*args, **timed),
            lambda: ConnectionConfig(**cls._resolve_api_params(**_connection_opts(kwargs))),
            sandbox_id,
            "paused",
            lambda _body: True,
        )

    @class_method_variant("_cls_pause")
    def pause(self, *args: Any, **kwargs: Any):  # type: ignore[override]
        """``e2b.Sandbox.pause``, with a six minute request timeout unless you set one."""
        parent = super()
        timed = self._timed(kwargs)
        return _or_state(
            lambda: parent.pause(*args, **timed),
            lambda: ConnectionConfig(**self.connection_config.get_api_params(**_connection_opts(kwargs))),
            self.sandbox_id,
            "paused",
            lambda _body: True,
        )

    # fork

    @classmethod
    def _cls_fork_sandbox(cls, *args: Any, **kwargs: Any):  # type: ignore[override]
        given = cls._given_timeout(kwargs)
        if given is None:
            kwargs["request_timeout"] = LIFECYCLE_TIMEOUT
        forks = super()._cls_fork_sandbox(*args, **kwargs)
        return [f if isinstance(f, Exception) else cls._settle(f, given) for f in forks]

    @class_method_variant("_cls_fork_sandbox")
    def fork(self, *args: Any, **kwargs: Any):  # type: ignore[override]
        """``e2b.Sandbox.fork``, with a six minute request timeout unless you set one."""
        given = self._own_timeout(kwargs)
        forks = super().fork(*args, **self._timed(kwargs))
        return [f if isinstance(f, Exception) else self._settle(f, given) for f in forks]
