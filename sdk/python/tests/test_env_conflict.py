"""The once-per-setting warning when two variables for one setting disagree."""

import os
import warnings

import pytest

import anona_compute
from anona_compute import AnonaConfigWarning
from anona_compute import _config
from anona_compute._config import apply_env

KEY_A = "ac_" + "aa" * 20
KEY_B = "ac_" + "bb" * 20
KEY_C = "e2b_" + "cc" * 20
MEMORY_KEY = "anona_mem_" + "dd" * 20


def _resolve(**opts):
    with warnings.catch_warnings(record=True) as caught:
        warnings.simplefilter("always")
        anona_compute.Sandbox._resolve_api_params(**opts)
    return [w for w in caught if issubclass(w.category, AnonaConfigWarning)]


def test_different_values_warn_once_naming_variables_not_values(monkeypatch):
    monkeypatch.setenv("E2B_API_KEY", KEY_A)
    monkeypatch.setenv("ANONA_COMPUTE_API_KEY", KEY_B)
    caught = _resolve()
    assert len(caught) == 1
    msg = str(caught[0].message)
    assert msg == (
        "anona-compute: ANONA_COMPUTE_API_KEY and E2B_API_KEY are both set with different values; "
        "using ANONA_COMPUTE_API_KEY. Set only one of them."
    )
    assert KEY_A not in msg and KEY_B not in msg
    assert caught[0].filename == __file__  # points at the caller, not the SDK
    assert _resolve() == []  # once per process, even under an "always" filter


def test_each_setting_warns_on_its_own(monkeypatch):
    monkeypatch.setenv("ANONA_DOMAIN", "a.test")
    monkeypatch.setenv("ANONA_COMPUTE_DOMAIN", "b.test")
    monkeypatch.setenv("ANONA_API_URL", "https://api.a.test")
    monkeypatch.setenv("ANONA_COMPUTE_API_URL", "https://api.b.test")
    msgs = sorted(str(w.message) for w in _resolve())
    assert len(msgs) == 2
    assert "ANONA_COMPUTE_API_URL and ANONA_API_URL are both set" in msgs[0]
    assert "using ANONA_COMPUTE_API_URL." in msgs[0]
    assert "ANONA_COMPUTE_DOMAIN and ANONA_DOMAIN are both set" in msgs[1] and "using ANONA_COMPUTE_DOMAIN." in msgs[1]
    assert all("a.test" not in m and "b.test" not in m for m in msgs)


def test_equal_values_do_not_warn(monkeypatch):
    for name in ("E2B_API_KEY", "ANONA_API_KEY", "ANONA_COMPUTE_API_KEY"):
        monkeypatch.setenv(name, KEY_A)
    monkeypatch.setenv("ANONA_DOMAIN", "a.test")
    monkeypatch.setenv("ANONA_COMPUTE_DOMAIN", "a.test")
    assert _resolve() == []


def test_a_memory_key_does_not_count(monkeypatch):
    monkeypatch.setenv("ANONA_API_KEY", MEMORY_KEY)
    monkeypatch.setenv("ANONA_COMPUTE_API_KEY", KEY_B)
    assert _resolve() == []
    monkeypatch.setenv("ANONA_API_KEY", KEY_A)  # a compute key there does count
    assert len(_resolve()) == 1


def test_an_explicit_argument_suppresses_its_setting(monkeypatch):
    monkeypatch.setenv("ANONA_API_KEY", KEY_A)
    monkeypatch.setenv("ANONA_COMPUTE_API_KEY", KEY_B)
    monkeypatch.setenv("ANONA_DOMAIN", "a.test")
    monkeypatch.setenv("ANONA_COMPUTE_DOMAIN", "b.test")
    assert _resolve(api_key=KEY_C, domain="c.test") == []
    # Only for that call: a call without the argument still warns.
    assert len(_resolve()) == 2


def test_configure_argument_suppresses_its_setting(monkeypatch):
    monkeypatch.setenv("ANONA_API_KEY", KEY_A)
    monkeypatch.setenv("ANONA_COMPUTE_API_KEY", KEY_B)
    monkeypatch.setenv("ANONA_DOMAIN", "a.test")
    monkeypatch.setenv("ANONA_COMPUTE_DOMAIN", "b.test")
    with warnings.catch_warnings(record=True) as caught:
        warnings.simplefilter("always")
        anona_compute.configure(api_key=KEY_C)
        anona_compute.Sandbox._resolve_api_params()
    msgs = [str(w.message) for w in caught if issubclass(w.category, AnonaConfigWarning)]
    # The key was passed, so only the domain, which was not, is warned about.
    assert len(msgs) == 1 and "ANONA_COMPUTE_DOMAIN and ANONA_DOMAIN" in msgs[0]


