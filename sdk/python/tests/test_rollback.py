"""sandbox.rollback and Sandbox.rollback_sandbox reach POST /sandboxes/{id}/rollback."""

import e2b
import pytest
from e2b.exceptions import InvalidArgumentException, NotFoundException, SandboxException

import anona_compute
from fake_gateway import API_KEY

pytestmark = pytest.mark.skipif(
    not hasattr(e2b.Sandbox, "create_snapshot"), reason="this e2b SDK has no named snapshots"
)


def test_rollback_by_id_and_name(gateway, sandbox):
    info = sandbox.create_snapshot(name="ckpt")
    for ref in (info.snapshot_id, "ckpt"):
        res = sandbox.rollback(ref)
        assert res == anona_compute.RollbackResult(sandbox.sandbox_id, info.snapshot_id, "success")
        method, path, headers, body = gateway.requests[-1]
        assert (method, path) == ("POST", f"/sandboxes/{sandbox.sandbox_id}/rollback")
        assert body == {"snapshotID": ref}
        assert headers["x-api-key"] == API_KEY


def test_rollback_sandbox_by_id(gateway, sandbox):
    info = sandbox.create_snapshot()
    res = anona_compute.Sandbox.rollback_sandbox(sandbox.sandbox_id, info.snapshot_id, api_url=gateway.url)
    assert res.sandbox_id == sandbox.sandbox_id and res.status == "success"


def test_rollback_refusals(gateway, sandbox):
    other = anona_compute.Sandbox.create(api_url=gateway.url)
    theirs = other.create_snapshot()
    with pytest.raises(InvalidArgumentException, match="only to its own snapshots"):
        sandbox.rollback(theirs.snapshot_id)
    with pytest.raises(NotFoundException):
        sandbox.rollback("nosuch")
    with pytest.raises(InvalidArgumentException):
        sandbox.rollback("  ")
    # A failure partway names the kept checkpoint in its message.
    path = f"/sandboxes/{sandbox.sandbox_id}/rollback"
    gateway.fail(path, 500, {"code": 500, "error_code": "rollback_failed", "checkpointID": "snap_x",
                             "message": "rolling back did not finish; kept as snapshot snap_x"})
    mine = sandbox.create_snapshot()
    with pytest.raises(SandboxException, match="snap_x"):
        sandbox.rollback(mine.snapshot_id)
