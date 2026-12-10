"""Volume mounts come from the E2B SDK unchanged: anona_compute.Sandbox.create
passes volume_mounts through to e2b, which sends them as volumeMounts. This
checks the body the gateway receives. Passes on the pinned e2b 2.61."""

import e2b
import pytest

import anona_compute
from fake_gateway import API_KEY

pytestmark = pytest.mark.skipif(not hasattr(e2b, "Volume"), reason="this e2b SDK has no volumes")


def test_volume_mounts_reach_the_gateway(gateway, monkeypatch):
    monkeypatch.setenv("ANONA_API_KEY", API_KEY)
    anona_compute.Sandbox.create(api_url=gateway.url, volume_mounts={"/data": "my-vol"})
    creates = [b for m, p, _, b in gateway.requests if m == "POST" and p == "/v2/sandboxes"]
    assert creates[-1]["volumeMounts"] == [{"name": "my-vol", "path": "/data"}]


def test_no_volume_mounts_sends_none(gateway, monkeypatch):
    monkeypatch.setenv("ANONA_API_KEY", API_KEY)
    anona_compute.Sandbox.create(api_url=gateway.url)
    creates = [b for m, p, _, b in gateway.requests if m == "POST" and p == "/v2/sandboxes"]
    assert not creates[-1].get("volumeMounts")