def test_three_way_conflict_names_all_set_variables(monkeypatch):
    monkeypatch.setenv("E2B_API_KEY", KEY_C)
    monkeypatch.setenv("ANONA_API_KEY", KEY_A)
    monkeypatch.setenv("ANONA_COMPUTE_API_KEY", KEY_B)
    caught = _resolve()
    msg = str(caught[0].message)
    assert msg.startswith(
        "anona-compute: ANONA_COMPUTE_API_KEY, ANONA_API_KEY and E2B_API_KEY are all set with different values; "
        "using ANONA_COMPUTE_API_KEY."
    )
    assert not any(k in msg for k in (KEY_A, KEY_B, KEY_C))


def test_apply_env_refuses_to_replace_a_different_e2b_api_key():
    """Since the 0.6.0 review: copying would replace the user's own E2B_API_KEY for the
    whole process (child processes too), so configure()/apply_env refuse instead."""
    env = {"E2B_API_KEY": KEY_C, "ANONA_API_KEY": KEY_A, "ANONA_COMPUTE_API_KEY": KEY_B}
    before = dict(env)
    with pytest.raises(anona_compute.AnonaCredentialError) as e:
        apply_env(env)
    msg = str(e.value)
    assert msg.startswith(
        "anona-compute: ANONA_COMPUTE_API_KEY, ANONA_API_KEY and E2B_API_KEY are all set with different values."
    )
    assert "unset ANONA_COMPUTE_API_KEY and ANONA_API_KEY to use E2B_API_KEY" in msg
    assert not any(k in msg for k in (KEY_A, KEY_B, KEY_C))
    assert env == before


def test_apply_env_names_the_winner_before_copying():
    env = {"ANONA_API_KEY": KEY_A, "ANONA_COMPUTE_API_KEY": KEY_B}
    with pytest.warns(AnonaConfigWarning, match="using ANONA_COMPUTE_API_KEY"):
        apply_env(env)
    assert env["E2B_API_KEY"] == KEY_B


def _caught(fn):
    with warnings.catch_warnings(record=True) as caught:
        warnings.simplefilter("always")
        fn()
    return [str(w.message) for w in caught if issubclass(w.category, AnonaConfigWarning)]


def test_runners_arguments_suppress_their_settings(monkeypatch):
    from anona_compute.runners import Runners

    monkeypatch.setenv("ANONA_API_KEY", KEY_A)
    monkeypatch.setenv("ANONA_COMPUTE_API_KEY", KEY_B)
    monkeypatch.setenv("ANONA_API_URL", "https://api.a.test")
    monkeypatch.setenv("ANONA_COMPUTE_API_URL", "https://api.b.test")
    config = None

    def build():
        nonlocal config
        config = Runners(api_key=KEY_C, api_url="https://api.c.test")._config

    assert _caught(build) == []
    assert config.api_key == KEY_C
    # Nothing is copied into os.environ: a stock e2b call must not inherit an Anona key.
    assert "E2B_API_KEY" not in set(os.environ), "Runners wrote E2B_API_KEY"
    # Without the arguments, both settings are reported.
    assert len(_caught(lambda: Runners()._config)) == 2


def test_empty_string_arguments_do_not_suppress(monkeypatch):
    from anona_compute.runners import Runners

    monkeypatch.setenv("E2B_API_KEY", KEY_A)
    monkeypatch.setenv("ANONA_COMPUTE_API_KEY", KEY_B)
    assert len(_resolve(api_key="")) == 1  # E2B falls back to the variable for ""
    _config._settled.clear()
    assert len(_caught(lambda: Runners(api_key="")._config)) == 1
    # configure(api_key="") empties E2B_API_KEY, so the conflict left is between the other two.
    monkeypatch.setenv("ANONA_API_KEY", KEY_C)
    _config._settled.clear()
    assert len(_caught(lambda: anona_compute.configure(api_key=""))) == 1


def test_empty_string_variables_do_not_count(monkeypatch):
    monkeypatch.setenv("E2B_API_KEY", "")
    monkeypatch.setenv("ANONA_API_KEY", "")
    monkeypatch.setenv("ANONA_COMPUTE_API_KEY", KEY_B)
    monkeypatch.setenv("E2B_DOMAIN", "")
    monkeypatch.setenv("ANONA_COMPUTE_DOMAIN", "b.test")
    assert _resolve() == []


