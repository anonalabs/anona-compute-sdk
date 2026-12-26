"""An Anona key is never sent to a host that only an E2B_* variable chose.

The "other provider" is a local listener (``KeyRecorder``): an E2B_API_URL
points straight at it (``http://127.0.0.1:<port>``), and an E2B_DOMAIN of
``e2b.invalid`` reaches it as the ``HTTPS_PROXY``, which sees the ``CONNECT``
without anything resolving the name. No real host is contacted. Keys are
compared, never printed.
"""

import os

import pytest
from e2b import Sandbox as StockSandbox
from e2b.exceptions import AuthenticationException

import anona_compute
from anona_compute import AnonaCredentialError
from anona_compute._config import credential_refusal
from anona_compute.runners import Runners
from key_recorder import KeyRecorder

KEY = "ac_" + "5a" * 20
MEMORY_KEY = "anona_mem_" + "dd" * 20
ANONA_KEY_VARS = ("ANONA_API_KEY", "ANONA_COMPUTE_API_KEY")


@pytest.fixture
def other_host(monkeypatch):
    for name in ("HTTP_PROXY", "http_proxy", "HTTPS_PROXY", "https_proxy", "ALL_PROXY", "all_proxy",
                 "NO_PROXY", "no_proxy"):
        monkeypatch.delenv(name, raising=False)
    with KeyRecorder(KEY) as rec:
        monkeypatch.setenv("HTTPS_PROXY", rec.url)  # https://api.<domain> arrives here as CONNECT
        yield rec


def _host_env(var, rec):
    """Point ``var`` at the listener, as another provider's host."""
    if var == "E2B_DOMAIN":
        return "e2b.invalid"  # https://api.e2b.invalid, seen by the proxy
    return rec.url  # http://127.0.0.1:<port>


def _shown(var, rec):
    return "api.e2b.invalid" if var == "E2B_DOMAIN" else f"127.0.0.1:{rec.port}"


def _attempt(fn):
    """Run ``fn``; return the AnonaCredentialError it raised, or None after any other outcome."""
    try:
        fn()
    except AnonaCredentialError as e:
        return e
    except Exception:  # the listener is not an API; any other failure is fine here
        return None
    return None


# e2b caches its transport across calls, so the proxy is passed on each call
# rather than left to HTTPS_PROXY, which only the first transport would read.
# Runners and configure take no proxy; Runners' httpx reads HTTPS_PROXY per call.
OPS = {
    "create": lambda p: anona_compute.Sandbox.create(wait_for_capacity=0, proxy=p),
    "connect": lambda p: anona_compute.Sandbox.connect("sbx-1", wait_for_capacity=0, proxy=p),
    "list": lambda p: anona_compute.Sandbox.list(proxy=p).next_items(),
    "kill": lambda p: anona_compute.Sandbox.kill("sbx-1", proxy=p),
    "runners.list_jobs": lambda p: Runners().list_jobs(),
    "runners.list_installations": lambda p: Runners().list_installations(),
    "configure": lambda p: anona_compute.configure(),
}


# --- refused: nothing is sent -------------------------------------------------


@pytest.mark.parametrize("key_var", ANONA_KEY_VARS)
@pytest.mark.parametrize("host_var", ["E2B_DOMAIN", "E2B_API_URL"])
@pytest.mark.parametrize("op", list(OPS))
def test_an_anona_key_is_not_sent_to_a_host_only_e2b_chose(monkeypatch, other_host, key_var, host_var, op):
    monkeypatch.setenv(key_var, KEY)
    monkeypatch.setenv(host_var, _host_env(host_var, other_host))
    err = _attempt(lambda: OPS[op](other_host.url))
    assert err is not None, f"{op}: no refusal"
    msg = str(err)
    assert f"{host_var} points at {_shown(host_var, other_host)}," in msg
    assert f"refusing to send {key_var} there" in msg
    assert KEY not in msg
    assert other_host.arrivals == 0
    assert isinstance(err, AnonaCredentialError)


