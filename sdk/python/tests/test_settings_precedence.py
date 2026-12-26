"""The Python SDK, its Runners and configure() against the shared case table.

sdk/testdata/settings-precedence.json is generated from the rules in
sdk/testdata/gen_settings_precedence.py, not from this SDK's code, and the
TypeScript SDK runs the same cases (test/settings-precedence.test.ts), so the two
cannot drift apart. Every case also checks the credential rule: a key from an
ANONA_* variable never goes to a host that only an E2B_* variable chose.
"""

import json
import os
import subprocess
import sys
import warnings
from pathlib import Path

import pytest
from e2b.connection_config import ConnectionConfig

from anona_compute import AnonaCredentialError
from anona_compute._config import credential_refusal, resolve_api_url, resolve_setting
from anona_compute.runners import Runners
from anona_compute.sandbox import anona_defaults

TESTDATA = Path(__file__).resolve().parents[2] / "testdata"
CASES = json.loads((TESTDATA / "settings-precedence.json").read_text())["cases"]


def test_table_is_current():
    r = subprocess.run(
        [sys.executable, str(TESTDATA / "gen_settings_precedence.py"), "--check"], capture_output=True, text=True
    )
    assert r.returncode == 0, r.stderr


def _expected_key(case):
    src = case["expect"]["api_key_from"]
    if src is None:
        return None
    return case["args"]["api_key"] if src == "argument" else case["env"][src]


@pytest.fixture(autouse=True)
def quiet():
    with warnings.catch_warnings():
        warnings.simplefilter("ignore")
        yield


@pytest.mark.parametrize("case", CASES, ids=[c["name"] for c in CASES])
def test_sandbox(case, monkeypatch):
    for k, v in case["env"].items():
        monkeypatch.setenv(k, v)
    args, want = case["args"], case["expect"]
    refusal = credential_refusal(args)
    if want["refused"]:
        assert refusal is not None and refusal.startswith(f"anona-compute: {want['refused']} "), refusal
        with pytest.raises(AnonaCredentialError):
            anona_defaults(args)
        return
    assert refusal is None
    assert resolve_setting("api_key", args)[1] == want["api_key_from"]
    assert resolve_api_url(args) == (want["api_url"], want["api_url_from"])
    cfg = ConnectionConfig(**{**anona_defaults(args), **args})
    assert cfg.api_key == _expected_key(case)
    assert cfg.api_url == want["api_url"]


@pytest.mark.parametrize("case", [c for c in CASES if "domain" not in c["args"]],
                         ids=[c["name"] for c in CASES if "domain" not in c["args"]])
def test_runners(case, monkeypatch):
    for k, v in case["env"].items():
        monkeypatch.setenv(k, v)
    args, want = case["args"], case["expect"]
    r = Runners(api_key=args.get("api_key"), api_url=args.get("api_url"))
    if want["refused"]:
        with pytest.raises(AnonaCredentialError):
            r._config  # noqa: B018 - resolving is the call under test
        return
    cfg = r._config
    assert cfg.api_key == _expected_key(case)
    assert cfg.api_url == want["api_url"]
    # Runners never writes the key anywhere a stock e2b call would pick it up.
    assert os.environ.get("E2B_API_KEY") == case["env"].get("E2B_API_KEY")


@pytest.mark.parametrize("case", [c for c in CASES if not c["args"]], ids=[c["name"] for c in CASES if not c["args"]])
def test_configure_then_stock_sdk(case, monkeypatch):
    """configure() with no arguments copies the resolved values into E2B_*, so the
    stock e2b SDK, which reads only E2B_*, ends up with the same key and URL - or
    configure() refuses before copying anything (a refused request, or an Anona key
    beside a different E2B_API_KEY)."""
    import anona_compute

    for k, v in case["env"].items():
        monkeypatch.setenv(k, v)
    want = case["expect"]
    if want["configure_refused"]:
        before = {k: v for k, v in os.environ.items() if k.startswith("E2B_")}
        with pytest.raises(AnonaCredentialError):
            anona_compute.configure()
        # Refused before anything was written.
        assert {k: v for k, v in os.environ.items() if k.startswith("E2B_")} == before
        return
    anona_compute.configure()
    cfg = ConnectionConfig()
    assert cfg.api_key == _expected_key(case)
    assert cfg.api_url == want["api_url"]
