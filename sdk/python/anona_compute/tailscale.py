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
from typing import Any

from anona_compute.spot import _metadata

TAILSCALE_METADATA_KEY = "anona.tailscale"
TAILSCALE_STATE_METADATA_KEY = "anona.tailscale.state"
TAILSCALE_IP_METADATA_KEY = "anona.tailscale.ip"


def tailscale_metadata(metadata: dict[str, str] | None = None) -> dict[str, str]:
    """Return ``metadata`` with a tailnet join requested."""
    out = dict(metadata or {})
    out[TAILSCALE_METADATA_KEY] = "true"
    return out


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

    ``source`` is as for :func:`anona_compute.is_spot`. Pass a fresh
    ``get_info()`` to see the current state.
    """
    md = _metadata(source)
    return TailscaleStatus(md.get(TAILSCALE_STATE_METADATA_KEY) or None, md.get(TAILSCALE_IP_METADATA_KEY) or None)