def test_the_desktop_sandbox_refuses_too(monkeypatch, other_host):
    pytest.importorskip("e2b_desktop")
    desktop = pytest.importorskip("anona_compute.desktop")
    monkeypatch.setenv("ANONA_API_KEY", KEY)
    monkeypatch.setenv("E2B_API_URL", _host_env("E2B_API_URL", other_host))
    assert _attempt(lambda: desktop.Sandbox.create(wait_for_capacity=0, proxy=other_host.url)) is not None
    assert other_host.arrivals == 0


@pytest.mark.parametrize("key_var", ANONA_KEY_VARS)
def test_a_sandbox_url_only_e2b_chose_is_refused(monkeypatch, other_host, key_var):
    monkeypatch.setenv(key_var, KEY)
    monkeypatch.setenv("E2B_SANDBOX_URL", _host_env("E2B_API_URL", other_host))
    err = _attempt(lambda: OPS["create"](other_host.url))
    assert err is not None and f"E2B_SANDBOX_URL points at 127.0.0.1:{other_host.port}," in str(err)
    assert other_host.arrivals == 0


def test_the_message(monkeypatch):
    monkeypatch.setenv("ANONA_API_KEY", KEY)
    monkeypatch.setenv("E2B_DOMAIN", "e2b.invalid")
    with pytest.raises(AnonaCredentialError) as e:
        anona_compute.Sandbox._resolve_api_params()
    assert str(e.value) == (
        "anona-compute: E2B_DOMAIN points at api.e2b.invalid, which may be another provider's host; "
        "refusing to send ANONA_API_KEY there. To use that host, put its key in E2B_API_KEY and unset ANONA_API_KEY. "
        "To stay on Anona Compute, unset E2B_DOMAIN, or set ANONA_COMPUTE_DOMAIN to your Anona Compute domain."
    )


def test_a_key_configure_copied_is_still_an_anona_key(monkeypatch, other_host):
    monkeypatch.setenv("ANONA_API_KEY", KEY)
    anona_compute.configure()  # copies the key into E2B_API_KEY
    assert os.environ["E2B_API_KEY"] == KEY
    monkeypatch.setenv("E2B_API_URL", _host_env("E2B_API_URL", other_host))
    err = _attempt(lambda: OPS["create"](other_host.url))
    assert err is not None and "refusing to send ANONA_API_KEY" in str(err)
    assert other_host.arrivals == 0


def test_configure_refuses_before_copying_the_key(monkeypatch):
    monkeypatch.setenv("ANONA_COMPUTE_API_KEY", KEY)
    monkeypatch.setenv("E2B_DOMAIN", "e2b.invalid")
    with pytest.raises(AnonaCredentialError):
        anona_compute.configure()
    # The stock e2b SDK, which reads E2B_API_KEY, was not handed the key.
    assert "E2B_API_KEY" not in os.environ


# --- allowed: the request goes out ----------------------------------------------


def test_e2b_api_key_goes_to_the_e2b_host(monkeypatch, other_host):
    monkeypatch.setenv("E2B_API_KEY", KEY)
    monkeypatch.setenv("E2B_API_URL", _host_env("E2B_API_URL", other_host))
    assert _attempt(lambda: OPS["create"](other_host.url)) is None
    assert other_host.key_matched and all(other_host.key_matched)


def test_e2b_api_key_with_e2b_domain_is_not_refused(monkeypatch, other_host):
    monkeypatch.setenv("E2B_API_KEY", KEY)
    monkeypatch.setenv("E2B_DOMAIN", _host_env("E2B_DOMAIN", other_host))
    assert _attempt(lambda: OPS["create"](other_host.url)) is None
    assert other_host.connects == ["api.e2b.invalid:443"] * len(other_host.connects) and other_host.connects


