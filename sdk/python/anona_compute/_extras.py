"""``HelpRollbackMixin``: help requests and rollback, shared by ``anona_compute.Sandbox`` and
``anona_compute.desktop.Sandbox``."""

from __future__ import annotations

from typing import Unpack

import e2b
from e2b.connection_config import ApiParams, ConnectionConfig

from anona_compute._guard import refuses_unknown
from anona_compute.help import DEFAULT_TIMEOUT, Help, HelpRequest
from anona_compute.rollback import ROLLBACK_TIMEOUT, RollbackResult, rollback as _rollback


class HelpRollbackMixin(e2b.Sandbox):
    @property
    def help(self) -> Help:
        """Help requests from outside: ``request()``, ``get()``, ``done()``, ``ask()``."""
        return Help(self.sandbox_id, self.connection_config)

    @refuses_unknown(dict.fromkeys(("timeoutSeconds", "timeout_seconds"), "did you mean timeout?"))
    def ask_for_help(
        self, reason: str, message: str | None = None, wait: bool = True, timeout: float = DEFAULT_TIMEOUT
    ) -> HelpRequest:
        """Ask a person for help on this sandbox and wait until they mark it done (``.done``) or ``timeout``
        seconds pass (``.timed_out``).

        With your API key and a sandbox ID, from your own code. For the agent inside the sandbox, use
        ``anona_compute.ask_for_help`` instead, which needs no API key.
        """
        return self.help.ask(reason, message, wait=wait, timeout=timeout)

    def rollback(self, snapshot_id: str, timeout: float = ROLLBACK_TIMEOUT) -> RollbackResult:
        """Put this running sandbox back to ``snapshot_id`` (an ID or name of a snapshot taken of it), in place.

        The sandbox keeps its ID, preview URLs, network rules, metadata and deadline; its memory and disk
        become the snapshot's. Files written since are gone and open commands are disconnected. If it fails
        partway, the error names a snapshot of the state from just before, which is kept.
        """
        return _rollback(self.connection_config, self.sandbox_id, snapshot_id, timeout)

    @classmethod
    def rollback_sandbox(
        cls, sandbox_id: str, snapshot_id: str, timeout: float = ROLLBACK_TIMEOUT, **opts: Unpack[ApiParams]
    ) -> RollbackResult:
        """``rollback`` by sandbox ID, without connecting to the sandbox first."""
        config = ConnectionConfig(**cls._resolve_api_params(**opts))
        return _rollback(config, sandbox_id, snapshot_id, timeout)
