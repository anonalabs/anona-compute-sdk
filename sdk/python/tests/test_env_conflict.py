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
        "anona-compute: E2B_API_KEY and ANONA_COMPUTE_API_KEY are both set with different values; "
        "using E2B_API_KEY. From 0.6.0 ANONA_COMPUTE_API_KEY will be used. Set only one of them."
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
    assert "ANONA_API_URL and ANONA_COMPUTE_API_URL are both set" in msgs[0] and "using ANONA_API_URL." in msgs[0]
    assert "ANONA_DOMAIN and ANONA_COMPUTE_DOMAIN are both set" in msgs[1] and "using ANONA_DOMAIN." in msgs[1]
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
    assert len(msgs) == 1 and "ANONA_DOMAIN and ANONA_COMPUTE_DOMAIN" in msgs[0]


def test_three_way_conflict_names_all_set_variables(monkeypatch):
    monkeypatch.setenv("ANONA_API_KEY", KEY_A)
    monkeypatch.setenv("ANONA_COMPUTE_API_KEY", KEY_B)
    env = {"E2B_API_KEY": KEY_C, "ANONA_API_KEY": KEY_A, "ANONA_COMPUTE_API_KEY": KEY_B}
    with pytest.warns(AnonaConfigWarning) as caught:
        apply_env(env)
    msg = str(caught[0].message)
    assert msg.startswith(
        "anona-compute: E2B_API_KEY, ANONA_API_KEY and ANONA_COMPUTE_API_KEY are all set with different values; "
        "using E2B_API_KEY. From 0.6.0 ANONA_COMPUTE_API_KEY will be used."
    )
    assert not any(k in msg for k in (KEY_A, KEY_B, KEY_C))
    assert env["E2B_API_KEY"] == KEY_C


def test_apply_env_names_the_winner_before_copying():
    env = {"ANONA_API_KEY": KEY_A, "ANONA_COMPUTE_API_KEY": KEY_B}
    with pytest.warns(AnonaConfigWarning, match="using ANONA_API_KEY"):
        apply_env(env)
    assert env["E2B_API_KEY"] == KEY_A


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


def test_a_copied_value_is_named_as_the_sdks_copy(monkeypatch):
    monkeypatch.setenv("ANONA_API_KEY", KEY_A)
    assert _caught(anona_compute.configure) == []
    assert os.environ["E2B_API_KEY"] == KEY_A
    monkeypatch.setenv("ANONA_API_KEY", KEY_B)  # rotated after the copy
    msgs = [str(w.message) for w in _resolve()]
    assert msgs == [
        "anona-compute: E2B_API_KEY and ANONA_API_KEY are both set with different values; "
        "using E2B_API_KEY (copied from ANONA_API_KEY earlier in this process). "
        "From 0.6.0 ANONA_API_KEY will be used. Set only one of them."
    ]
    assert KEY_A not in msgs[0] and KEY_B not in msgs[0]


def test_a_value_the_user_set_over_the_copy_is_named_plainly(monkeypatch):
    monkeypatch.setenv("ANONA_API_KEY", KEY_A)
    anona_compute.configure()
    monkeypatch.setenv("E2B_API_KEY", KEY_C)  # the user's own value now
    msgs = [str(w.message) for w in _resolve()]
    assert len(msgs) == 1 and "using E2B_API_KEY." in msgs[0] and "copied" not in msgs[0]


def test_an_error_filter_leaves_env_complete_and_raises_once_per_setting(monkeypatch):
    # Design: a setting counts as warned once its warning is emitted, raised or not.
    # So each conflicting setting raises exactly once, on the call that first sees it.
    monkeypatch.setenv("ANONA_API_KEY", KEY_A)
    monkeypatch.setenv("ANONA_COMPUTE_API_KEY", KEY_B)
    monkeypatch.setenv("ANONA_DOMAIN", "a.test")
    monkeypatch.setenv("ANONA_COMPUTE_DOMAIN", "b.test")
    with warnings.catch_warnings():
        warnings.simplefilter("error", AnonaConfigWarning)
        with pytest.raises(AnonaConfigWarning, match="ANONA_API_KEY and ANONA_COMPUTE_API_KEY are both set") as e:
            anona_compute.configure(debug=True)
        assert "using ANONA_API_KEY." in str(e.value)  # names the variables as they were before copying
        assert os.environ["E2B_API_KEY"] == KEY_A
        assert os.environ["E2B_DOMAIN"] == "a.test"
        assert os.environ["E2B_DEBUG"] == "true"
        # The domain was never emitted, so it is still pending; the key is not.
        with pytest.raises(AnonaConfigWarning, match="ANONA_DOMAIN and ANONA_COMPUTE_DOMAIN") as e:
            anona_compute.configure()
        assert "using E2B_DOMAIN (copied from ANONA_DOMAIN earlier in this process)" in str(e.value)
        anona_compute.configure()  # nothing left to report


# Every pair and the triple, for each setting: the name used today and the one 0.6.0 will use.
_SETTINGS = {
    "api_key": (("E2B_API_KEY", KEY_A), ("ANONA_API_KEY", KEY_B), ("ANONA_COMPUTE_API_KEY", KEY_C)),
    "domain": (("E2B_DOMAIN", "a.test"), ("ANONA_DOMAIN", "b.test"), ("ANONA_COMPUTE_DOMAIN", "c.test")),
    "api_url": (
        ("E2B_API_URL", "https://api.a.test"),
        ("ANONA_API_URL", "https://api.b.test"),
        ("ANONA_COMPUTE_API_URL", "https://api.c.test"),
    ),
}
_COMBOS = [(0, 1), (0, 2), (1, 2), (0, 1, 2)]


@pytest.mark.parametrize("setting", list(_SETTINGS))
@pytest.mark.parametrize("combo", _COMBOS)
def test_warning_names_todays_variable_and_the_one_0_6_0_will_use(setting, combo):
    pairs = [_SETTINGS[setting][i] for i in combo]
    env = dict(pairs)
    names = [n for n, _ in pairs]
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
    assert msgs[0] == (
        f"anona-compute: {listed} with different values; using {names[0]}. "
        f"From 0.6.0 {names[-1]} will be used. Set only one of them."
    )
    assert not any(v in msgs[0] for _, v in pairs)