@pytest.mark.parametrize("host_var", ["E2B_DOMAIN", "E2B_API_URL"])
def test_an_anona_key_beside_e2b_api_key_is_used_and_refused(monkeypatch, other_host, host_var):
    """Since 0.6.0 ANONA_API_KEY beats E2B_API_KEY, so a setup that kept both for
    two providers now resolves to the Anona key - and is refused, not sent."""
    monkeypatch.setenv("E2B_API_KEY", "e2b_" + "22" * 20)
    monkeypatch.setenv("ANONA_API_KEY", KEY)
    monkeypatch.setenv(host_var, _host_env(host_var, other_host))
    err = _attempt(lambda: OPS["create"](other_host.url))
    assert err is not None and host_var in str(err) and "ANONA_API_KEY" in str(err)
    assert not any(other_host.key_matched) and not other_host.connects


@pytest.mark.parametrize("host_var", ["E2B_DOMAIN", "E2B_API_URL"])
def test_a_key_passed_in_code_goes_anywhere(monkeypatch, other_host, host_var):
    monkeypatch.setenv("ANONA_API_KEY", "ac_" + "11" * 20)
    monkeypatch.setenv(host_var, _host_env(host_var, other_host))
    assert _attempt(lambda: anona_compute.Sandbox.create(api_key=KEY, wait_for_capacity=0, proxy=other_host.url)) is None
    if host_var == "E2B_API_URL":
        assert other_host.key_matched and all(other_host.key_matched)
    else:
        assert other_host.connects and set(other_host.connects) == {"api.e2b.invalid:443"}


def test_a_key_passed_to_configure_goes_anywhere(monkeypatch, other_host):
    monkeypatch.setenv("E2B_API_URL", _host_env("E2B_API_URL", other_host))
    anona_compute.configure(api_key=KEY)
    assert _attempt(lambda: OPS["create"](other_host.url)) is None
    assert other_host.key_matched and all(other_host.key_matched)


@pytest.mark.parametrize("key_var", ANONA_KEY_VARS)
def test_an_anona_key_goes_to_an_anona_variable_host(monkeypatch, other_host, key_var):
    monkeypatch.setenv(key_var, KEY)
    monkeypatch.setenv("ANONA_API_URL", other_host.url)
    assert _attempt(lambda: OPS["create"](other_host.url)) is None
    assert other_host.key_matched and all(other_host.key_matched)


def test_an_anona_key_goes_to_an_anona_domain(monkeypatch, other_host):
    monkeypatch.setenv("ANONA_API_KEY", KEY)
    monkeypatch.setenv("ANONA_DOMAIN", "anona.invalid")
    monkeypatch.setenv("E2B_SANDBOX_URL", "")
    assert _attempt(lambda: OPS["create"](other_host.url)) is None
    assert other_host.connects and set(other_host.connects) == {"api.anona.invalid:443"}


def test_an_explicit_domain_beats_e2b_domain(monkeypatch, other_host):
    monkeypatch.setenv("ANONA_API_KEY", KEY)
    monkeypatch.setenv("E2B_DOMAIN", "elsewhere.invalid")
    assert _attempt(lambda: anona_compute.Sandbox.create(domain="anona.invalid", wait_for_capacity=0, proxy=other_host.url)) is None
    assert other_host.connects and set(other_host.connects) == {"api.anona.invalid:443"}


def test_runners_api_url_argument_is_allowed(monkeypatch, other_host):
    monkeypatch.setenv("ANONA_API_KEY", KEY)
    monkeypatch.setenv("E2B_DOMAIN", "elsewhere.invalid")
    assert _attempt(lambda: Runners(api_url=other_host.url).list_jobs()) is None
    assert other_host.key_matched and all(other_host.key_matched)


def test_e2b_and_anona_naming_the_same_host_is_not_refused(monkeypatch, other_host):
    monkeypatch.setenv("ANONA_API_KEY", KEY)
    monkeypatch.setenv("ANONA_API_URL", other_host.url)
    monkeypatch.setenv("E2B_API_URL", " HTTP://127.0.0.1:%d// " % other_host.port)  # same host, other spelling
    monkeypatch.setenv("ANONA_DOMAIN", "anona.invalid")
    monkeypatch.setenv("E2B_DOMAIN", "ANONA.invalid.")
    assert credential_refusal() is None


