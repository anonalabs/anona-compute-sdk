"""``anona_compute.Sandbox``: the stock ``e2b.Sandbox`` plus Anona defaults and extras."""

from __future__ import annotations

import os
from typing import Any, Literal, Unpack

from e2b.connection_config import ApiParams, ConnectionConfig

from anona_compute._capacity import OnCapacityWait
from anona_compute._config import DEFAULT_DOMAIN, compute_key
from anona_compute._wait import CapacityWaitMixin
from anona_compute.help import DEFAULT_TIMEOUT, Help, HelpRequest
from anona_compute.idle import IdlePause
from anona_compute.live import Live
from anona_compute.rollback import ROLLBACK_TIMEOUT, RollbackResult, rollback as _rollback
from anona_compute.spot import spot_metadata
from anona_compute.ssh import Ssh
from anona_compute.tailscale import tailscale_metadata


SandboxSize = Literal["small", "medium", "large", "xl"]
SIZES: tuple[str, ...] = ("small", "medium", "large", "xl")
_SIZE_ALIASES = {"s": "small", "m": "medium", "l": "large", "xlarge": "xl", "x-large": "xl"}

# The E2B SDK cannot send the create body's ``size`` (an Anona extension), so
# the size rides in this metadata key; the gateway consumes it and never
# stores it as metadata.
SIZE_METADATA_KEY = "anona.size"


def size_metadata(size: str, metadata: dict[str, str] | None = None) -> dict[str, str]:
    """Return ``metadata`` with the sandbox size set (small, medium, large or xl)."""
    name = _SIZE_ALIASES.get(size.strip().lower(), size.strip().lower())
    if name not in SIZES:
        raise ValueError(f"unknown sandbox size {size!r}: use one of {', '.join(SIZES)}")
    out = dict(metadata or {})
    out[SIZE_METADATA_KEY] = name
    return out


def _with_metadata(args: tuple, kwargs: dict, update) -> tuple[tuple, dict]:
    """Apply ``update`` to the create metadata, whether it was passed positionally or by keyword."""
    if len(args) >= 2:  # timeout, metadata given positionally
        lst = list(args)
        lst[1] = update(lst[1])
        return tuple(lst), kwargs
    kwargs["metadata"] = update(kwargs.get("metadata"))
    return args, kwargs


def anona_defaults() -> ApiParams:
    """API params that point the SDK at Anona unless E2B_* variables say otherwise."""
    params: ApiParams = {}
    if not os.getenv("E2B_DOMAIN"):
        params["domain"] = os.getenv("ANONA_DOMAIN") or DEFAULT_DOMAIN
    key = compute_key(os.getenv("ANONA_API_KEY"))
    if not os.getenv("E2B_API_KEY") and key:
        params["api_key"] = key
    if not os.getenv("E2B_API_URL") and os.getenv("ANONA_API_URL"):
        params["api_url"] = os.environ["ANONA_API_URL"]
    return params


