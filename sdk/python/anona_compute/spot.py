"""Tide sandboxes: half-price capacity that can be stopped at any time and is not saved.

(Tide is the customer-facing name; the wire value ``"spot"`` is unchanged.)

A Tide sandbox runs on interruptible capacity. It is warned before it is
stopped: first an early risk warning, then a notice about two minutes before
the deadline, when every process in it is sent ``SIGTERM``. It cannot be
paused, forked, snapshotted or resumed, and is never moved: once stopped it is
gone, so write out anything you want to keep.

The E2B SDK cannot send the create body's ``capacity`` (an Anona extension),
so ``spot=True`` sends it in the metadata key ``anona.capacity``. The warning
state comes back in the sandbox's metadata, which :func:`interruption` reads.
"""

from __future__ import annotations

from dataclasses import dataclass
from datetime import datetime
from typing import Any, Literal, Mapping

SPOT_METADATA_KEY = "anona.capacity"
SPOT = "spot"
INTERRUPTION_METADATA_KEY = "anona.interruption"
INTERRUPTION_SINCE_METADATA_KEY = "anona.interruption_since"
INTERRUPT_AT_METADATA_KEY = "anona.interrupt_at"

InterruptionLevel = Literal["risk", "notice"]
_LEVELS = ("risk", "notice")


def spot_metadata(metadata: dict[str, str] | None = None) -> dict[str, str]:
    """Return ``metadata`` with the Tide capacity requested."""
    out = dict(metadata or {})
    out[SPOT_METADATA_KEY] = SPOT
    return out


@dataclass(frozen=True)
class Interruption:
    """A Tide sandbox's warning state.

    ``level`` is ``None`` (no warning), ``"risk"`` (the capacity may be
    reclaimed soon; nothing is stopped yet) or ``"notice"`` (it will be stopped
    at ``interrupt_at``). ``since`` is when the current level was first reached.
    """

    level: InterruptionLevel | None = None
    since: datetime | None = None
    interrupt_at: datetime | None = None

    def __bool__(self) -> bool:
        return self.level is not None


def _metadata(source: Any) -> Mapping[str, str]:
    if source is None:
        return {}
    if isinstance(source, Mapping):
        return source
    md = getattr(source, "metadata", None)
    if isinstance(md, Mapping):
        return md
    get_info = getattr(source, "get_info", None)
    if callable(get_info):
        return _metadata(get_info())
    raise TypeError(f"expected a sandbox, a sandbox info or a metadata dict, got {type(source).__name__}")


def _time(value: str | None) -> datetime | None:
    if not value:
        return None
    try:
        return datetime.fromisoformat(value.replace("Z", "+00:00"))
    except ValueError:
        return None


def is_spot(source: Any) -> bool:
    """Whether a sandbox runs on Tide capacity.

    ``source`` is a sandbox (its info is fetched), a ``SandboxInfo`` or
    anything else with ``metadata``, or the metadata dict itself.
    """
    return _metadata(source).get(SPOT_METADATA_KEY) == SPOT


def interruption(source: Any) -> Interruption:
    """The Tide warning state of a sandbox; falsy when there is none.

    ``source`` is as for :func:`is_spot`. Pass a fresh ``get_info()`` (or the
    sandbox itself) to see the current state.
    """
    md = _metadata(source)
    level = md.get(INTERRUPTION_METADATA_KEY)
    if level not in _LEVELS:
        return Interruption()
    return Interruption(
        level=level,  # type: ignore[arg-type]
        since=_time(md.get(INTERRUPTION_SINCE_METADATA_KEY)),
        interrupt_at=_time(md.get(INTERRUPT_AT_METADATA_KEY)),
    )