def test_a_memory_key_in_anona_api_key_is_not_an_anona_compute_key(monkeypatch):
    monkeypatch.setenv("ANONA_API_KEY", MEMORY_KEY)
    monkeypatch.setenv("E2B_DOMAIN", "e2b.invalid")
    assert credential_refusal() is None  # never sent anywhere: the prefix filter drops it


# --- resolve only: the real Anona host is never contacted ------------------------


def _refusal(**env):
    return credential_refusal(environ={"ANONA_API_KEY": KEY, **env})


@pytest.mark.parametrize(
    "var,value",
    [
        ("E2B_DOMAIN", "compute.anonalabs.com"),
        ("E2B_DOMAIN", "Compute.AnonaLabs.COM"),
        ("E2B_DOMAIN", "compute.anonalabs.com."),
        ("E2B_DOMAIN", "  compute.anonalabs.com \n"),
        ("E2B_API_URL", "https://api.compute.anonalabs.com"),
        ("E2B_API_URL", "https://api.compute.anonalabs.com/"),
        ("E2B_API_URL", "HTTPS://API.Compute.AnonaLabs.com.//"),
        ("E2B_API_URL", "https://api.compute.anonalabs.com:443"),
        ("E2B_API_URL", " https://api.compute.anonalabs.com "),
        ("E2B_API_URL", "https://compute.anonalabs.com"),
    ],
)
def test_the_anona_host_is_allowed_after_normalisation(var, value):
    assert _refusal(**{var: value}) is None


def test_the_anona_host_is_allowed_through_the_sandbox_class(monkeypatch):
    monkeypatch.setenv("ANONA_COMPUTE_API_KEY", KEY)
    monkeypatch.setenv("E2B_DOMAIN", "compute.anonalabs.com")
    anona_compute.Sandbox._resolve_api_params()  # resolves; sends nothing


@pytest.mark.parametrize(
    "var,value",
    [
        ("E2B_DOMAIN", "e2b.invalid"),
        ("E2B_DOMAIN", "compute.anonalabs.com.e2b.invalid"),
        ("E2B_DOMAIN", "e2b.invalid/compute.anonalabs.com"),
        ("E2B_DOMAIN", "compute.anonalabs.com@e2b.invalid"),
        ("E2B_DOMAIN", "compute.anonalabs.com:8443"),
        ("E2B_DOMAIN", "api.compute.anonalabs.com"),  # -> api.api.compute.anonalabs.com
        ("E2B_DOMAIN", "xcompute.anonalabs.com"),
        ("E2B_API_URL", "https://api.compute.anonalabs.com.e2b.invalid"),
        ("E2B_API_URL", "https://api.compute.anonalabs.com@e2b.invalid"),
        ("E2B_API_URL", "https://user:pw@api.compute.anonalabs.com"),
        ("E2B_API_URL", "https://api.compute.anonalabs.com:8443"),
        ("E2B_API_URL", "http://api.compute.anonalabs.com"),
        ("E2B_API_URL", "https://e2b.invalid/api.compute.anonalabs.com"),
        ("E2B_API_URL", "https://api.compute.anonalabs.com:notaport"),
        ("E2B_SANDBOX_URL", "https://sandbox.e2b.invalid"),
    ],
)
def test_suffix_userinfo_and_port_tricks_are_refused(var, value):
    msg = _refusal(**{var: value})
    assert msg is not None and msg.startswith(f"anona-compute: {var} ")
    assert "pw" not in msg and "user" not in msg  # userinfo never echoed


@pytest.mark.parametrize("key_var", ANONA_KEY_VARS)
def test_both_anona_key_names_are_guarded(key_var):
    msg = credential_refusal(environ={key_var: KEY, "E2B_API_URL": "https://api.e2b.invalid"})
    assert msg is not None and f"refusing to send {key_var} there" in msg


