"""Anona Runners: read GitHub Actions runner installations and jobs.

Beta: Anona Runners may change.

Gateway contract (Anona routes, not E2B): ``GET /v1/runners/installations``,
``POST /v1/runners/installations/link``, ``GET /v1/runners/jobs`` and
``GET /v1/runners/jobs/{id}``. Responses are camelCase; the dataclasses here use
snake_case. A ``401`` raises ``AuthenticationException``; ``403
runners_not_eligible`` raises the same type carrying the API's message.
"""

from __future__ import annotations

from dataclasses import dataclass, field
from typing import Any, Dict, List, Optional, Tuple
from urllib.parse import quote, urlencode

from e2b.connection_config import ConnectionConfig

from anona_compute._http import get_json, post_json


@dataclass
class Installation:
    id: int
    account_login: str
    account_type: str
    suspended: bool
    linked_at: str

    @classmethod
    def _from(cls, d: Dict[str, Any]) -> "Installation":
        return cls(
            id=int(d["id"]),
            account_login=d.get("accountLogin", ""),
            account_type=d.get("accountType", ""),
            suspended=bool(d.get("suspended", False)),
            linked_at=d.get("linkedAt", ""),
        )


@dataclass
class InstallationList:
    eligible: bool
    reason: str
    allowed_sizes: List[str] = field(default_factory=list)
    installations: List[Installation] = field(default_factory=list)


@dataclass
class RunnerRerun:
    """An interrupted job's automatic re-run.

    ``status`` is ``pending`` (until the workflow run completes), ``requested``
    (GitHub accepted it), ``skipped``, ``expired`` or ``error``; ``reason`` says
    why for the last three.
    """

    status: str
    at: Optional[str]
    reason: str = ""

    @classmethod
    def _from(cls, d: Optional[Dict[str, Any]]) -> Optional["RunnerRerun"]:
        if not d:
            return None
        return cls(status=d.get("status", ""), at=d.get("at") or None, reason=d.get("reason", ""))


@dataclass
class RunnerJob:
    id: str
    repo: str
    workflow: str
    job_name: str
    label: str
    size: str
    status: str
    reason: str
    sandbox_id: Optional[str]
    queued_at: Optional[str]
    started_at: Optional[str]
    finished_at: Optional[str]
    conclusion: Optional[str]
    github_url: str
    #: ``"on-demand"``, or the capacity class of a runner that can be interrupted.
    capacity: str = "on-demand"
    #: The job failed because its runner lost its capacity.
    interrupted: bool = False
    #: The automatic re-run of an interrupted job, or None.
    rerun: Optional[RunnerRerun] = None

    @classmethod
    def _from(cls, d: Dict[str, Any]) -> "RunnerJob":
        return cls(
            id=d["id"],
            repo=d.get("repo", ""),
            workflow=d.get("workflow", ""),
            job_name=d.get("jobName", ""),
            label=d.get("label", ""),
            size=d.get("size", ""),
            status=d.get("status", ""),
            reason=d.get("reason", ""),
            sandbox_id=d.get("sandboxId") or None,
            queued_at=d.get("queuedAt") or None,
            started_at=d.get("startedAt") or None,
            finished_at=d.get("finishedAt") or None,
            conclusion=d.get("conclusion") or None,
            github_url=d.get("githubUrl", ""),
            capacity=d.get("capacity") or "on-demand",
            interrupted=bool(d.get("interrupted", False)),
            rerun=RunnerRerun._from(d.get("rerun")),
        )


class Runners:
    """``anona_compute.Runners()``: installations and jobs of Anona Runners."""

    def __init__(self, api_key: Optional[str] = None, api_url: Optional[str] = None):
        self._api_key = api_key
        self._api_url = api_url

    @property
    def _config(self) -> ConnectionConfig:
        # Resolved like anona_compute.Sandbox: the arguments, then ANONA_COMPUTE_*,
        # then ANONA_*, then E2B_* (since 0.6.0). Nothing is written to os.environ, so a
        # stock e2b call later in the process is never handed the Anona key.
        # anona_defaults also refuses an Anona key a host only E2B_* chose, and
        # warns about conflicting variables other than those the arguments decide.
        from anona_compute.sandbox import anona_defaults

        explicit = {k: v for k, v in (("api_key", self._api_key), ("api_url", self._api_url)) if v}
        params = dict(anona_defaults(explicit))
        params.update(explicit)
        return ConnectionConfig(**params)

    def list_installations(self) -> InstallationList:
        body = get_json(self._config, "/v1/runners/installations") or {}
        return InstallationList(
            eligible=bool(body.get("eligible", False)),
            reason=body.get("reason", ""),
            allowed_sizes=list(body.get("allowedSizes") or []),
            installations=[Installation._from(i) for i in body.get("installations") or []],
        )

    def link_url(self) -> str:
        body = post_json(self._config, "/v1/runners/installations/link") or {}
        return body.get("url", "")

    def list_jobs(
        self, repo: Optional[str] = None, status: Optional[str] = None, limit: int = 20,
        before: Optional[str] = None,
    ) -> List[RunnerJob]:
        """One page of jobs, newest first. Use :meth:`list_jobs_page` for the cursor."""
        return self.list_jobs_page(repo, status, limit, before)[0]

    def list_jobs_page(
        self, repo: Optional[str] = None, status: Optional[str] = None, limit: int = 20,
        before: Optional[str] = None,
    ) -> Tuple[List[RunnerJob], str]:
        """One page of jobs and the cursor for the next older page ("" when none)."""
        params = {}
        if repo:
            params["repo"] = repo
        if status:
            params["status"] = status
        if before:
            params["before"] = before
        params["limit"] = str(limit)
        body = get_json(self._config, "/v1/runners/jobs?" + urlencode(params, quote_via=quote)) or {}
        return [RunnerJob._from(j) for j in body.get("jobs") or []], body.get("nextCursor") or ""

    def get_job(self, id: str) -> RunnerJob:
        body = get_json(self._config, f"/v1/runners/jobs/{quote(id, safe='')}") or {}
        return RunnerJob._from(body)
