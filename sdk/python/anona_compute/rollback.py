"""Rollback: put a running sandbox back to one of its own snapshots, in place.

Gateway contract (an Anona route; E2B has no rollback):

- ``POST /sandboxes/{id}/rollback`` with ``{"snapshotID": "<id or name>"}``
  answers ``200 {"sandboxID", "snapshotID", "status": "success"}``.

The sandbox keeps its ID, address, preview URLs, network rules, metadata and
deadline. Its memory and disk become the snapshot's: files written after the
snapshot are gone, and processes running now are replaced by the ones running
then, so open commands and terminals are disconnected.

Only a running sandbox, and only to a snapshot taken of it
(``sandbox.create_snapshot()``). For another sandbox's snapshot, start a new
sandbox from it: ``Sandbox.create(snapshot_id)``.

The gateway saves the sandbox's state from just before the rollback first. If
the rollback fails partway, that save is kept as a snapshot and the error's
message names it, so nothing is lost; it is deleted when the rollback succeeds.
"""

from __future__ import annotations

from dataclasses import dataclass
from typing import TYPE_CHECKING
from urllib.parse import quote

from e2b.exceptions import InvalidArgumentException

from anona_compute._http import post_json

if TYPE_CHECKING:
    from e2b.connection_config import ConnectionConfig

#: Seconds to wait for the answer. The gateway saves the sandbox's state first
#: and the engine then restores the snapshot, which together can take minutes
#: for a large sandbox.
ROLLBACK_TIMEOUT = 300.0


@dataclass(frozen=True)
class RollbackResult:
    sandbox_id: str
    snapshot_id: str
    status: str


def rollback(config: "ConnectionConfig", sandbox_id: str, snapshot_id: str,
             timeout: float = ROLLBACK_TIMEOUT) -> RollbackResult:
    """``POST /sandboxes/{sandbox_id}/rollback``. ``snapshot_id`` is a snapshot ID or name."""
    if not isinstance(snapshot_id, str) or not snapshot_id.strip():
        raise InvalidArgumentException("snapshot_id is required: the ID or name of a snapshot of this sandbox")
    body = post_json(
        config,
        f"/sandboxes/{quote(sandbox_id, safe='')}/rollback",
        {"snapshotID": snapshot_id.strip()},
        timeout=timeout,
    ) or {}
    return RollbackResult(
        sandbox_id=str(body.get("sandboxID") or sandbox_id),
        snapshot_id=str(body.get("snapshotID") or ""),
        status=str(body.get("status") or ""),
    )
