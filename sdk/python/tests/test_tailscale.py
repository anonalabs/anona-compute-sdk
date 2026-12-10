from types import SimpleNamespace

import e2b

import anona_compute
from anona_compute import TAILSCALE_METADATA_KEY, tailscale_metadata, tailscale_status


def test_tailscale_metadata_keeps_metadata():
    assert tailscale_metadata({"name": "x"}) == {"name": "x", TAILSCALE_METADATA_KEY: "true"}
    assert tailscale_metadata() == {"anona.tailscale": "true"}


def test_create_passes_tailscale_as_metadata(monkeypatch):
    seen = {}

    def fake_create(cls, template=None, *args, **kwargs):
        seen["args"], seen["kwargs"] = args, kwargs
        return "sbx"

    monkeypatch.setattr(e2b.Sandbox, "create", classmethod(fake_create))
    anona_compute.Sandbox.create("base", tailscale=True, metadata={"job": "1"})
    assert seen["kwargs"]["metadata"] == {"job": "1", "anona.tailscale": "true"}
    anona_compute.Sandbox.create("base", 300, {"k": "v"}, spot=True, tailscale=True)
    assert seen["args"] == (300, {"k": "v", "anona.capacity": "spot", "anona.tailscale": "true"})
    anona_compute.Sandbox.create("base")
    assert "metadata" not in seen["kwargs"]


def test_tailscale_status_reads_metadata():
    md = {"anona.tailscale.state": "joined", "anona.tailscale.ip": "100.64.0.7"}
    got = tailscale_status(md)
    assert got.state == "joined" and got.ip == "100.64.0.7" and bool(got)
    assert tailscale_status(SimpleNamespace(metadata=md)) == got
    assert not tailscale_status({}) and not tailscale_status(None)