def test_an_anona_variable_host_is_allowed_even_beside_e2b_variables():
    assert _refusal(ANONA_DOMAIN="anona.invalid", E2B_SANDBOX_URL="") is None
    assert _refusal(ANONA_API_URL="https://api.anona.invalid", E2B_DOMAIN="e2b.invalid") is None
    assert _refusal(E2B_DOMAIN="X.invalid.", ANONA_DOMAIN="x.invalid") is None


def test_arguments_are_allowed_beside_e2b_variables():
    env = {"ANONA_API_KEY": KEY, "E2B_DOMAIN": "e2b.invalid", "E2B_SANDBOX_URL": "https://s.e2b.invalid"}
    assert credential_refusal({"api_key": KEY}, env) is None
    env.pop("E2B_SANDBOX_URL")
    assert credential_refusal({"domain": "anona.invalid"}, env) is None
    assert credential_refusal({"api_url": "https://api.anona.invalid"}, env) is None


# --- Runners leaves os.environ alone ---------------------------------------------


def test_runners_does_not_hand_the_key_to_a_later_stock_e2b_call(monkeypatch, other_host):
    """Runners(api_url=...) is allowed; it must not leave the Anona key in E2B_API_KEY, where a
    stock e2b.Sandbox would read it and send it to the host E2B_API_URL names."""
    monkeypatch.setenv("ANONA_API_KEY", KEY)
    with KeyRecorder(KEY) as anona_host:
        monkeypatch.setenv("E2B_API_URL", other_host.url)  # another provider, for the stock SDK
        assert _attempt(lambda: Runners(api_url=anona_host.url).list_jobs()) is None
        assert anona_host.key_matched and all(anona_host.key_matched)
    written = "E2B_API_KEY" in os.environ  # never compare or print the value itself
    err = None
    try:
        StockSandbox.create()
    except Exception as e:  # noqa: BLE001
        err = e
    assert other_host.arrivals == 0, f"stock e2b sent a request there; key matched: {other_host.key_matched}"
    assert not written, "Runners wrote E2B_API_KEY"
    assert isinstance(err, AuthenticationException)  # no key: refused locally, nothing sent


def test_runners_without_arguments_does_not_write_os_environ(monkeypatch, other_host):
    monkeypatch.setenv("ANONA_COMPUTE_API_KEY", KEY)
    monkeypatch.setenv("ANONA_API_URL", other_host.url)
    before = {k: v for k, v in os.environ.items() if k.startswith("E2B_")}
    assert _attempt(lambda: Runners().list_jobs()) is None
    assert other_host.key_matched and all(other_host.key_matched)
    after = {k: v for k, v in os.environ.items() if k.startswith("E2B_")}
    assert sorted(after) == sorted(before) and after == before, f"E2B_* names now set: {sorted(after)}"


# --- E2B_DEBUG chooses a host too (http://localhost:3000) -------------------------


@pytest.mark.parametrize("key_var", ANONA_KEY_VARS)
def test_e2b_debug_is_refused_with_an_anona_key(monkeypatch, key_var):
    monkeypatch.setenv(key_var, KEY)
    monkeypatch.setenv("E2B_DEBUG", "true")
    with pytest.raises(AnonaCredentialError) as e:
        anona_compute.Sandbox._resolve_api_params()  # resolves; sends nothing
    assert str(e.value).startswith(
        f"anona-compute: E2B_DEBUG points at localhost:3000, which may be another provider's host; "
        f"refusing to send {key_var} there."
    )
    with pytest.raises(AnonaCredentialError):
        Runners()._config
    # Beside a domain argument too: debug mode ignores the domain for the API URL.
    with pytest.raises(AnonaCredentialError):
        anona_compute.Sandbox._resolve_api_params(domain="anona.invalid")


