import os
import sys

import pytest

sys.path.insert(0, os.path.dirname(__file__))

from fake_gateway import API_KEY, FakeGateway  # noqa: E402

_E2B_VARS = ("E2B_API_KEY", "E2B_DOMAIN", "E2B_API_URL", "E2B_DEBUG", "E2B_SANDBOX_URL")
_ANONA_VARS = (
    "ANONA_API_KEY",
    "ANONA_DOMAIN",
    "ANONA_API_URL",
    "ANONA_COMPUTE_API_KEY",
    "ANONA_COMPUTE_DOMAIN",
    "ANONA_COMPUTE_API_URL",
)


@pytest.fixture(autouse=True)
def clean_env(monkeypatch):
    from anona_compute import _config

    for name in _E2B_VARS + _ANONA_VARS:
        monkeypatch.delenv(name, raising=False)
    # The env-conflict warning fires once per process; each test starts fresh.
    _config._settled.clear()
    _config._copied.clear()
    _config._configured.clear()
    yield
    _config._settled.clear()
    _config._copied.clear()
    _config._configured.clear()


@pytest.fixture
def gateway():
    with FakeGateway() as gw:
        yield gw


@pytest.fixture
def sandbox(gateway, monkeypatch):
    import anona_compute

    monkeypatch.setenv("ANONA_API_KEY", API_KEY)
    sbx = anona_compute.Sandbox.create(api_url=gateway.url)
    return sbx
