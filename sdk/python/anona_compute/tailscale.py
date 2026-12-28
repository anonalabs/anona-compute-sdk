"""Sandboxes on your tailnet.

Connect Tailscale for the team first (dashboard, or ``anona-compute
integrations tailscale connect``); a create with ``tailscale=True`` then joins
the sandbox to the tailnet, and a create without it connected is refused.

The E2B SDK cannot send the create body's ``tailscale`` (an Anona extension),
so ``tailscale=True`` sends it in the metadata key ``anona.tailscale``. The
membership comes back in the sandbox's metadata, which :func:`tailscale_status`
reads.
"""

from __future__ import annotations

from dataclasses import dataclass
from typing import Any, Mapping

TAILSCALE_METADATA_KEY = "anona.tailscale"
TAILSCALE_STATE_METADATA_KEY = "anona.tailscale.state"
TAILSCALE_IP_METADATA_KEY = "anona.tailscale.ip"


def _metadata(source: Any) -> Mapping[str, str]:
    if source is None:
        return {}
    if isinstance(source, Mapping):
        return source
    md = getattr(source, "metadata", None)
    if isinstance(md, Mapping):
        return md
    get_info = getattr(source, "get_info", None)
    if callable(get_info):
        return _metadata(get_info())
    raise TypeError(f"expected a sandbox, a sandbox info or a metadata dict, got {type(source).__name__}")


def tailscale_metadata(metadata: dict[str, str] | None = None) -> dict[str, str]:
    """Return ``metadata`` with a tailnet join requested."""
    out = dict(metadata or {})
    out[TAILSCALE_METADATA_KEY] = "true"
    return out


def without_tailscale(metadata: dict[str, str] | None) -> dict[str, str] | None:
    """``metadata`` without a tailnet join request."""
    if not metadata or TAILSCALE_METADATA_KEY not in metadata:
        return metadata
    return {k: v for k, v in metadata.items() if k != TAILSCALE_METADATA_KEY}


@dataclass(frozen=True)
class TailscaleStatus:
    """A sandbox's tailnet membership: ``state`` is ``joining``, ``joined``,
    ``failed`` or ``off`` (``None`` when the sandbox has none), ``ip`` its
    tailnet address once joined."""

    state: str | None = None
    ip: str | None = None

    def __bool__(self) -> bool:
        return self.state is not None


def tailscale_status(source: Any) -> TailscaleStatus:
    """The tailnet membership of a sandbox, from a sandbox, its info or its metadata.

    ``source`` is a sandbox (its info is fetched), a ``SandboxInfo`` or anything
    else with ``metadata``, or the metadata dict itself. Pass a fresh
    ``get_info()`` to see the current state.
    """
    md = _metadata(source)
    return TailscaleStatus(md.get(TAILSCALE_STATE_METADATA_KEY) or None, md.get(TAILSCALE_IP_METADATA_KEY) or None)
