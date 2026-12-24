import os

import e2b
import pytest
from e2b.connection_config import ConnectionConfig

import anona_compute
from anona_compute._config import apply_env


def test_defaults_point_at_anona_domain():
    params = anona_compute.Sandbox._resolve_api_params()
    cfg = ConnectionConfig(**params)
    assert cfg.domain == "compute.anonalabs.com"
    assert cfg.api_url == "https://api.compute.anonalabs.com"
    assert anona_compute.DEFAULT_API_URL == cfg.api_url


def test_anona_api_key_maps_to_e2b(monkeypatch):
    monkeypatch.setenv("ANONA_API_KEY", "e2b_" + "ab" * 20)
    cfg = ConnectionConfig(**anona_compute.Sandbox._resolve_api_params())
    assert cfg.api_key == "e2b_" + "ab" * 20


def test_anona_api_key_that_is_not_a_compute_key_is_never_sent(monkeypatch):
    # ANONA_API_KEY is shared with Anona Memory; its key must not reach the compute API.
    monkeypatch.setenv("ANONA_API_KEY", "anona_mem_" + "ab" * 20)
    assert "api_key" not in anona_compute.Sandbox._resolve_api_params()
    env = {"ANONA_API_KEY": "anona_mem_" + "ab" * 20}
    apply_env(env)
    assert "E2B_API_KEY" not in env
    env = {"ANONA_API_KEY": "ac_" + "ab" * 20}
    apply_env(env)
    assert env["E2B_API_KEY"] == "ac_" + "ab" * 20


@pytest.mark.filterwarnings("ignore::anona_compute.AnonaConfigWarning")  # conflicts on purpose
def test_anona_variables_win_over_e2b(monkeypatch):
    # Since 0.6.0, the same order as the anona-compute CLI.
    monkeypatch.setenv("ANONA_API_KEY", "e2b_" + "ab" * 20)
    monkeypatch.setenv("E2B_API_KEY", "e2b_" + "cd" * 20)
    monkeypatch.setenv("ANONA_DOMAIN", "anona.test")
    monkeypatch.setenv("E2B_DOMAIN", "example.test")
    cfg = ConnectionConfig(**anona_compute.Sandbox._resolve_api_params())
    assert cfg.api_key == "e2b_" + "ab" * 20
    assert cfg.domain == "anona.test"


def test_e2b_variables_count_when_no_anona_one_is_set(monkeypatch):
    monkeypatch.setenv("E2B_API_KEY", "e2b_" + "cd" * 20)
    monkeypatch.setenv("E2B_DOMAIN", "example.test")
    cfg = ConnectionConfig(**anona_compute.Sandbox._resolve_api_params())
    assert cfg.api_key == "e2b_" + "cd" * 20
    assert cfg.domain == "example.test"


def test_per_call_params_win(monkeypatch):
    monkeypatch.setenv("ANONA_DOMAIN", "a.test")
    cfg = ConnectionConfig(**anona_compute.Sandbox._resolve_api_params(domain="b.test"))
    assert cfg.domain == "b.test"


def test_configure_sets_e2b_env_for_stock_sdk():
    anona_compute.configure(api_key="e2b_" + "ef" * 20)
    assert os.environ["E2B_API_KEY"] == "e2b_" + "ef" * 20
    assert os.environ["E2B_DOMAIN"] == "compute.anonalabs.com"
    # The stock SDK now resolves the Anona API without the extras.
    assert ConnectionConfig().api_url == "https://api.compute.anonalabs.com"
    assert e2b.Sandbox is not anona_compute.Sandbox and issubclass(anona_compute.Sandbox, e2b.Sandbox)


def test_apply_env_does_not_override_existing():
    env = {"ANONA_API_KEY": "x", "E2B_API_KEY": "y", "ANONA_DOMAIN": "d.test"}
    apply_env(env)
    assert env["E2B_API_KEY"] == "y"
    assert env["E2B_DOMAIN"] == "d.test"


def test_cli_names_are_read_when_nothing_else_is_set(monkeypatch):
    # The anona-compute CLI's names, so one shell setup serves the CLI and the SDK.
    monkeypatch.setenv("ANONA_COMPUTE_API_KEY", "ac_" + "ab" * 20)
    monkeypatch.setenv("ANONA_COMPUTE_DOMAIN", "cli.test")
    cfg = ConnectionConfig(**anona_compute.Sandbox._resolve_api_params())
    assert cfg.api_key == "ac_" + "ab" * 20
    assert cfg.domain == "cli.test"
    monkeypatch.setenv("ANONA_COMPUTE_API_URL", "https://api.url.test")
    assert anona_compute.Sandbox._resolve_api_params()["api_url"] == "https://api.url.test"
    env = {"ANONA_COMPUTE_API_KEY": "ac_" + "cd" * 20, "ANONA_COMPUTE_DOMAIN": "cli.test"}
    apply_env(env)
    assert env["E2B_API_KEY"] == "ac_" + "cd" * 20
    assert env["E2B_DOMAIN"] == "cli.test"


