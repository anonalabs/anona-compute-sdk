"""``anona_compute.Sandbox``: the stock ``e2b.Sandbox`` plus Anona defaults and extras."""

from __future__ import annotations

from typing import Any, Literal, Mapping, Self, Unpack

from e2b.connection_config import ApiParams

from anona_compute._capacity import OnCapacityWait
from anona_compute._config import (
    DEFAULT_DOMAIN,
    _explicit,
    domain_api_url,
    guard_credentials,
    resolve_api_url,
    resolve_setting,
    warn_env_conflicts,
)
from anona_compute._extras import HelpRollbackMixin
from anona_compute._guard import SettingsGuardMixin, guard_instance_methods
from anona_compute.access import AccessMixin
from anona_compute._lifecycle import LifecycleMixin
from anona_compute._wait import CapacityWaitMixin
from anona_compute.idle import IdlePause
from anona_compute.live import Live
from anona_compute.ssh import Ssh
from anona_compute.tailscale import tailscale_metadata, without_tailscale


SandboxSize = Literal["small", "medium", "large", "xl"]
SIZES: tuple[str, ...] = ("small", "medium", "large", "xl")
_SIZE_ALIASES = {"s": "small", "m": "medium", "l": "large", "xlarge": "xl", "x-large": "xl"}

# The E2B SDK cannot send the create body's ``size`` (an Anona extension), so
# the size rides in this metadata key; the gateway consumes it and never
# stores it as metadata.
SIZE_METADATA_KEY = "anona.size"


def parse_size(size: str) -> str:
    """Normalise a size name (any case; also s, m, l, xlarge, x-large), or raise ``ValueError``."""
    n = size.strip().lower()
    name = _SIZE_ALIASES.get(n, n)
    if name not in SIZES:
        raise ValueError(f"unknown sandbox size {size!r}: use one of {', '.join(SIZES)}")
    return name


def size_metadata(size: str, metadata: dict[str, str] | None = None) -> dict[str, str]:
    """Return ``metadata`` with the sandbox size set (small, medium, large or xl)."""
    out = dict(metadata or {})
    out[SIZE_METADATA_KEY] = parse_size(size)
    return out


def _with_metadata(args: tuple, kwargs: dict, update, pos: int = 1) -> tuple[tuple, dict]:
    """Apply ``update`` to the create metadata, whether it was passed positionally (at ``args[pos]``) or by keyword."""
    if len(args) > pos:
        lst = list(args)
        lst[pos] = update(lst[pos])
        return tuple(lst), kwargs
    kwargs["metadata"] = update(kwargs.get("metadata"))
    return args, kwargs


def anona_defaults(explicit: Mapping[str, Any] | None = None) -> ApiParams:
    """API params that point the SDK at Anona unless E2B_* variables say otherwise.

    ``explicit`` is the call's own params (with any bound to the class): a
    setting passed there is not warned about when its variables disagree, and a
    ``domain`` passed without an ``api_url`` sets ``api_url`` to
    ``https://api.<domain>``, ahead of any API URL variable.

    Raises ``AnonaCredentialError``, before any request, when an Anona key
    from the environment would go to a host only an ``E2B_*`` variable chose.
    """
    explicit = explicit or {}
    guard_credentials(explicit)
    # A domain passed without an API URL decides the URL as well, ahead of any API URL variable.
    derived = domain_api_url(explicit)
    warn_env_conflicts(explicit=_explicit(**{**explicit, "api_url": explicit.get("api_url") or derived}))
    # Each setting as resolved (ANONA_COMPUTE_*, ANONA_*, E2B_*; since 0.6.0), passed
    # explicitly so that an E2B_* variable e2b would read itself cannot beat it.
    params: ApiParams = {}
    key, _ = resolve_setting("api_key", explicit)
    if key:
        params["api_key"] = key
    domain, _ = resolve_setting("domain", explicit)
    params["domain"] = domain or DEFAULT_DOMAIN
    url, decided_by = resolve_api_url({**explicit, "api_url": explicit.get("api_url") or derived})
    if decided_by not in ("default", "E2B_DEBUG"):
        params["api_url"] = url
    return params


class Sandbox(SettingsGuardMixin, LifecycleMixin, CapacityWaitMixin, HelpRollbackMixin, AccessMixin):
    """Every ``e2b.Sandbox`` method works unchanged; ``live``, ``ssh`` and ``idle_pause`` are added, as are
    preview links, public ports and ``rename`` (``anona_compute.access``), and ``create`` and ``connect`` wait for capacity when the fleet is full.
    ``pause``, ``connect``, ``create`` and ``fork`` get a six minute request timeout unless you set ``request_timeout``."""

    @classmethod
    def _resolve_api_params(cls, **opts: Unpack[ApiParams]) -> ApiParams:
        resolved = super()._resolve_api_params(**opts)
        merged = dict(anona_defaults(resolved))
        merged.update({k: v for k, v in resolved.items() if v is not None})
        return merged  # type: ignore[return-value]

    @classmethod
    def create(  # type: ignore[override]
        cls,
        template: str | None = None,
        *args: Any,
        size: str | None = None,
        tailscale: bool | None = None,
        wait_for_capacity: float | None = None,
        on_capacity_wait: OnCapacityWait | None = None,
        **kwargs: Any,
    ) -> Self:
        """``e2b.Sandbox.create`` plus ``size``, ``tailscale`` and the capacity wait.

        ``size`` is small, medium, large or xl. A size decides the sandbox's
        vCPU, memory and disk; without one the sandbox runs at the smallest
        size its template allows. A size below the template's minimum, or not in your plan, is
        refused with the sizes that would work.

        ``tailscale=True`` joins the sandbox to your tailnet (connect Tailscale for the team first, or
        the create is refused); ``anona_compute.tailscale_status`` reads the membership. Not with a
        snapshot. ``tailscale=False`` also takes the request out of ``metadata`` (copied from another sandbox, say).

        A key of ``network`` or ``lifecycle`` that E2B would not send raises ``InvalidArgumentException``
        before any request.

        When the fleet is full the API answers ``503`` with ``Should-Retry:
        true`` and ``Retry-After`` while a host starts. The create then waits
        and tries again, for up to ``wait_for_capacity`` seconds (default 600,
        or ``configure(wait_for_capacity=...)``, or ``ANONA_COMPUTE_CAPACITY_WAIT``;
        ``0`` turns it off), calling ``on_capacity_wait`` before each wait. Any
        other error is raised at once.
        """
        if size is not None:
            args, kwargs = _with_metadata(args, kwargs, lambda md: size_metadata(size, md))
        if tailscale:
            args, kwargs = _with_metadata(args, kwargs, tailscale_metadata)
        elif tailscale is not None:
            args, kwargs = _with_metadata(args, kwargs, without_tailscale)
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
    def idle_pause(self) -> IdlePause:
        """Idle pause: ``get()``, ``set(minutes)``, ``off()``.

        Pauses the sandbox once nothing has used it for that long. Different from
        E2B's ``on_timeout``, which acts when the deadline runs out.
        """
        return IdlePause(self.sandbox_id, self.connection_config)


guard_instance_methods(Sandbox)
