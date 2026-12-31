"""Anona Compute extras on top of the E2B SDK.

The stock E2B SDK works against Anona with ``E2B_DOMAIN=compute.anonalabs.com``
and ``E2B_API_KEY``; this package is optional. It adds:

- ``anona_compute.configure(api_key=...)`` and ``anona_compute.Sandbox``, a subclass of
  ``e2b.Sandbox`` that defaults to the Anona domain.
- ``sandbox.live``: viewer tokens and embed URLs for the live view.
- ``sandbox.ssh``: short-lived SSH certificates and an ``ssh_config`` snippet.
- ``sandbox.ask_for_help(reason)`` / ``anona_compute.ask_for_help(reason)``: ask a person for help
  and wait until they mark it done; the second form is for code running inside the sandbox.
- ``sandbox.idle_pause``: pause the sandbox once nothing has used it for a while.
- ``sandbox.create_preview_link(port)``, ``make_port_public(port)``, ``get_access()`` and
  ``rename(name)``: share a port and name the sandbox (``anona_compute.access``).
- ``Sandbox.create`` and ``Sandbox.connect`` wait for capacity: while the fleet
  is full they retry a ``503`` marked ``Should-Retry: true`` after its
  ``Retry-After``, for up to 10 minutes (``wait_for_capacity``, ``0`` = off).
- ``PlanLimitError`` and ``RateLimitedError`` (``anona_compute.errors``): a plan
  limit, which waiting does not clear, told apart from a rate limit, which
  ``retry_after`` seconds do.
- A setting that would be dropped is not dropped silently. An unknown key in
  ``network`` (on create or update), a network setting on ``fork``, a listing filter
  outside ``query``, an unknown ``lifecycle`` key, an unknown keyword of ``kill`` or
  ``set_timeout``, or of a call that returns a link or a token is refused before any
  request; any other unknown keyword of a sandbox method is ignored with an
  ``AnonaSettingWarning``.

Environment mapping (only variables the E2B SDK 2.61.0 reads in
``e2b/connection_config.py`` are targeted):

======================  ==============  ======================================
Read first to last      E2B variable    Notes
======================  ==============  ======================================
``ANONA_COMPUTE_*``     ``E2B_*``       the anona-compute CLI's names
``ANONA_API_KEY``       ``E2B_API_KEY`` only an ``ac_`` key (not a Memory key)
``ANONA_DOMAIN``        ``E2B_DOMAIN``  default ``compute.anonalabs.com``
``ANONA_API_URL``       ``E2B_API_URL`` deprecated by E2B
``E2B_*``                               when no Anona name is set
======================  ==============  ======================================

Since 0.6.0 the Anona names come first, in the same order as the ``anona-compute``
CLI: an argument, then ``ANONA_COMPUTE_*``, then ``ANONA_*``, then ``E2B_*``. (Before
0.6.0, ``E2B_*`` came first.) When two of them for one setting hold different values,
an ``AnonaConfigWarning`` names the one in use, once per process. An Anona key is
never sent to a host that only an ``E2B_*`` variable chose (``AnonaCredentialError``).
"""

from importlib.metadata import PackageNotFoundError, version as _version

from anona_compute import _auth
from anona_compute._capacity import DEFAULT_FORK_WAIT_FOR_CAPACITY, DEFAULT_WAIT_FOR_CAPACITY, CapacityWait
from anona_compute._config import (
    DEFAULT_API_URL,
    DEFAULT_DOMAIN,
    ENV_MAP,
    AnonaConfigWarning,
    AnonaCredentialError,
    configure,
)
from anona_compute._guard import AnonaSettingWarning
from anona_compute.access import (
    DEFAULT_PREVIEW_TTL,
    MAX_PREVIEW_TTL,
    MIN_PREVIEW_TTL,
    RESERVED_PORTS,
    PreviewLink,
    SandboxAccess,
)
from anona_compute.errors import (
    PLAN_LIMIT_EXCEEDED,
    RATE_LIMITED,
    PlanLimitAuthenticationError,
    PlanLimitError,
    PlanLimitRateLimitError,
    PlanLimitSandboxError,
    RateLimitedError,
)
from anona_compute.help import Help, HelpRequest, ask_for_help
from anona_compute.idle import MAX_IDLE_PAUSE_MINUTES, IdlePause
from anona_compute.live import Live, ViewerToken
from anona_compute.rollback import ROLLBACK_TIMEOUT, RollbackResult
from anona_compute.sandbox import SIZE_METADATA_KEY, SIZES, Sandbox, SandboxSize, parse_size, size_metadata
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
except PackageNotFoundError:  # imported from a source checkout that was never installed
    __version__ = "0.0.0"

# Runners (anona_compute.runners) is hidden until launch and so not exported here; the module
# is complete and ``from anona_compute.runners import Runners`` works. To launch, import
# Installation, InstallationList, RunnerJob and Runners here again and add them to __all__.
__all__ = [
    "AnonaConfigWarning",
    "AnonaCredentialError",
    "AnonaSettingWarning",
    "CapacityWait",
    "DEFAULT_API_URL",
    "DEFAULT_DOMAIN",
    "DEFAULT_FORK_WAIT_FOR_CAPACITY",
    "DEFAULT_PREVIEW_TTL",
    "DEFAULT_WAIT_FOR_CAPACITY",
    "ENV_MAP",
    "MAX_IDLE_PAUSE_MINUTES",
    "MAX_PREVIEW_TTL",
    "MIN_PREVIEW_TTL",
    "PLAN_LIMIT_EXCEEDED",
    "PreviewLink",
    "Help",
    "HelpRequest",
    "IdlePause",
    "Live",
    "PlanLimitAuthenticationError",
    "PlanLimitError",
    "PlanLimitRateLimitError",
    "PlanLimitSandboxError",
    "RATE_LIMITED",
    "RESERVED_PORTS",
    "ROLLBACK_TIMEOUT",
    "RateLimitedError",
    "RollbackResult",
    "SIZES",
    "SIZE_METADATA_KEY",
    "ask_for_help",
    "Sandbox",
    "SandboxAccess",
    "SandboxSize",
    "Ssh",
    "SshCertificate",
    "TAILSCALE_IP_METADATA_KEY",
    "TAILSCALE_METADATA_KEY",
    "TAILSCALE_STATE_METADATA_KEY",
    "TailscaleStatus",
    "ViewerToken",
    "parse_size",
    "size_metadata",
    "__version__",
    "configure",
    "tailscale_metadata",
    "tailscale_status",
]