def test_e2b_debug_is_allowed_when_not_an_anona_key_or_not_on(monkeypatch):
    monkeypatch.setenv("E2B_DEBUG", "TRUE")
    monkeypatch.setenv("E2B_API_KEY", KEY)
    assert credential_refusal() is None  # E2B_API_KEY goes anywhere
    monkeypatch.delenv("E2B_API_KEY")
    monkeypatch.setenv("ANONA_API_KEY", KEY)
    assert credential_refusal({"api_key": KEY}) is None  # a key in code
    assert credential_refusal({"debug": True}) is None  # debug as an argument
    assert credential_refusal({"api_url": "http://127.0.0.1:9"}) is None  # an API URL argument wins
    monkeypatch.setenv("E2B_DEBUG", "false")
    assert credential_refusal() is None


def test_configure_debug_is_an_argument(monkeypatch):
    monkeypatch.setenv("ANONA_API_KEY", KEY)
    anona_compute.configure(debug=True)
    assert credential_refusal() is None


# --- the advice in a refusal really resolves it --------------------------------------


@pytest.mark.parametrize(
    "var,value,fix",
    [
        ("E2B_DOMAIN", "e2b.invalid", {"ANONA_COMPUTE_DOMAIN": "compute.anonalabs.com"}),
        ("E2B_API_URL", "https://api.e2b.invalid", {"ANONA_COMPUTE_API_URL": "https://api.compute.anonalabs.com"}),
        ("E2B_DEBUG", "true", {"ANONA_COMPUTE_API_URL": "https://api.compute.anonalabs.com"}),
    ],
)
def test_the_stay_on_anona_advice_resolves_the_refusal(var, value, fix):
    env = {"ANONA_API_KEY": KEY, var: value}
    msg = credential_refusal(environ=env)
    assert msg is not None
    (name,) = fix
    assert f"set {name} to your Anona Compute" in msg
    # The ANONA_COMPUTE_DOMAIN advice for an API URL variable would not help: say so by testing it.
    if var != "E2B_DOMAIN":
        assert "ANONA_COMPUTE_DOMAIN" not in msg
        assert credential_refusal(environ={**env, "ANONA_COMPUTE_DOMAIN": "compute.anonalabs.com"}) is not None
    assert credential_refusal(environ={**env, **fix}) is None
    assert credential_refusal(environ={k: v for k, v in env.items() if k != var}) is None


def test_the_sandbox_url_advice_is_only_to_unset_it():
    env = {"ANONA_API_KEY": KEY, "E2B_SANDBOX_URL": "https://sbx.e2b.invalid"}
    msg = credential_refusal(environ=env)
    assert msg is not None and msg.endswith("To stay on Anona Compute, unset E2B_SANDBOX_URL.")
    assert credential_refusal(environ={"ANONA_API_KEY": KEY}) is None


def test_the_use_that_host_advice_names_every_anona_key():
    """Unsetting only ANONA_COMPUTE_API_KEY would promote ANONA_API_KEY, refused again."""
    env = {"ANONA_COMPUTE_API_KEY": KEY, "ANONA_API_KEY": "ac_" + "77" * 20, "E2B_API_URL": "https://api.e2b.invalid"}
    msg = credential_refusal(environ=env)
    assert "refusing to send ANONA_COMPUTE_API_KEY there" in msg
    assert "put its key in E2B_API_KEY and unset ANONA_COMPUTE_API_KEY and ANONA_API_KEY." in msg
    assert credential_refusal(environ={**env, "ANONA_COMPUTE_API_KEY": ""}) is not None  # half the advice
    following = {"E2B_API_KEY": "e2b_" + "88" * 20, "E2B_API_URL": "https://api.e2b.invalid"}
    assert credential_refusal(environ=following) is None


# --- the mirror: an E2B key is not sent to an Anona host while E2B_* points elsewhere ---

E2B_KEY = "e2b_" + "3c" * 20


