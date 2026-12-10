"""Anona Compute extras on top of the E2B SDK.

The stock E2B SDK works against Anona with ``E2B_DOMAIN=compute.anonalabs.com``
and ``E2B_API_KEY``; this package is optional. It adds:

- ``anona_compute.configure(api_key=...)`` and ``anona_compute.Sandbox``, a subclass of
  ``e2b.Sandbox`` that defaults to the Anona domain.
- ``sandbox.live``: viewer tokens and embed URLs for the live view.
- ``sandbox.ssh``: short-lived SSH certificates and an ``ssh_config`` snippet.
- ``Sandbox.create(..., spot=True)``: a half-price Tide sandbox that can be stopped after a
  warning; ``interruption(...)`` and ``is_spot(...)`` read its state.
- ``sandbox.ask_for_help(reason)`` / ``anona_compute.ask_for_help(reason)``: ask a person for help
  and wait until they mark it done; the second form is for code running inside the sandbox.
- ``sandbox.idle_pause``: pause the sandbox once nothing has used it for a while.
- ``Sandbox.create`` and ``Sandbox.connect`` wait for capacity: while the fleet
  is full they retry a ``503`` marked ``Should-Retry: true`` after its
  ``Retry-After``, for up to 10 minutes (``wait_for_capacity``, ``0`` = off).

Environment mapping (only variables the E2B SDK 2.61.0 reads in
``e2b/connection_config.py`` are targeted):

==================  ==============  ==========================================
Anona variable      E2B variable    Notes
==================  ==============  ==========================================
``ANONA_API_KEY``   ``E2B_API_KEY`` used when ``E2B_API_KEY`` is unset
``ANONA_DOMAIN``    ``E2B_DOMAIN``  default ``compute.anonalabs.com``
``ANONA_API_URL``   ``E2B_API_URL`` deprecated by E2B; fallback only
==================  ==============  ==========================================

``E2B_*`` values always win over ``ANONA_*`` values.
"""

from importlib.metadata import PackageNotFoundError, version as _version

from anona_compute import _auth
from anona_compute._capacity import DEFAULT_WAIT_FOR_CAPACITY, CapacityWait
from anona_compute._config import DEFAULT_API_URL, DEFAULT_DOMAIN, ENV_MAP, configure
from anona_compute.help import Help, HelpRequest, ask_for_help
from anona_compute.idle import MAX_IDLE_PAUSE_MINUTES, IdlePause
from anona_compute.live import Live, ViewerToken
from anona_compute.rollback import ROLLBACK_TIMEOUT, RollbackResult
from anona_compute.sandbox import SIZES, Sandbox, SandboxSize, size_metadata
from anona_compute.spot import (
    INTERRUPT_AT_METADATA_KEY,
    INTERRUPTION_METADATA_KEY,
    INTERRUPTION_SINCE_METADATA_KEY,
    SPOT_METADATA_KEY,
    Interruption,
    InterruptionLevel,
    interruption,
    is_spot,
    spot_metadata,
)
from anona_compute.ssh import Ssh, SshCertificate
from anona_compute.tailscale import (
    TAILSCALE_IP_METADATA_KEY,
    TAILSCALE_METADATA_KEY,
    TAILSCALE_STATE_METADATA_KEY,
    TailscaleStatus,
    tailscale_metadata,
    tailscale_status,
)

# A missing API key points at the Anona dashboard, not E2B's.
_auth.install()

try:
    __version__ = _version("anona-compute")
except PackageNotFoundError:  # running from a source checkout
    __version__ = "0.0.0"

# Runners (anona_compute.runners) is hidden until launch and so not exported here; the module
# is complete and ``from anona_compute.runners import Runners`` works. To launch, import
# Installation, InstallationList, RunnerJob and Runners here again and add them to __all__.
__all__ = [
    "CapacityWait",
    "DEFAULT_API_URL",
    "DEFAULT_DOMAIN",
    "DEFAULT_WAIT_FOR_CAPACITY",
    "ENV_MAP",
    "MAX_IDLE_PAUSE_MINUTES",
    "INTERRUPT_AT_METADATA_KEY",
    "INTERRUPTION_METADATA_KEY",
    "INTERRUPTION_SINCE_METADATA_KEY",
    "Help",
    "HelpRequest",
    "IdlePause",
    "Interruption",
    "InterruptionLevel",
    "Live",
    "ROLLBACK_TIMEOUT",
    "RollbackResult",
    "SIZES",
    "ask_for_help",
    "Sandbox",
    "SandboxSize",
    "SPOT_METADATA_KEY",
    "Ssh",
    "SshCertificate",
    "TAILSCALE_IP_METADATA_KEY",
    "TAILSCALE_METADATA_KEY",
    "TAILSCALE_STATE_METADATA_KEY",
    "TailscaleStatus",
    "ViewerToken",
    "size_metadata",
    "__version__",
    "configure",
    "interruption",
    "is_spot",
    "spot_metadata",
    "tailscale_metadata",
    "tailscale_status",
]
