import pytest

e2b_desktop = pytest.importorskip("e2b_desktop")


def test_desktop_sandbox_extends_e2b_desktop():
    import anona_compute.desktop

    assert issubclass(anona_compute.desktop.Sandbox, e2b_desktop.Sandbox)
    for name in ("live", "ssh", "idle_pause", "live_url"):
        assert hasattr(anona_compute.desktop.Sandbox, name)


def test_live_url_mints_a_control_desktop_token(sandbox, gateway):
    import anona_compute.desktop

    # e2b_desktop.Sandbox.create starts Xvfb through envd, which the fake
    # gateway does not serve, so call the method on a plain anona_compute.Sandbox.
    url = anona_compute.desktop.Sandbox.live_url(sandbox, ttl=120)
    _, path, _, body = gateway.requests[-1]
    assert path == f"/v1/sandboxes/{sandbox.sandbox_id}/viewer-tokens"
    assert body == {"scope": "control", "channels": ["desktop"], "ttlSeconds": 120}
    assert "#t=" in url
    anona_compute.desktop.Sandbox.live_url(sandbox, control=False)
    assert gateway.requests[-1][3]["scope"] == "view"


def test_desktop_sandbox_has_help_and_rollback():
    import anona_compute.desktop

    for name in ("help", "ask_for_help", "rollback", "rollback_sandbox"):
        assert hasattr(anona_compute.desktop.Sandbox, name)


def test_desktop_create_sends_size_and_tailscale_as_metadata(monkeypatch):
    import anona_compute.desktop

    seen = {}

    def fake_create(cls, template=None, *args, **kwargs):
        seen["args"], seen["kwargs"] = args, kwargs
        return "sbx"

    monkeypatch.setattr(e2b_desktop.Sandbox, "create", classmethod(fake_create))
    S = anona_compute.desktop.Sandbox
    S.create("desktop", size="m", tailscale=True, metadata={"job": "1"}, timeout=60)
    assert seen["kwargs"]["metadata"] == {"job": "1", "anona.size": "medium", "anona.tailscale": "true"}
    assert seen["kwargs"]["timeout"] == 60
    S.create("desktop", None, None, None, 60, {"k": "v"}, size="small")  # metadata is the fifth positional
    assert seen["args"][4] == {"k": "v", "anona.size": "small"}
    S.create("desktop")
    assert "metadata" not in seen["kwargs"]


def test_desktop_rollback_reaches_the_gateway(sandbox, gateway):
    import e2b

    import anona_compute.desktop

    if not hasattr(e2b.Sandbox, "create_snapshot"):
        pytest.skip("this e2b SDK has no named snapshots")
    info = sandbox.create_snapshot()
    res = anona_compute.desktop.Sandbox.rollback(sandbox, info.snapshot_id)
    assert res.status == "success"
    assert gateway.requests[-1][1] == f"/sandboxes/{sandbox.sandbox_id}/rollback"