@pytest.mark.parametrize(
    "anona,e2b",
    [
        ({"ANONA_DOMAIN": "anona.invalid"}, {"E2B_DOMAIN": "e2b.invalid"}),
        ({"ANONA_DOMAIN": "compute.anonalabs.com"}, {"E2B_DOMAIN": "e2b.invalid"}),
        ({"ANONA_API_URL": "https://api.anona.invalid"}, {"E2B_API_URL": "https://api.e2b.invalid"}),
        ({"ANONA_COMPUTE_API_URL": "https://api.compute.anonalabs.com"}, {"E2B_DOMAIN": "e2b.invalid"}),
        ({"ANONA_DOMAIN": "anona.invalid"}, {"E2B_SANDBOX_URL": "https://sbx.e2b.invalid"}),
    ],
)
def test_an_e2b_key_is_not_sent_to_an_anona_host_while_e2b_points_elsewhere(monkeypatch, anona, e2b):
    monkeypatch.setenv("E2B_API_KEY", E2B_KEY)
    for k, v in {**anona, **e2b}.items():
        monkeypatch.setenv(k, v)
    (var,) = e2b
    (decider,) = anona
    msg = credential_refusal()
    assert msg is not None and msg.startswith(f"anona-compute: {var} ")
    assert "E2B_API_KEY looks like that provider's key" in msg and f"that {decider} chose" in msg
    assert E2B_KEY not in msg
    with pytest.raises(AnonaCredentialError):
        anona_compute.Sandbox._resolve_api_params()
    with pytest.raises(AnonaCredentialError):
        Runners()._config  # noqa: B018
    before = {k: v for k, v in os.environ.items() if k.startswith("E2B_")}
    with pytest.raises(AnonaCredentialError):
        anona_compute.configure()
    assert {k: v for k, v in os.environ.items() if k.startswith("E2B_")} == before


def test_the_mirror_refusal_sends_nothing(monkeypatch, other_host):
    monkeypatch.setenv("E2B_API_KEY", KEY)
    monkeypatch.setenv("ANONA_API_URL", other_host.url)  # the "Anona" host, a listener here
    monkeypatch.setenv("E2B_DOMAIN", "e2b.invalid")
    err = _attempt(lambda: OPS["create"](other_host.url))
    assert err is not None and "E2B_DOMAIN points at api.e2b.invalid" in str(err)
    assert other_host.arrivals == 0


@pytest.mark.parametrize(
    "env",
    [
        {"ANONA_DOMAIN": "anona.invalid"},  # E2B_API_KEY with an Anona host: a normal setup
        {"ANONA_DOMAIN": "anona.invalid", "E2B_DOMAIN": "compute.anonalabs.com"},  # E2B_* names Anona
        {"ANONA_DOMAIN": "anona.invalid", "E2B_DOMAIN": "ANONA.invalid."},  # the same host
        {"ANONA_API_URL": "https://api.anona.invalid", "E2B_API_URL": "https://API.anona.invalid:443/"},
        {"ANONA_DOMAIN": "anona.invalid", "E2B_SANDBOX_URL": "https://compute.anonalabs.com/"},
        {"ANONA_DOMAIN": "anona.invalid", "E2B_DOMAIN": "   "},  # blank counts as unset
        {"E2B_DOMAIN": "e2b.invalid"},  # no Anona host at all
    ],
)
def test_an_e2b_key_beside_an_anona_host_is_allowed(env):
    assert credential_refusal(environ={"E2B_API_KEY": E2B_KEY, **env}) is None


def test_the_mirror_does_not_cover_hosts_chosen_in_code(monkeypatch):
    env = {"E2B_API_KEY": E2B_KEY, "E2B_DOMAIN": "e2b.invalid"}
    assert credential_refusal({"domain": "anona.invalid"}, env) is None
    assert credential_refusal({"api_url": "https://api.anona.invalid"}, env) is None
    monkeypatch.setenv("E2B_API_KEY", E2B_KEY)
    monkeypatch.setenv("E2B_DOMAIN", "e2b.invalid")
    anona_compute.configure(domain="anona.invalid")  # a host chosen in code
    assert credential_refusal() is None


