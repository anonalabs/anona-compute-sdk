"""Preview links, public ports and rename reach the gateway's /v1/sandboxes/{id} routes."""

import pytest
from e2b.exceptions import InvalidArgumentException, NotFoundException

import anona_compute
from fake_gateway import API_KEY


def test_create_preview_link(gateway, sandbox):
    link = sandbox.create_preview_link(3000, ttl=900)
    assert isinstance(link, anona_compute.PreviewLink)
    assert link.sandbox_id == sandbox.sandbox_id and link.port == 3000
    assert link.url.startswith(f"https://3000-{sandbox.sandbox_id}.") and "anona_sig=" in link.url
    assert link.expires_at.endswith("Z")
    method, path, headers, body = gateway.requests[-1]
    assert (method, path) == ("POST", f"/v1/sandboxes/{sandbox.sandbox_id}/preview-links")
    assert body == {"port": 3000, "ttlSeconds": 900}
    assert headers["x-api-key"] == API_KEY
    # The default lifetime is one hour.
    sandbox.create_preview_link(8080)
    assert gateway.requests[-1][3] == {"port": 8080, "ttlSeconds": 3600}


def test_create_preview_link_refusals(gateway, sandbox):
    sent = len(gateway.requests)
    for port in (0, 65536, 49983, 49800, "3000", True):
        with pytest.raises(InvalidArgumentException):
            sandbox.create_preview_link(port)
    for ttl in (59, 86401, 60.5):
        with pytest.raises(InvalidArgumentException):
            sandbox.create_preview_link(3000, ttl=ttl)
    assert len(gateway.requests) == sent, "invalid arguments must not reach the gateway"
    with pytest.raises(NotFoundException):
        anona_compute.Sandbox.create_sandbox_preview_link("nosuch", 3000, api_url=gateway.url, api_key=API_KEY)


def test_create_sandbox_preview_link_by_id(gateway, sandbox):
    link = anona_compute.Sandbox.create_sandbox_preview_link(sandbox.sandbox_id, 5173, ttl=60, api_url=gateway.url)
    assert link.port == 5173 and link.sandbox_id == sandbox.sandbox_id


def test_revoke_preview_links(gateway, sandbox):
    assert sandbox.revoke_preview_links() is None
    assert gateway.requests[-1][:2] == ("POST", f"/v1/sandboxes/{sandbox.sandbox_id}/preview-links:revoke-all")
    anona_compute.Sandbox.revoke_sandbox_preview_links(sandbox.sandbox_id, api_url=gateway.url)
    assert gateway.revoked == [sandbox.sandbox_id] * 2
    with pytest.raises(NotFoundException):
        anona_compute.Sandbox.revoke_sandbox_preview_links("nosuch", api_url=gateway.url)


def test_public_ports(gateway, sandbox):
    assert sandbox.get_access() == anona_compute.SandboxAccess(sandbox.sandbox_id, False, (), 0)
    sandbox.make_port_public(8080)
    access = sandbox.make_port_public(3000)
    assert access.public_ports == (3000, 8080)
    assert gateway.requests[-1][:2] == ("PUT", f"/v1/sandboxes/{sandbox.sandbox_id}/ports/3000")
    assert gateway.requests[-1][3] == {"public": True}
    access = sandbox.make_port_private(8080)
    assert access.public_ports == (3000,) and gateway.requests[-1][3] == {"public": False}
    by_id = anona_compute.Sandbox.get_sandbox_access(sandbox.sandbox_id, api_url=gateway.url)
    assert by_id.public_ports == (3000,)
    assert anona_compute.Sandbox.make_sandbox_port_private(sandbox.sandbox_id, 3000, api_url=gateway.url).public_ports == ()
    assert anona_compute.Sandbox.make_sandbox_port_public(sandbox.sandbox_id, 9000, api_url=gateway.url).public_ports == (9000,)


def test_public_ports_refusals(gateway, sandbox):
    gateway.plan = "free"
    # The error type is left loose on purpose: only the status and message are the contract here.
    with pytest.raises(Exception, match="403: on the Free plan every port"):
        sandbox.make_port_public(8080)
    # Making a port private stays allowed on Free.
    assert sandbox.make_port_private(8080).public_ports == ()
    with pytest.raises(InvalidArgumentException):
        sandbox.make_port_public(49983)
    with pytest.raises(NotFoundException):
        anona_compute.Sandbox.get_sandbox_access("nosuch", api_url=gateway.url, api_key=API_KEY)


def test_rename(gateway, sandbox):
    assert sandbox.rename("  nightly-eval ") == "nightly-eval"
    assert gateway.requests[-1][:2] == ("PUT", f"/v1/sandboxes/{sandbox.sandbox_id}/name")
    assert gateway.requests[-1][3] == {"name": "  nightly-eval "}
    assert anona_compute.Sandbox.rename_sandbox(sandbox.sandbox_id, "", api_url=gateway.url) == ""


def test_rename_refusals(gateway, sandbox):
    with pytest.raises(InvalidArgumentException, match="1 to 64"):
        sandbox.rename("-bad")
    with pytest.raises(InvalidArgumentException):
        sandbox.rename(None)  # type: ignore[arg-type]
    with pytest.raises(NotFoundException):
        anona_compute.Sandbox.rename_sandbox("nosuch", "x", api_url=gateway.url)
