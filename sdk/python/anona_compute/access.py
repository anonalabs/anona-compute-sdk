"""Preview links, public ports and renaming a sandbox.

Gateway contract (Anona routes, not E2B):

- ``POST /v1/sandboxes/{id}/preview-links`` with ``{"port": p, "ttlSeconds": n}``
  answers ``201 {"url", "sandboxID", "port", "expiresAt"}``. ``n`` is 60 to
  86400 (default 3600).
- ``POST /v1/sandboxes/{id}/preview-links:revoke-all`` answers ``204``. It ends
  every preview link and every live-view token of the sandbox.
- ``GET /v1/sandboxes/{id}/access`` answers ``{"sandboxID",
  "allowPublicTraffic", "publicPorts", "idlePauseMinutes"}``.
- ``PUT /v1/sandboxes/{id}/ports/{port}`` with ``{"public": true|false}``
  answers the same settings. Making a port public is a paid-plan feature: on
  Free it is refused with ``403`` and ``error_code`` ``public_ports_paid_only``.
  At most 64 ports are public at once.
- ``PUT /v1/sandboxes/{id}/name`` with ``{"name": "..."}`` answers
  ``{"sandboxID", "name"}``; ``""`` removes the name.

Ports 49983 and 49800 belong to the platform and are refused with ``400``.
"""

from __future__ import annotations

from dataclasses import dataclass
from typing import Any, Dict, Tuple, Unpack
from urllib.parse import quote

import e2b
from e2b.connection_config import ApiParams, ConnectionConfig
from e2b.exceptions import InvalidArgumentException
from e2b.sandbox.sandbox_api import SandboxNetworkUpdate
from e2b.sandbox.utils import class_method_variant

from anona_compute.network import check_network_update, needs_anona_body, put_network
from anona_compute._guard import CONNECTION_KEYS, TTL_ALIASES, refuses_unknown
from anona_compute._http import get_json, post_json, put_json

#: Default lifetime of a preview link, in seconds.
DEFAULT_PREVIEW_TTL = 3600
#: Shortest and longest lifetime of a preview link, in seconds.
MIN_PREVIEW_TTL = 60
MAX_PREVIEW_TTL = 86400
#: Ports that belong to the platform and can never be shared.
RESERVED_PORTS = (49983, 49800)
#: Longest sandbox name, in characters.
MAX_NAME_LENGTH = 64


@dataclass(frozen=True)
class PreviewLink:
    """A signed link to one port of a sandbox. Anyone with ``url`` can open the
    port until ``expires_at`` (RFC 3339, UTC) or until the links are revoked."""

    url: str
    sandbox_id: str
    port: int
    expires_at: str


@dataclass(frozen=True)
class SandboxAccess:
    """Who can reach a sandbox's ports.

    ``allow_public_traffic`` opens every port to anyone; it is set when the
    sandbox is created. ``public_ports`` are single ports made public since,
    sorted. ``idle_pause_minutes`` is the idle-pause time (``0`` when off).
    """

    sandbox_id: str
    allow_public_traffic: bool
    public_ports: Tuple[int, ...]
    idle_pause_minutes: int


def _path(sandbox_id: str) -> str:
    return f"/v1/sandboxes/{quote(sandbox_id, safe='')}"


def _check_port(port: Any) -> int:
    if isinstance(port, bool) or not isinstance(port, int) or not 1 <= port <= 65535:
        raise InvalidArgumentException("port must be an int from 1 to 65535")
    if port in RESERVED_PORTS:
        raise InvalidArgumentException(
            f"port {port} belongs to the platform (envd 49983, broker 49800) and cannot be shared"
        )
    return port


def _access(body: Dict[str, Any], sandbox_id: str) -> SandboxAccess:
    return SandboxAccess(
        sandbox_id=str(body.get("sandboxID") or sandbox_id),
        allow_public_traffic=bool(body.get("allowPublicTraffic")),
        public_ports=tuple(sorted(int(p) for p in body.get("publicPorts") or [])),
        idle_pause_minutes=int(body.get("idlePauseMinutes") or 0),
    )