@pytest.mark.filterwarnings("ignore::anona_compute.AnonaConfigWarning")  # conflicts on purpose
def test_cli_names_come_first(monkeypatch):
    # Since 0.6.0: ANONA_COMPUTE_*, then ANONA_*, then E2B_*, as in the CLI.
    monkeypatch.setenv("ANONA_COMPUTE_API_KEY", "ac_" + "11" * 20)
    monkeypatch.setenv("ANONA_COMPUTE_DOMAIN", "cli.test")
    monkeypatch.setenv("ANONA_COMPUTE_API_URL", "https://api.cli.test")
    monkeypatch.setenv("ANONA_API_KEY", "ac_" + "22" * 20)
    monkeypatch.setenv("ANONA_DOMAIN", "anona.test")
    monkeypatch.setenv("ANONA_API_URL", "https://api.anona.test")
    params = anona_compute.Sandbox._resolve_api_params()
    assert (params["api_key"], params["domain"], params["api_url"]) == ("ac_" + "11" * 20, "cli.test", "https://api.cli.test")
    monkeypatch.setenv("E2B_API_KEY", "ac_" + "33" * 20)
    monkeypatch.setenv("E2B_DOMAIN", "e2b.test")
    cfg = ConnectionConfig(**anona_compute.Sandbox._resolve_api_params())
    assert (cfg.api_key, cfg.domain) == ("ac_" + "11" * 20, "cli.test")
    env = {"ANONA_COMPUTE_API_KEY": "c", "ANONA_API_KEY": "ac_" + "22" * 20, "ANONA_COMPUTE_DOMAIN": "c.test", "E2B_DOMAIN": "e.test"}
    apply_env(env)
    assert env["E2B_API_KEY"] == "c"
    assert env["E2B_DOMAIN"] == "c.test"


def test_a_memory_key_in_anona_api_key_falls_through_to_the_cli_name(monkeypatch):
    monkeypatch.setenv("ANONA_API_KEY", "anona_mem_" + "ab" * 20)
    monkeypatch.setenv("ANONA_COMPUTE_API_KEY", "ac_" + "ab" * 20)
    assert anona_compute.Sandbox._resolve_api_params()["api_key"] == "ac_" + "ab" * 20


def test_version_is_a_string():
    assert isinstance(anona_compute.__version__, str) and anona_compute.__version__


def test_gateway_error_carries_request_id():
    import httpx

    from anona_compute._http import _error

    body = {"code": 500, "message": "could not start the sandbox", "requestId": "req-body"}
    err = _error(httpx.Response(500, json=body))
    assert str(err) == "500: could not start the sandbox (request req-body)"
    err = _error(httpx.Response(500, json=body, headers={"X-Request-Id": "req-hdr"}))
    assert str(err) == "500: could not start the sandbox (request req-hdr)"


def test_connection_defaults_resolves_without_a_request(monkeypatch):
    monkeypatch.setenv("ANONA_DOMAIN", "a.test")
    assert anona_compute.Sandbox.connection_defaults()["domain"] == "a.test"
    assert anona_compute.Sandbox.connection_defaults(domain="b.test")["domain"] == "b.test"


def test_connection_defaults_key_rules(monkeypatch):
    for name in ("E2B_API_KEY", "ANONA_COMPUTE_API_KEY"):
        monkeypatch.delenv(name, raising=False)
    key = "ac_" + "cd" * 20
    monkeypatch.setenv("ANONA_API_KEY", key)
    assert anona_compute.Sandbox.connection_defaults().get("api_key") == key
    monkeypatch.setenv("ANONA_API_KEY", "mem_" + "cd" * 20)
    assert "api_key" not in anona_compute.Sandbox.connection_defaults()
    monkeypatch.setenv("ANONA_API_KEY", key)
    monkeypatch.setenv("E2B_API_KEY", "e2b_" + "ef" * 20)
    assert anona_compute.Sandbox.connection_defaults().get("api_key") == key  # since 0.6.0
    monkeypatch.setenv("ANONA_API_KEY", "mem_" + "cd" * 20)
    assert anona_compute.Sandbox.connection_defaults().get("api_key") == "e2b_" + "ef" * 20


def test_connection_defaults_applies_the_credential_guard(monkeypatch):
    for name in ("E2B_API_KEY", "ANONA_COMPUTE_API_KEY"):
        monkeypatch.delenv(name, raising=False)
    monkeypatch.setenv("ANONA_API_KEY", "ac_" + "cd" * 20)
    monkeypatch.setenv("E2B_DOMAIN", "other.test")
    with pytest.raises(anona_compute.AnonaCredentialError):
        anona_compute.Sandbox.connection_defaults()
