from datetime import datetime, timezone
from types import SimpleNamespace

import e2b
import pytest

import anona_compute
from anona_compute import SPOT_METADATA_KEY, Interruption, interruption, is_spot, spot_metadata
from anona_compute.sandbox import SIZE_METADATA_KEY


def test_spot_metadata_keeps_metadata():
    assert spot_metadata({"name": "x"}) == {"name": "x", SPOT_METADATA_KEY: "spot"}
    assert spot_metadata() == {"anona.capacity": "spot"}


def test_create_passes_spot_as_metadata(monkeypatch):
    seen = {}

    def fake_create(cls, template=None, *args, **kwargs):
        seen["args"], seen["kwargs"] = args, kwargs
        return "sbx"

    monkeypatch.setattr(e2b.Sandbox, "create", classmethod(fake_create))
    anona_compute.Sandbox.create("base", spot=True, metadata={"job": "1"})
    assert seen["kwargs"]["metadata"] == {"job": "1", SPOT_METADATA_KEY: "spot"}
    anona_compute.Sandbox.create("base", 300, {"k": "v"}, size="small", spot=True)
    assert seen["args"] == (300, {"k": "v", SIZE_METADATA_KEY: "small", SPOT_METADATA_KEY: "spot"})
    anona_compute.Sandbox.create("base", spot=False)
    assert "metadata" not in seen["kwargs"]


def test_interruption_reads_metadata():
    md = {
        SPOT_METADATA_KEY: "spot",
        "anona.interruption": "notice",
        "anona.interruption_since": "2026-12-01T10:00:00Z",
        "anona.interrupt_at": "2026-12-01T10:02:00Z",
    }
    got = interruption(md)
    assert got.level == "notice" and bool(got)
    assert got.since == datetime(2026, 12, 1, 10, 0, tzinfo=timezone.utc)
    assert got.interrupt_at == datetime(2026, 12, 1, 10, 2, tzinfo=timezone.utc)
    assert interruption(SimpleNamespace(metadata=md)) == got
    assert is_spot(md) and is_spot(SimpleNamespace(metadata=md))


def test_interruption_none_and_risk():
    assert interruption({}) == Interruption() and not interruption({})
    assert interruption({"anona.interruption": "bogus"}).level is None
    risk = interruption({"anona.interruption": "risk", "anona.interruption_since": "not a time"})
    assert risk.level == "risk" and risk.since is None and risk.interrupt_at is None
    assert not is_spot({}) and not is_spot(None)


def test_interruption_fetches_info_from_a_sandbox():
    class Sbx:
        def get_info(self):
            return SimpleNamespace(metadata={SPOT_METADATA_KEY: "spot", "anona.interruption": "risk"})

    assert interruption(Sbx()).level == "risk"
    assert is_spot(Sbx())
    with pytest.raises(TypeError):
        interruption(42)