class Sandbox(CapacityWaitMixin):
    """Every ``e2b.Sandbox`` method works unchanged; ``live``, ``ssh`` and ``idle_pause`` are added,
    and ``create`` and ``connect`` wait for capacity when the fleet is full."""

    @classmethod
    def _resolve_api_params(cls, **opts: Unpack[ApiParams]) -> ApiParams:
        merged = dict(anona_defaults())
        resolved = super()._resolve_api_params(**opts)
        merged.update({k: v for k, v in resolved.items() if v is not None})
        return merged  # type: ignore[return-value]

    @classmethod
    def create(  # type: ignore[override]
        cls,
        template: str | None = None,
        *args: Any,
        size: str | None = None,
        spot: bool = False,
        tailscale: bool = False,
        wait_for_capacity: float | None = None,
        on_capacity_wait: OnCapacityWait | None = None,
        **kwargs: Any,
    ):
        """``e2b.Sandbox.create`` plus ``size``, ``spot``, ``tailscale`` and the capacity wait.

        ``size`` is small, medium, large or xl. A size decides the sandbox's
        vCPU, memory and disk; without one the sandbox runs at the smallest
        size its template allows. A size below the template's minimum, or not in your plan, is
        refused with the sizes that would work.

        ``spot=True`` asks for Tide capacity (Standard, which runs until you stop it, is the default): half price, but the sandbox can be
        stopped at any time after a warning (see ``anona_compute.interruption``),
        and it cannot be paused, forked, snapshotted or resumed. Not with
        ``auto_pause``. Without Tide capacity free the create fails rather than
        running on Standard capacity.

        ``tailscale=True`` joins the sandbox to your tailnet (connect Tailscale for the team first, or
        the create is refused); ``anona_compute.tailscale_status`` reads the membership. Not with a
        snapshot.

        When the fleet is full the API answers ``503`` with ``Should-Retry:
        true`` and ``Retry-After`` while a host starts. The create then waits
        and tries again, for up to ``wait_for_capacity`` seconds (default 600,
        or ``configure(wait_for_capacity=...)``, or ``ANONA_COMPUTE_CAPACITY_WAIT``;
        ``0`` turns it off), calling ``on_capacity_wait`` before each wait. Any
        other error is raised at once.
        """
        if size is not None:
            args, kwargs = _with_metadata(args, kwargs, lambda md: size_metadata(size, md))
        if spot:
            args, kwargs = _with_metadata(args, kwargs, spot_metadata)
        if tailscale:
            args, kwargs = _with_metadata(args, kwargs, tailscale_metadata)
        return super().create(
            template, *args, wait_for_capacity=wait_for_capacity, on_capacity_wait=on_capacity_wait, **kwargs
        )

    @property
    def live(self) -> Live:
        """Live view: ``token()``, ``url()``, ``revoke_all()``."""
        return Live(self.sandbox_id, self.connection_config)

    @property
    def ssh(self) -> Ssh:
        """SSH: ``certificate(public_key)`` and ``config()``."""
        return Ssh(self.sandbox_id, self.connection_config)

    @property
    def help(self) -> Help:
        """Help requests from outside: ``request()``, ``get()``, ``done()``, ``ask()``."""
        return Help(self.sandbox_id, self.connection_config)

    def ask_for_help(
        self, reason: str, message: str | None = None, wait: bool = True, timeout: float = DEFAULT_TIMEOUT
    ) -> HelpRequest:
        """Ask a person for help on this sandbox and wait until they mark it done (``.done``) or ``timeout``
        seconds pass (``.timed_out``).

        With your API key and a sandbox ID, from your own code. For the agent inside the sandbox, use
        ``anona_compute.ask_for_help`` instead, which needs no API key.
        """
        return self.help.ask(reason, message, wait=wait, timeout=timeout)

    def rollback(self, snapshot_id: str, timeout: float = ROLLBACK_TIMEOUT) -> RollbackResult:
        """Put this running sandbox back to ``snapshot_id`` (an ID or name of a snapshot taken of it), in place.

        The sandbox keeps its ID, preview URLs, network rules, metadata and deadline; its memory and disk
        become the snapshot's. Files written since are gone and open commands are disconnected. If it fails
        partway, the error names a snapshot of the state from just before, which is kept.
        """
        return _rollback(self.connection_config, self.sandbox_id, snapshot_id, timeout)

    @classmethod
    def rollback_sandbox(
        cls, sandbox_id: str, snapshot_id: str, timeout: float = ROLLBACK_TIMEOUT, **opts: Unpack[ApiParams]
    ) -> RollbackResult:
        """``rollback`` by sandbox ID, without connecting to the sandbox first."""
        config = ConnectionConfig(**cls._resolve_api_params(**opts))
        return _rollback(config, sandbox_id, snapshot_id, timeout)

    @property
    def idle_pause(self) -> IdlePause:
        """Idle pause: ``get()``, ``set(minutes)``, ``off()``.

        Pauses the sandbox once nothing has used it for that long. Different from
        E2B's ``on_timeout``, which acts when the deadline runs out.
        """
        return IdlePause(self.sandbox_id, self.connection_config)