def create_preview_link(
    config: ConnectionConfig, sandbox_id: str, port: int, ttl: int = DEFAULT_PREVIEW_TTL
) -> PreviewLink:
    """``POST /v1/sandboxes/{sandbox_id}/preview-links``."""
    _check_port(port)
    if isinstance(ttl, bool) or not isinstance(ttl, int) or not MIN_PREVIEW_TTL <= ttl <= MAX_PREVIEW_TTL:
        raise InvalidArgumentException(
            f"ttl must be a whole number of seconds from {MIN_PREVIEW_TTL} to {MAX_PREVIEW_TTL}"
        )
    body = post_json(config, f"{_path(sandbox_id)}/preview-links", {"port": port, "ttlSeconds": ttl}) or {}
    return PreviewLink(
        url=str(body.get("url") or ""),
        sandbox_id=str(body.get("sandboxID") or sandbox_id),
        port=int(body.get("port") or port),
        expires_at=str(body.get("expiresAt") or ""),
    )


def revoke_preview_links(config: ConnectionConfig, sandbox_id: str) -> None:
    """``POST /v1/sandboxes/{sandbox_id}/preview-links:revoke-all``."""
    post_json(config, f"{_path(sandbox_id)}/preview-links:revoke-all")


def get_access(config: ConnectionConfig, sandbox_id: str) -> SandboxAccess:
    """``GET /v1/sandboxes/{sandbox_id}/access``."""
    return _access(get_json(config, f"{_path(sandbox_id)}/access") or {}, sandbox_id)


def set_port_public(config: ConnectionConfig, sandbox_id: str, port: int, public: bool) -> SandboxAccess:
    """``PUT /v1/sandboxes/{sandbox_id}/ports/{port}``."""
    _check_port(port)
    body = put_json(config, f"{_path(sandbox_id)}/ports/{port}", {"public": bool(public)}) or {}
    return _access(body, sandbox_id)


def rename(config: ConnectionConfig, sandbox_id: str, name: str) -> str:
    """``PUT /v1/sandboxes/{sandbox_id}/name``. Returns the name stored (``""`` for none)."""
    if not isinstance(name, str):
        raise InvalidArgumentException("name must be a str; \"\" removes the name")
    body = put_json(config, f"{_path(sandbox_id)}/name", {"name": name}) or {}
    return str(body.get("name") or "")