# --- configure() with both key families ---------------------------------------------


def test_configure_refuses_an_anona_key_beside_a_different_e2b_api_key(monkeypatch):
    monkeypatch.setenv("ANONA_API_KEY", KEY)
    monkeypatch.setenv("E2B_API_KEY", E2B_KEY)
    before = {k: v for k, v in os.environ.items() if k.startswith("E2B_")}
    with pytest.raises(AnonaCredentialError) as e:
        anona_compute.configure()
    msg = str(e.value)
    assert msg == (
        "anona-compute: ANONA_API_KEY and E2B_API_KEY are both set with different values. configure() copies "
        "one key into E2B_API_KEY for the stock E2B SDK, in this process and every child process, so it will "
        "not choose between them. Unset E2B_API_KEY to use ANONA_API_KEY, unset ANONA_API_KEY to use "
        "E2B_API_KEY, or pass api_key= to configure()."
    )
    assert KEY not in msg and E2B_KEY not in msg
    assert {k: v for k, v in os.environ.items() if k.startswith("E2B_")} == before


def test_configure_allows_the_same_key_in_both(monkeypatch):
    monkeypatch.setenv("ANONA_COMPUTE_API_KEY", KEY)
    monkeypatch.setenv("E2B_API_KEY", KEY)
    anona_compute.configure()
    assert os.environ["E2B_API_KEY"] == KEY


def test_configure_allows_when_the_winning_key_matches(monkeypatch):
    # ANONA_COMPUTE_API_KEY wins and equals E2B_API_KEY, so nothing is replaced.
    other = "ac_" + "4d" * 20
    monkeypatch.setenv("ANONA_COMPUTE_API_KEY", KEY)
    monkeypatch.setenv("E2B_API_KEY", KEY)
    monkeypatch.setenv("ANONA_API_KEY", other)
    anona_compute.configure()
    assert os.environ["E2B_API_KEY"] == KEY


def test_configure_names_the_winning_key(monkeypatch):
    monkeypatch.setenv("ANONA_COMPUTE_API_KEY", KEY)
    monkeypatch.setenv("E2B_API_KEY", E2B_KEY)
    monkeypatch.setenv("ANONA_API_KEY", E2B_KEY)
    with pytest.raises(AnonaCredentialError) as e:
        anona_compute.configure()
    msg = str(e.value)
    assert msg.startswith("anona-compute: ANONA_COMPUTE_API_KEY and E2B_API_KEY are both set")
    assert "Unset E2B_API_KEY to use ANONA_COMPUTE_API_KEY, unset ANONA_COMPUTE_API_KEY to use E2B_API_KEY" in msg


@pytest.mark.parametrize(
    "env,expect",
    [
        ({"ANONA_API_KEY": KEY}, KEY),  # only the Anona key: copied as before
        ({"E2B_API_KEY": E2B_KEY}, E2B_KEY),  # only the E2B key: left as it is
        ({"ANONA_API_KEY": MEMORY_KEY, "E2B_API_KEY": E2B_KEY}, E2B_KEY),  # a Memory key is not a compute key
        ({"ANONA_COMPUTE_API_KEY": "   ", "E2B_API_KEY": E2B_KEY}, E2B_KEY),  # blank counts as unset
    ],
)
def test_configure_with_one_key_is_unchanged(monkeypatch, env, expect):
    for k, v in env.items():
        monkeypatch.setenv(k, v)
    anona_compute.configure()
    assert os.environ["E2B_API_KEY"] == expect


def test_configure_with_an_api_key_argument_is_not_a_mixed_setup(monkeypatch):
    monkeypatch.setenv("ANONA_API_KEY", KEY)
    monkeypatch.setenv("E2B_API_KEY", E2B_KEY)
    anona_compute.configure(api_key=KEY)
    assert os.environ["E2B_API_KEY"] == KEY
    anona_compute.configure()  # E2B_API_KEY now holds configure()'s own value
