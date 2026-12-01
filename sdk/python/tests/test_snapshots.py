"""Named snapshots come from the E2B SDK unchanged: anona_compute.Sandbox
inherits create_snapshot, list_snapshots, delete_snapshot and create from a
snapshot. These tests check that they reach the gateway's routes."""

import e2b
import pytest

import anona_compute

pytestmark = pytest.mark.skipif(
    not hasattr(e2b.Sandbox, "create_snapshot"), reason="this e2b SDK has no named snapshots"
)


def test_snapshot_round_trip(gateway, sandbox):
    info = sandbox.create_snapshot(name="ckpt")
    assert info.snapshot_id.startswith("snap_")
    assert info.names == ["ckpt"]
    assert ("POST", f"/sandboxes/{sandbox.sandbox_id}/snapshots") in [(m, p) for m, p, _, _ in gateway.requests]

    listed = anona_compute.Sandbox.list_snapshots(api_url=gateway.url).next_items(api_url=gateway.url)
    assert [s.snapshot_id for s in listed] == [info.snapshot_id]

    # Sandbox.create(snapshot_id): the snapshot id goes as the templateID.
    anona_compute.Sandbox.create(info.snapshot_id, api_url=gateway.url)
    creates = [b for m, p, _, b in gateway.requests if m == "POST" and p == "/v2/sandboxes"]
    assert creates[-1]["templateID"] == info.snapshot_id

    assert anona_compute.Sandbox.delete_snapshot(info.snapshot_id, api_url=gateway.url) is True
    assert anona_compute.Sandbox.delete_snapshot(info.snapshot_id, api_url=gateway.url) is False


def test_filesystem_mode_is_refused(gateway, sandbox):
    with pytest.raises(Exception, match="memory=false is not supported"):
        sandbox.create_snapshot(mode="filesystem")
