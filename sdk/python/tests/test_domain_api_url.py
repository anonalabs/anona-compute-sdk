"""An explicit ``domain`` argument beats an API URL in the environment."""

import warnings

import pytest
from e2b.connection_config import ConnectionConfig

import anona_compute
from anona_compute import AnonaConfigWarning

pytest.importorskip("e2b_desktop")
import anona_compute.desktop  # noqa: E402

URL_VARS = ("E2B_API_URL", "ANONA_API_URL", "ANONA_COMPUTE_API_URL")


@pytest.mark.parametrize("cls", [anona_compute.Sandbox, anona_compute.desktop.Sandbox])
@pytest.mark.parametrize("var", URL_VARS)
def test_a_domain_argument_beats_an_env_api_url(monkeypatch, cls, var):
    monkeypatch.setenv(var, "https://api.env.test")
    cfg = ConnectionConfig(**cls._resolve_api_params(domain="arg.test"))
    assert cfg.domain == "arg.test"
    assert cfg.api_url == "https://api.arg.test"


def test_an_api_url_argument_still_beats_a_domain_argument(monkeypatch):
    monkeypatch.setenv("ANONA_API_URL", "https://api.env.test")
    cfg = ConnectionConfig(
        **anona_compute.Sandbox._resolve_api_params(domain="arg.test", api_url="https://direct.test")
    )
    assert cfg.api_url == "https://direct.test"


def test_without_a_domain_argument_the_env_api_url_still_counts(monkeypatch):
    monkeypatch.setenv("ANONA_COMPUTE_API_URL", "https://api.env.test")
    cfg = ConnectionConfig(**anona_compute.Sandbox._resolve_api_params())
    assert cfg.api_url == "https://api.env.test"


def test_a_domain_argument_in_debug_mode_keeps_the_local_url():
    cfg = ConnectionConfig(**anona_compute.Sandbox._resolve_api_params(domain="arg.test", debug=True))
    assert cfg.api_url == "http://localhost:3000"


@pytest.mark.parametrize("var", URL_VARS)
def test_configure_domain_beats_an_env_api_url(monkeypatch, var):
    monkeypatch.setenv(var, "https://api.env.test")
    anona_compute.configure(domain="arg.test")
    # The stock e2b SDK, reading only the environment, and the Anona Sandbox agree.
    assert ConnectionConfig().api_url == "https://api.arg.test"
    assert ConnectionConfig(**anona_compute.Sandbox._resolve_api_params()).api_url == "https://api.arg.test"


def test_a_domain_argument_suppresses_the_api_url_conflict(monkeypatch):
    monkeypatch.setenv("ANONA_API_URL", "https://api.a.test")
    monkeypatch.setenv("ANONA_COMPUTE_API_URL", "https://api.b.test")
    with warnings.catch_warnings(record=True) as caught:
        warnings.simplefilter("always")
        anona_compute.Sandbox._resolve_api_params(domain="arg.test")
    assert [w for w in caught if issubclass(w.category, AnonaConfigWarning)] == []
