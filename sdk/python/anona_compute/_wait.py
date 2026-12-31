"""``CapacityWaitMixin``: the capacity wait on ``create``, ``connect`` and ``fork``.

``create`` and ``fork`` also send an ``Idempotency-Key``, one per call, so that
a retry can never make a second sandbox.

It sits directly in front of ``e2b.Sandbox`` in the class order, so for
``anona_compute.desktop.Sandbox`` it wraps only the API call underneath
e2b-desktop's own ``create`` (the desktop start-up after it is never repeated).
"""

from __future__ import annotations

import uuid
from typing import Any, Optional

import e2b
from e2b.sandbox.utils import class_method_variant

from anona_compute import _capacity
from anona_compute._capacity import OnCapacityWait

_capacity.install()

_KEY = "Idempotency-Key"


class CapacityWaitMixin(e2b.Sandbox):
    def __init__(self, *args: Any, **kwargs: Any) -> None:
        super().__init__(*args, **kwargs)
        # A key belongs to one call. E2B keeps a call's headers on the sandbox
        # it returns, where a later call would send the old key again.
        kept = self.connection_config.headers
        for name in [h for h in kept if h.lower() == _KEY.lower()]:
            del kept[name]

    @classmethod
    def _key_headers(cls, kwargs: dict) -> tuple[Optional[str], dict]:
        """The key the caller put in the headers, if any, and the call's ``api_headers``."""
        headers = {k: kwargs.get(k) or cls._bound_api_params.get(k) or {} for k in ("headers", "api_headers")}
        given = {**headers["headers"], **headers["api_headers"]}
        return next((v for h, v in given.items() if h.lower() == _KEY.lower()), None), headers["api_headers"]

    @classmethod
    def create(  # type: ignore[override]
        cls,
        *args: Any,
        wait_for_capacity: Optional[float] = None,
        on_capacity_wait: Optional[OnCapacityWait] = None,
        **kwargs: Any,
    ):
        parent = super()
        # One key per call, the same on every retry. The caller's own is left as it is.
        key = kwargs.get("idempotency_key")
        if key is None:
            key = cls._key_headers(kwargs)[0]
        if key is None:
            key = kwargs["idempotency_key"] = str(uuid.uuid4())
        return _capacity.call(
            lambda: parent.create(*args, **kwargs),
            what="sandbox create",
            wait=wait_for_capacity,
            on_wait=on_capacity_wait,
            key=key,
        )

    @classmethod
    def _cls_connect_sandbox(  # type: ignore[override]
        cls,
        *args: Any,
        wait_for_capacity: Optional[float] = None,
        on_capacity_wait: Optional[OnCapacityWait] = None,
        **kwargs: Any,
    ):
        parent = super()
        return _capacity.call(
            lambda: parent._cls_connect_sandbox(*args, **kwargs),
            what="sandbox connect",
            wait=wait_for_capacity,
            on_wait=on_capacity_wait,
        )

    @classmethod
    def _cls_fork_sandbox(  # type: ignore[override]
        cls,
        *args: Any,
        wait_for_capacity: Optional[float] = None,
        on_capacity_wait: Optional[OnCapacityWait] = None,
        **kwargs: Any,
    ):
        parent = super()
        # E2B sends no Idempotency-Key on fork. One per call, the same on every
        # retry. A key the caller put in the headers is left as it is.
        key, api_headers = cls._key_headers(kwargs)
        if key is None:
            key = str(uuid.uuid4())
            kwargs["api_headers"] = {**api_headers, _KEY: key}
        # Only an error for the whole request marked Should-Retry: true is
        # retried, with the same key. A fork that made some copies and not others
        # answers 201 with an error in the place of each missing one; that is an
        # answer, returned as it is and never sent again.
        return _capacity.call(
            lambda: parent._cls_fork_sandbox(*args, **kwargs),
            what="sandbox fork",
            wait=wait_for_capacity,
            on_wait=on_capacity_wait,
            key=key,
        )

    @class_method_variant("_cls_fork_sandbox")
    def fork(  # type: ignore[override]
        self,
        timeout: Optional[int] = None,
        count: Optional[int] = None,
        *,
        wait_for_capacity: Optional[float] = None,
        on_capacity_wait: Optional[OnCapacityWait] = None,
        **kwargs: Any,
    ):
        """``e2b.Sandbox.fork`` plus the capacity wait, as on ``connect``."""
        # E2B's own fork() would drop the two wait options. This class's step,
        # not the class's outermost one: LifecycleMixin.fork has already run its own.
        return CapacityWaitMixin._cls_fork_sandbox.__func__(  # type: ignore[attr-defined]
            type(self),
            self.sandbox_id,
            timeout=timeout,
            count=count,
            wait_for_capacity=wait_for_capacity,
            on_capacity_wait=on_capacity_wait,
            **self.connection_config.get_api_params(**kwargs),
        )

    @class_method_variant("_cls_connect_sandbox")
    def connect(  # type: ignore[override]
        self,
        *args: Any,
        wait_for_capacity: Optional[float] = None,
        on_capacity_wait: Optional[OnCapacityWait] = None,
        **kwargs: Any,
    ):
        """``e2b.Sandbox.connect`` (which resumes a paused sandbox) plus the
        capacity wait: ``wait_for_capacity`` seconds (``0`` turns it off) and
        ``on_capacity_wait``, called before each wait."""
        parent = super()
        return _capacity.call(
            lambda: parent.connect(*args, **kwargs),
            what="sandbox connect",
            wait=wait_for_capacity,
            on_wait=on_capacity_wait,
        )