def test_the_sdks_own_copy_in_an_e2b_variable_is_not_a_conflict(monkeypatch):
    monkeypatch.setenv("ANONA_API_KEY", KEY_A)
    assert _caught(anona_compute.configure) == []
    assert os.environ["E2B_API_KEY"] == KEY_A
    monkeypatch.setenv("ANONA_API_KEY", KEY_B)  # rotated after the copy
    assert _resolve() == []  # E2B_API_KEY holds the SDK's stale copy, not the user's value
    anona_compute.configure()
    assert os.environ["E2B_API_KEY"] == KEY_B  # and the copy follows the rotation


def test_a_value_the_user_set_over_the_copy_counts(monkeypatch):
    monkeypatch.setenv("ANONA_API_KEY", KEY_A)
    anona_compute.configure()
    monkeypatch.setenv("E2B_API_KEY", KEY_C)  # the user's own value now
    msgs = [str(w.message) for w in _resolve()]
    assert msgs == [
        "anona-compute: ANONA_API_KEY and E2B_API_KEY are both set with different values; "
        "using ANONA_API_KEY. Set only one of them."
    ]


def test_an_error_filter_leaves_env_complete_and_raises_once_per_setting(monkeypatch):
    # Design: a setting counts as warned once its warning is emitted, raised or not.
    # So each conflicting setting raises exactly once, on the call that first sees it.
    monkeypatch.setenv("ANONA_API_KEY", KEY_A)
    monkeypatch.setenv("ANONA_COMPUTE_API_KEY", KEY_B)
    monkeypatch.setenv("ANONA_DOMAIN", "a.test")
    monkeypatch.setenv("ANONA_COMPUTE_DOMAIN", "b.test")
    with warnings.catch_warnings():
        warnings.simplefilter("error", AnonaConfigWarning)
        with pytest.raises(AnonaConfigWarning, match="ANONA_COMPUTE_API_KEY and ANONA_API_KEY are both set") as e:
            anona_compute.configure(debug=True)
        assert "using ANONA_COMPUTE_API_KEY." in str(e.value)  # names the variables as they were before copying
        assert os.environ["E2B_API_KEY"] == KEY_B
        assert os.environ["E2B_DOMAIN"] == "b.test"
        assert os.environ["E2B_DEBUG"] == "true"
        # The domain was never emitted, so it is still pending; the key is not.
        with pytest.raises(AnonaConfigWarning, match="ANONA_COMPUTE_DOMAIN and ANONA_DOMAIN") as e:
            anona_compute.configure()
        assert "using ANONA_COMPUTE_DOMAIN." in str(e.value)  # E2B_DOMAIN holds the SDK's copy
        anona_compute.configure()  # nothing left to report


# Every pair and the triple, for each setting, listed in reading order: the first is used.
_SETTINGS = {
    "api_key": (("ANONA_COMPUTE_API_KEY", KEY_C), ("ANONA_API_KEY", KEY_B), ("E2B_API_KEY", KEY_A)),
    "domain": (("ANONA_COMPUTE_DOMAIN", "c.test"), ("ANONA_DOMAIN", "b.test"), ("E2B_DOMAIN", "a.test")),
    "api_url": (
        ("ANONA_COMPUTE_API_URL", "https://api.c.test"),
        ("ANONA_API_URL", "https://api.b.test"),
        ("E2B_API_URL", "https://api.a.test"),
    ),
}
_COMBOS = [(0, 1), (0, 2), (1, 2), (0, 1, 2)]
_E2B = {"api_key": "E2B_API_KEY", "domain": "E2B_DOMAIN", "api_url": "E2B_API_URL"}


@pytest.mark.parametrize("setting", list(_SETTINGS))
@pytest.mark.parametrize("combo", _COMBOS)
def test_warning_names_the_anona_variable_used(setting, combo):
    pairs = [_SETTINGS[setting][i] for i in combo]
    env = dict(pairs)
    names = [n for n, _ in pairs]
    if setting == "api_key" and "E2B_API_KEY" in names:
        # A different E2B_API_KEY beside an Anona key: apply_env refuses to replace it.
        with pytest.raises(anona_compute.AnonaCredentialError):
            apply_env(env)
        assert env == dict(pairs)
        return
    with warnings.catch_warnings(record=True) as caught:
        warnings.simplefilter("always")
        apply_env(env)
    msgs = [str(w.message) for w in caught if issubclass(w.category, AnonaConfigWarning)]
    assert len(msgs) == 1
    listed = (
        f"{names[0]} and {names[1]} are both set"
        if len(names) == 2
        else f"{names[0]}, {names[1]} and {names[2]} are all set"
    )
    assert msgs[0] == f"anona-compute: {listed} with different values; using {names[0]}. Set only one of them."
    assert "0.6.0" not in msgs[0]
    assert not any(v in msgs[0] for _, v in pairs)
    assert env[_E2B[setting]] == pairs[0][1]  # the stock SDK reads the winner
