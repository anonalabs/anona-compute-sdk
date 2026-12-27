"""update_network sends allow_public_traffic and mask_request_host, and refuses keys it would drop.

The stock e2b SDK drops every key it does not know and sends the rest, and an
update replaces the whole outbound policy: update_network({"allow_public_traffic":
False}) used to send an empty policy, clearing the sandbox's allow and deny
lists and leaving it public."""

import pytest
from e2b.exceptions import InvalidArgumentException

import anona_compute
from fake_gateway import API_KEY


def test_public_access_off_sends_only_the_ingress_setting(gateway, sandbox):
    gateway.sandboxes[sandbox.sandbox_id]["allowPublicTraffic"] = True
    sandbox.update_network({"allow_public_traffic": False})
    assert gateway.network_updates[-1] == (sandbox.sandbox_id, {"allowPublicTraffic": False})
    method, path, headers, _ = gateway.requests[-1]
    assert (method, path) == ("PUT", f"/sandboxes/{sandbox.sandbox_id}/network") and headers["x-api-key"] == API_KEY
    assert sandbox.get_access().allow_public_traffic is False


def test_ingress_and_egress_in_one_call_is_refused(gateway, sandbox):
    sent = len(gateway.requests)
    with pytest.raises(InvalidArgumentException, match="in its own update_network call"):
        sandbox.update_network({"allow_public_traffic": False, "deny_out": ["8.8.8.8/32"]})
    assert len(gateway.requests) == sent


def test_by_sandbox_id(gateway, sandbox):
    gateway.sandboxes[sandbox.sandbox_id]["allowPublicTraffic"] = True
    anona_compute.Sandbox.update_network(sandbox.sandbox_id, {"allow_public_traffic": False}, api_url=gateway.url, api_key=API_KEY)
    assert gateway.network_updates[-1] == (sandbox.sandbox_id, {"allowPublicTraffic": False})


def test_public_on_is_refused_by_the_api(gateway, sandbox):
    with pytest.raises(InvalidArgumentException, match="turned off on a running sandbox but not on"):
        sandbox.update_network({"allow_public_traffic": True})


def test_unknown_keys_raise_before_any_request(gateway, sandbox):
    sent = len(gateway.requests)
    for network in ({"allowPublicTraffic": False}, {"public": False}, {"allow_public_traffic": False, "nope": 1}):
        with pytest.raises(InvalidArgumentException, match="nothing was sent"):
            sandbox.update_network(network)
    with pytest.raises(InvalidArgumentException, match="True or False"):
        sandbox.update_network({"allow_public_traffic": "no"})
    with pytest.raises(InvalidArgumentException, match="must be a str"):
        sandbox.update_network({"mask_request_host": True})
    assert len(gateway.requests) == sent, "a refused update must not reach the gateway"


def test_egress_only_update_is_the_stock_sdks(gateway, sandbox):
    sandbox.update_network({"deny_out": ["8.8.8.8/32"]})
    assert gateway.network_updates[-1][1] == {"denyOut": ["8.8.8.8/32"]}


def test_mask_request_host_is_sent_as_a_string(gateway, sandbox):
    sandbox.update_network({"mask_request_host": "localhost:${PORT}"})
    assert gateway.network_updates[-1] == (sandbox.sandbox_id, {"maskRequestHost": "localhost:${PORT}"})
    gateway.sandboxes[sandbox.sandbox_id]["allowPublicTraffic"] = True
    sandbox.update_network({"allow_public_traffic": False, "mask_request_host": "localhost:${PORT}"})
    assert gateway.network_updates[-1][1] == {"allowPublicTraffic": False, "maskRequestHost": "localhost:${PORT}"}


def test_none_is_not_set(gateway, sandbox):
    gateway.sandboxes[sandbox.sandbox_id]["allowPublicTraffic"] = True
    sandbox.update_network({"allow_public_traffic": False, "mask_request_host": None})
    assert gateway.network_updates[-1][1] == {"allowPublicTraffic": False}
    # Both None: nothing Anona's is set, so it is the stock SDK's update (and egress beside None is no mix).
    sandbox.update_network({"deny_out": ["8.8.8.8/32"], "mask_request_host": None})
    assert gateway.network_updates[-1][1] == {"denyOut": ["8.8.8.8/32"]}


def test_only_unset_ingress_values_are_refused(gateway, sandbox):
    sent = len(gateway.requests)
    for network in ({"allow_public_traffic": None}, {"allow_public_traffic": None, "mask_request_host": None}):
        with pytest.raises(InvalidArgumentException, match="nothing is set in this update; nothing was sent"):
            sandbox.update_network(network)
    assert len(gateway.requests) == sent, "no request was made"
    # A plain {} is still the stock SDK's empty update.
    sandbox.update_network({})
    assert len(gateway.requests) == sent + 1 and gateway.network_updates[-1][1] in (None, {})
