"""``anona_compute.desktop.Sandbox``: the stock ``e2b_desktop.Sandbox`` plus Anona extras.

Every e2b-desktop call (mouse, keyboard, screenshot, ``stream.start`` and the
noVNC ``stream.get_url``) is inherited unchanged. The additions are the same
``live`` and ``ssh`` helpers as ``anona_compute.Sandbox`` and ``live_url()``, the
Anona live-view link for the desktop channel. That channel is served by the
template's guest broker (VNC on 127.0.0.1:5901, started on first use), so it
needs no ``stream.start()`` and never exposes port 6080.

Install with ``pip install "anona-compute[desktop]"``.
"""

from __future__ import annotations

from typing import Any, Self, Unpack

try:
    import e2b_desktop
except ImportError as e:  # pragma: no cover - exercised only without the extra
    raise ImportError('anona_compute.desktop needs e2b-desktop: pip install "anona-compute[desktop]"') from e

from e2b.connection_config import ApiParams

from anona_compute._extras import HelpRollbackMixin
from anona_compute._guard import TTL_ALIASES, SettingsGuardMixin, guard_instance_methods, refuses_unknown
from anona_compute.access import AccessMixin
from anona_compute._lifecycle import LifecycleMixin
from anona_compute._wait import CapacityWaitMixin
from anona_compute.idle import IdlePause
from anona_compute.live import MAX_TTL, Live
from anona_compute.sandbox import _with_metadata, anona_defaults, size_metadata
from anona_compute.ssh import Ssh
from anona_compute.tailscale import tailscale_metadata, without_tailscale


class Sandbox(e2b_desktop.Sandbox, SettingsGuardMixin, LifecycleMixin, CapacityWaitMixin, HelpRollbackMixin, AccessMixin):
    """``e2b_desktop.Sandbox`` with ``live``, ``ssh``, ``idle_pause``, ``live_url()``, ``help`` /
    ``ask_for_help``, ``rollback``, preview links, public ports, ``rename`` and ``create(size=, tailscale=)``, as on ``anona_compute.Sandbox``.

    ``create`` and ``connect`` take ``wait_for_capacity`` and
    ``on_capacity_wait`` as ``anona_compute.Sandbox`` does; the wait repeats
    only the API call, never the desktop's start-up.
    """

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
        **kwargs: Any,
    ) -> Self:
        """``e2b_desktop.Sandbox.create`` plus ``size`` and ``tailscale``, as on ``anona_compute.Sandbox.create``."""
        # e2b_desktop's positional order is resolution, dpi, display, timeout, metadata.
        if size is not None:
            args, kwargs = _with_metadata(args, kwargs, lambda md: size_metadata(size, md), pos=4)
        if tailscale:
            args, kwargs = _with_metadata(args, kwargs, tailscale_metadata, pos=4)
        elif tailscale is not None:
            args, kwargs = _with_metadata(args, kwargs, without_tailscale, pos=4)
        return super().create(template, *args, **kwargs)

    @property
    def live(self) -> Live:
        return Live(self.sandbox_id, self.connection_config)

    @property
    def ssh(self) -> Ssh:
        return Ssh(self.sandbox_id, self.connection_config)

    @property
    def idle_pause(self) -> IdlePause:
        """Idle pause: ``get()``, ``set(minutes)``, ``off()``, as on ``anona_compute.Sandbox``."""
        return IdlePause(self.sandbox_id, self.connection_config)

    @refuses_unknown({**TTL_ALIASES, **dict.fromkeys(("readOnly", "read_only", "scope"), "use control=False for view only")})
    def live_url(self, control: bool = True, ttl: int = MAX_TTL) -> str:
        """Embed URL for the desktop channel (control scope by default: the
        desktop channel carries RFB input, which a view token may not send)."""
        return self.live.desktop_url(control=control, ttl=ttl)


guard_instance_methods(Sandbox)
