"""``update_network`` that refuses settings it would silently drop, and sends the two Anona ingress settings.

The stock ``e2b`` SDK builds the update body from the egress fields alone and
drops every other key without a word. An update replaces the whole outbound
policy, so ``update_network({"allow_public_traffic": False})`` sent an empty
policy: it cleared the sandbox's allow and deny lists and left it public,
the opposite of what was asked.
"""

from __future__ import annotations

from typing import Any, Dict, Mapping

from e2b.connection_config import ConnectionConfig
from e2b.exceptions import InvalidArgumentException

from anona_compute._guard import check_network, refuse, typed_keys
from anona_compute._http import put_json

# What the stock SDK sends (SandboxNetworkUpdate).
# From the installed E2B's type; the fixed set is what every supported E2B (2.61 and later) sends.
E2B_NETWORK_KEYS = typed_keys("SandboxNetworkUpdate") or frozenset(
    {"allow_out", "deny_out", "dns_servers", "egress_proxy", "rules", "allow_internet_access"}
)
# Anona's ingress settings, sent as allowPublicTraffic and maskRequestHost. An
# update that holds only these leaves the outbound policy as it is.
ANONA_NETWORK_KEYS = {"allow_public_traffic": "allowPublicTraffic", "mask_request_host": "maskRequestHost"}


def check_network_update(network: Mapping[str, Any]) -> None:
    """Raise ``InvalidArgumentException``, before any request, for a key the update would not send or a
    mix of ingress and egress settings (check_network_update_mix)."""
    if not isinstance(network, Mapping):
        raise InvalidArgumentException("network must be a dict of network settings")
    known = E2B_NETWORK_KEYS | set(ANONA_NETWORK_KEYS)
    refuse("update_network", [k for k, v in network.items() if k not in known and v is not None], known)
    check_network(network, known=known)
    check_network_update_mix(network)
    if network and not any(network.get(k) is not None for k in known):
        # Sent on, this would be an empty update, which clears the outbound policy (None counts as not set).
        raise InvalidArgumentException(
            "nothing is set in this update; nothing was sent. To clear the outbound policy on purpose, send an empty update {}"
        )
    public = network.get("allow_public_traffic")
    if public is not None and not isinstance(public, bool):
        raise InvalidArgumentException("allow_public_traffic must be True or False")
    mask = network.get("mask_request_host")
    if mask is not None and not isinstance(mask, str):
        raise InvalidArgumentException("mask_request_host must be a str, the host mask as on create")


def check_network_update_mix(network: Mapping[str, Any]) -> None:
    """Refuse an update that holds an Anona ingress setting beside egress fields, before any request.

    Alone, ``allow_public_traffic`` and ``mask_request_host`` leave the outbound policy as it is; beside
    an egress field the whole outbound policy would be replaced too, which is rarely what closing a
    sandbox means. Send them in their own call.
    """
    ingress = sorted(k for k in network if k in ANONA_NETWORK_KEYS and network[k] is not None)
    egress = sorted(k for k in network if k in E2B_NETWORK_KEYS and network[k] is not None)
    if ingress and egress:
        raise InvalidArgumentException(
            f"send {', '.join(ingress)} in its own update_network call, without {', '.join(egress)}; nothing was sent. "
            "Alone it leaves the outbound policy as it is; with egress fields the whole outbound policy would be replaced"
        )


def needs_anona_body(network: Mapping[str, Any]) -> bool:
    """Whether the update holds a setting the stock SDK cannot send (None counts as not set)."""
    return any(network.get(k) is not None for k in ANONA_NETWORK_KEYS)


def anona_network_body(network: Mapping[str, Any]) -> Dict[str, Any]:
    """The PUT body for an update of Anona ingress settings alone, by their API names."""
    body: Dict[str, Any] = {}
    for key, wire in ANONA_NETWORK_KEYS.items():
        value = network.get(key)
        if value is not None:
            body[wire] = value
    return body


def put_network(config: ConnectionConfig, sandbox_id: str, network: Mapping[str, Any]) -> None:
    """``PUT /sandboxes/{sandbox_id}/network`` with ``anona_network_body``."""
    put_json(config, f"/sandboxes/{sandbox_id}/network", anona_network_body(network))