class AccessMixin(e2b.Sandbox):
    """Preview links, public ports and rename, shared by ``anona_compute.Sandbox`` and
    ``anona_compute.desktop.Sandbox``. Each method has a class form that takes a sandbox ID."""

    @classmethod
    def _api_config(cls, **opts: Unpack[ApiParams]) -> ConnectionConfig:
        return ConnectionConfig(**cls._resolve_api_params(**opts))

    @classmethod
    def connection_defaults(cls, **opts: Unpack[ApiParams]) -> ApiParams:
        """The Anona connection defaults with ``opts`` on top (for diagnostics and tests). ``E2B_*``
        variables count as well, after the ``ANONA_*`` ones (since 0.6.0). Makes no
        request. The result can hold the API key: do not log it. Raises ``AnonaCredentialError`` where a
        request with these options would be refused."""
        return cls._resolve_api_params(**opts)

    @class_method_variant("_cls_update_network")
    def update_network(self, network: SandboxNetworkUpdate, **opts: Unpack[ApiParams]) -> None:  # type: ignore[override]
        """``e2b.Sandbox.update_network`` that also takes ``allow_public_traffic`` and ``mask_request_host``.

        ``{"allow_public_traffic": False}`` makes a public sandbox private and leaves the outbound policy as
        it is; send those two settings in their own call, without egress fields. Any other update replaces
        the whole outbound policy, as in the stock SDK. A key it does not know raises
        ``InvalidArgumentException`` before any request, where the stock SDK drops it and sends the rest.
        """
        type(self)._cls_update_network(sandbox_id=self.sandbox_id, network=network, **self.connection_config.get_api_params(**opts))

    @classmethod
    def _cls_update_network(cls, sandbox_id: str, network: SandboxNetworkUpdate, **opts: Unpack[ApiParams]) -> None:  # type: ignore[override]
        check_network_update(network)
        if needs_anona_body(network):
            put_network(cls._api_config(**opts), sandbox_id, network)
            return
        e2b.Sandbox._cls_update_network(sandbox_id=sandbox_id, network=network, **cls._resolve_api_params(**opts))

    @refuses_unknown(TTL_ALIASES)
    def create_preview_link(self, port: int, ttl: int = DEFAULT_PREVIEW_TTL) -> PreviewLink:
        """A signed link that lets anyone open ``port`` of this sandbox for ``ttl`` seconds (60 to 86400,
        default 3600), on every plan.

        On a sandbox whose ports are private, the first visit trades the link for a cookie and redirects,
        so open it in a browser or with a client that keeps cookies. ``revoke_preview_links()`` ends it early.
        """
        return create_preview_link(self.connection_config, self.sandbox_id, port, ttl)

    @classmethod
    @refuses_unknown(TTL_ALIASES, also=CONNECTION_KEYS | {"logger"})
    def create_sandbox_preview_link(
        cls, sandbox_id: str, port: int, ttl: int = DEFAULT_PREVIEW_TTL, **opts: Unpack[ApiParams]
    ) -> PreviewLink:
        """``create_preview_link`` by sandbox ID, without connecting to the sandbox first."""
        return create_preview_link(cls._api_config(**opts), sandbox_id, port, ttl)

    def revoke_preview_links(self) -> None:
        """End every preview link and every live-view token of this sandbox, within a second."""
        revoke_preview_links(self.connection_config, self.sandbox_id)

    @classmethod
    def revoke_sandbox_preview_links(cls, sandbox_id: str, **opts: Unpack[ApiParams]) -> None:
        """``revoke_preview_links`` by sandbox ID."""
        revoke_preview_links(cls._api_config(**opts), sandbox_id)

    def get_access(self) -> SandboxAccess:
        """This sandbox's sharing settings: ``allow_public_traffic`` and the list of ``public_ports``."""
        return get_access(self.connection_config, self.sandbox_id)

    @classmethod
    def get_sandbox_access(cls, sandbox_id: str, **opts: Unpack[ApiParams]) -> SandboxAccess:
        """``get_access`` by sandbox ID."""
        return get_access(cls._api_config(**opts), sandbox_id)

    def make_port_public(self, port: int) -> SandboxAccess:
        """Let anyone open ``port`` of this sandbox, with no link or token. Paid plans only: on Free it is
        refused with ``403`` ``public_ports_paid_only``. With an API key it also needs the ``sandboxes:network``
        scope, or it is refused with ``403`` ``network_scope_required``. Up to 64 public ports."""
        return set_port_public(self.connection_config, self.sandbox_id, port, True)

    @classmethod
    def make_sandbox_port_public(cls, sandbox_id: str, port: int, **opts: Unpack[ApiParams]) -> SandboxAccess:
        """``make_port_public`` by sandbox ID."""
        return set_port_public(cls._api_config(**opts), sandbox_id, port, True)

    def make_port_private(self, port: int) -> SandboxAccess:
        """Take ``port`` off this sandbox's public list. Allowed on every plan.

        A sandbox created with public traffic allowed (the paid-plan default) stays open on every port;
        check ``allow_public_traffic`` in the returned settings.
        """
        return set_port_public(self.connection_config, self.sandbox_id, port, False)

    @classmethod
    def make_sandbox_port_private(cls, sandbox_id: str, port: int, **opts: Unpack[ApiParams]) -> SandboxAccess:
        """``make_port_private`` by sandbox ID."""
        return set_port_public(cls._api_config(**opts), sandbox_id, port, False)

    def rename(self, name: str) -> str:
        """Give this sandbox a human name: 1 to 64 letters, digits, spaces, dots, dashes or underscores,
        starting with a letter or digit. ``""`` removes the name. Returns the name stored.

        The name is the ``name`` metadata key; the sandbox ID stays the identifier.
        """
        return rename(self.connection_config, self.sandbox_id, name)

    @classmethod
    def rename_sandbox(cls, sandbox_id: str, name: str, **opts: Unpack[ApiParams]) -> str:
        """``rename`` by sandbox ID."""
        return rename(cls._api_config(**opts), sandbox_id, name)
