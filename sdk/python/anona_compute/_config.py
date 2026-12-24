"""Environment mapping between Anona settings and the variables the E2B SDK reads.

The E2B Python SDK 2.61.0 reads these variables in ``e2b/connection_config.py``:
``E2B_API_KEY``, ``E2B_DOMAIN``, ``E2B_API_URL`` (deprecated), ``E2B_SANDBOX_URL``
(deprecated), ``E2B_DEBUG`` and ``E2B_HTTP_VERSION``. Only the first four that
matter for pointing the SDK at Anona are mapped here; no new E2B variables are
invented.
"""

from __future__ import annotations

import os
import sys
import threading
import warnings
from typing import TYPE_CHECKING, Any, Collection, Mapping, MutableMapping, Optional
from urllib.parse import urlsplit

from e2b.exceptions import AuthenticationException

if TYPE_CHECKING:
    from anona_compute._capacity import OnCapacityWait

DEFAULT_DOMAIN = "compute.anonalabs.com"
"""Domain customers set as ``E2B_DOMAIN``. The SDK derives ``https://api.<domain>``."""

DEFAULT_API_URL = f"https://api.{DEFAULT_DOMAIN}"
"""Public API endpoint. Only used directly by the Anona extras."""

# Anona variable -> the E2B variable it is copied to, in the order they are read:
# the anona-compute CLI's ANONA_COMPUTE_* first, then ANONA_*, and E2B_* only when
# neither Anona name is set (since 0.6.0; before, E2B_* came first), as in the CLI.
ENV_MAP: Mapping[str, str] = {
    "ANONA_COMPUTE_API_KEY": "E2B_API_KEY",
    "ANONA_COMPUTE_DOMAIN": "E2B_DOMAIN",
    "ANONA_COMPUTE_API_URL": "E2B_API_URL",
    "ANONA_API_KEY": "E2B_API_KEY",
    "ANONA_DOMAIN": "E2B_DOMAIN",
    "ANONA_API_URL": "E2B_API_URL",
}


COMPUTE_KEY_PREFIXES = ("ac_", "e2b_")
"""Prefixes of an Anona Compute API key (``ac_``, legacy ``e2b_``)."""


def compute_key(value: Optional[str]) -> Optional[str]:
    """``value`` if it is an Anona Compute key, else ``None``.

    ``ANONA_API_KEY`` is shared with Anona Memory, whose key must never be
    sent to the compute API. The ``anona-compute`` CLI applies the same rule.
    """
    if value and value.startswith(COMPUTE_KEY_PREFIXES):
        return value
    return None


class AnonaConfigWarning(UserWarning):
    """Two environment variables for the same setting hold different values."""


# Setting -> the variables that can supply it, in the order they are read: the
# first one set wins. An argument (or a value given to configure()) beats all of
# them. sdk/testdata/settings-precedence.json holds the cases both SDKs are tested on.
ENV_SOURCES: Mapping[str, tuple[str, ...]] = {
    "api_key": ("ANONA_COMPUTE_API_KEY", "ANONA_API_KEY", "E2B_API_KEY"),
    "domain": ("ANONA_COMPUTE_DOMAIN", "ANONA_DOMAIN", "E2B_DOMAIN"),
    "api_url": ("ANONA_COMPUTE_API_URL", "ANONA_API_URL", "E2B_API_URL"),
}

# Setting -> the E2B variable the stock SDK reads it from.
E2B_NAMES: Mapping[str, str] = {setting: names[-1] for setting, names in ENV_SOURCES.items()}

# Settings already warned about in this process, or set by configure(), whose
# argument makes the variables irrelevant. Keeps the warning to once per setting
# even under an "always" warnings filter. Guarded by _lock.
_settled: set[str] = set()

# E2B variable -> (the variable it was copied from, the value copied), for each
# copy apply_env made into os.environ. Lets a later warning say that the E2B
# name holds the SDK's own copy rather than something the user set. The value is
# kept only to compare against; it is never printed. Guarded by _lock.
_copied: dict[str, tuple[str, str]] = {}

# E2B variable -> the value configure() wrote there from one of its arguments.
# Such a value was chosen in code, so the credential guard treats it as an
# argument rather than as an E2B_* variable the user exported. Guarded by _lock.
_configured: dict[str, str] = {}

_lock = threading.Lock()

_INTERNAL_MODULES = ("anona_compute", "e2b", "e2b_desktop")


def _caller_stacklevel() -> int:
    """``stacklevel`` that points a warning at the first frame outside this SDK and e2b."""
    level, frame = 2, sys._getframe(2)
    while frame is not None and frame.f_globals.get("__name__", "").split(".")[0] in _INTERNAL_MODULES:
        frame = frame.f_back
        level += 1
    return level


def _conflicts(env: Mapping[str, str], explicit: Collection[str]) -> list[tuple[str, str]]:
    """``(setting, message)`` for each setting whose variables disagree, not yet warned about."""
    with _lock:
        settled = set(_settled)
        copied = dict(_copied) if env is os.environ else {}
        configured = dict(_configured)
    out = []
    for setting, names in ENV_SOURCES.items():
        if setting in settled or setting in explicit:
            continue
        found = {}
        for name in names:
            value = env.get(name)
            if name == "ANONA_API_KEY":
                value = compute_key(value)
            if not value:
                continue
            # An E2B variable still holding this SDK's copy, or configure()'s value,
            # is not something the user set beside the Anona one.
            src, copy = copied.get(name, (None, None))
            if (src is not None and copy == value) or (env is os.environ and configured.get(name) == value):
                continue
            found[name] = value
        if len(set(found.values())) < 2:
            continue
        set_names = list(found)
        if len(set_names) == 2:
            listed = f"{set_names[0]} and {set_names[1]} are both set"
        else:
            listed = f"{', '.join(set_names[:-1])} and {set_names[-1]} are all set"
        out.append(
            (
                setting,
                f"anona-compute: {listed} with different values; using {set_names[0]}. Set only one of them.",
            )
        )
    return out


def _emit(pending: list[tuple[str, str]]) -> None:
    """Warn for each ``(setting, message)``, marking the setting warned as it goes."""
    for setting, message in pending:
        with _lock:
            if setting in _settled:
                continue
            _settled.add(setting)
        warnings.warn(message, AnonaConfigWarning, stacklevel=_caller_stacklevel())


def _explicit(**args: Any) -> list[str]:
    """The settings among ``args`` that were passed. An empty string falls back to
    the environment in E2B, so it does not count."""
    return [k for k, v in args.items() if v]


def domain_api_url(explicit: Mapping[str, Any], environ: Optional[Mapping[str, str]] = None) -> Optional[str]:
    """``https://api.<domain>`` when ``explicit`` passes a domain but no API URL.

    E2B reads ``E2B_API_URL`` before it derives the URL from the domain, so
    without this an API URL in the environment (``E2B_API_URL``, ``ANONA_API_URL``
    or ``ANONA_COMPUTE_API_URL``) would beat a ``domain=`` passed as an argument.
    ``None`` in debug mode, where E2B uses its local URL.
    """
    domain = explicit.get("domain")
    if not domain or explicit.get("api_url"):
        return None
    debug = explicit.get("debug")
    if debug is None:
        env = os.environ if environ is None else environ
        debug = env.get("E2B_DEBUG", "false").lower() == "true"
    if debug:
        return None
    return f"https://api.{domain}"


def warn_env_conflicts(environ: Optional[Mapping[str, str]] = None, explicit: Collection[str] = ()) -> None:
    """Warn once per setting when its variables are set to different values.

    ``explicit`` names settings passed as arguments, whose variables are then
    irrelevant. Values are compared, never printed: they include API keys.
    """
    _emit(_conflicts(os.environ if environ is None else environ, explicit))


def apply_env(environ: Optional[MutableMapping[str, str]] = None, explicit: Collection[str] = ()) -> None:
    """Write each setting's value to its ``E2B_*`` name and default ``E2B_DOMAIN``.

    The value is the one configure() was given, else the first set of
    ``ANONA_COMPUTE_*``, ``ANONA_*`` and ``E2B_*``, so an Anona variable
    overwrites a different ``E2B_*`` one (since 0.6.0). ``ANONA_API_KEY`` counts
    only when it holds a compute key. Warns once (``AnonaConfigWarning``) when a
    setting's variables disagree, unless the setting is in ``explicit``. The
    warning names the variables as they were before copying, and is emitted after
    the copies, so an error filter that turns it into an exception still leaves
    the environment complete.
    """
    env = os.environ if environ is None else environ
    pending = _conflicts(env, explicit)
    for setting, dst in E2B_NAMES.items():
        value, src = resolve_setting(setting, {}, env)
        if value is None or src is None or env.get(dst) == value:
            continue
        env[dst] = value
        if env is os.environ and src.startswith("ANONA_"):
            with _lock:
                _copied[dst] = (src, value)
    if not env.get("E2B_DOMAIN"):
        env["E2B_DOMAIN"] = DEFAULT_DOMAIN
    _emit(pending)


def configure(
    api_key: Optional[str] = None,
    *,
    domain: Optional[str] = None,
    api_url: Optional[str] = None,
    debug: Optional[bool] = None,
    wait_for_capacity: Optional[float] = None,
    on_capacity_wait: Optional["OnCapacityWait"] = None,
) -> None:
    """Point the stock E2B SDK (and the Anona extras) at Anona Compute.

    Explicit arguments overwrite the matching ``E2B_*`` variables in this
    process. A ``domain`` without an ``api_url`` also sets ``E2B_API_URL`` to
    ``https://api.<domain>``, so an API URL in the environment cannot override
    it. Missing values fall back to ``ANONA_*`` variables, then to the
    defaults (``E2B_DOMAIN=compute.anonalabs.com``).

    ``wait_for_capacity`` (seconds, ``0`` to turn it off) and
    ``on_capacity_wait`` set the default capacity wait of
    ``anona_compute.Sandbox.create`` and ``connect`` in this process; a value
    passed to the call wins. Without them the wait is
    ``ANONA_COMPUTE_CAPACITY_WAIT`` or 600 seconds.
    """
    if wait_for_capacity is not None or on_capacity_wait is not None:
        from anona_compute._capacity import set_defaults

        set_defaults(wait_for_capacity, on_capacity_wait)
    # An argument decides its setting, so the variables it overrides are not a conflict.
    # An empty string is not an argument: E2B reads the variable instead.
    # A domain without an API URL decides the URL too (https://api.<domain>), so an
    # API URL left in the environment does not override it.
    derived = domain_api_url({"domain": domain, "api_url": api_url, "debug": debug})
    with _lock:
        _settled.update(_explicit(api_key=api_key, domain=domain, api_url=api_url or derived))
    written = {}
    if api_key is not None:
        written["E2B_API_KEY"] = api_key
    if domain is not None:
        written["E2B_DOMAIN"] = domain
    if api_url is not None:
        written["E2B_API_URL"] = api_url
    elif derived:
        written["E2B_API_URL"] = derived
    if debug is not None:
        written["E2B_DEBUG"] = "true" if debug else "false"
    for name, value in written.items():
        os.environ[name] = value
        with _lock:
            _configured[name] = value
    # configure() hands the key to the stock E2B SDK through E2B_API_KEY, so the
    # guard runs here as well as before each request of this package. It cannot
    # cover what happens later: an E2B_* host variable set after this call is
    # read by the stock SDK alone, with the key already copied.
    guard_credentials()
    apply_env()


# --- Credential guard -------------------------------------------------------
#
# An Anona-named key (ANONA_API_KEY holding a compute key, or
# ANONA_COMPUTE_API_KEY) is never sent to a host that only an E2B_* variable
# chose: E2B_DOMAIN, E2B_API_URL, E2B_SANDBOX_URL or E2B_DEBUG may point at another
# provider, which would then receive the Anona key. The anona-compute CLI
# refuses the same way. A key passed in code, E2B_API_KEY, and a host from an
# argument or an ANONA_* variable are all left alone.

ANONA_HOSTS = ("compute.anonalabs.com", "api.compute.anonalabs.com")
"""Hosts an Anona-named key may reach through an ``E2B_*`` variable (over https, default port)."""

# E2B_DEBUG chooses a host too: in debug mode E2B sends API calls to http://localhost:3000.
_E2B_HOST_VARS = ("E2B_DOMAIN", "E2B_API_URL", "E2B_SANDBOX_URL", "E2B_DEBUG")


class AnonaCredentialError(AuthenticationException):
    """An Anona API key would have gone to a host that only an ``E2B_*`` variable chose.

    Raised before any request is made. A subclass of e2b's
    ``AuthenticationException``.
    """


def _origin(url: str) -> tuple[str, Optional[str]]:
    """``(normalised scheme://host[:port], host for display)`` of ``url``.

    Lowercased, with whitespace, trailing slashes and the host's trailing dot
    removed and the scheme's default port dropped. Userinfo is kept in the
    first form, so a URL that carries any never equals a plain host.
    """
    raw = url.strip().rstrip("/").strip()
    try:
        parts = urlsplit(raw)
        port = parts.port
    except ValueError:
        return raw.lower(), None
    host = (parts.hostname or "").rstrip(".")
    scheme = parts.scheme.lower()
    if port is not None and (scheme, port) in (("https", 443), ("http", 80)):
        port = None
    hostport = host + (f":{port}" if port is not None else "")
    userinfo = parts.netloc.rpartition("@")[0]
    norm = f"{scheme}://" + (f"{userinfo.lower()}@" if "@" in parts.netloc else "") + hostport
    return norm, (hostport or None)


def _is_anona(url: str) -> bool:
    return _origin(url)[0] in {f"https://{h}" for h in ANONA_HOSTS}


def _source(name: str, env: Mapping[str, str]) -> Optional[str]:
    """Who set ``env[name]``: ``"code"`` (configure()), the ``ANONA_*`` name
    apply_env copied it from, or ``name`` itself (the user). ``None`` if unset."""
    value = env.get(name)
    if not value:
        return None
    if env is os.environ:
        with _lock:
            if _configured.get(name) == value:
                return "code"
            src, copy = _copied.get(name, (None, None))
        if src is not None and copy == value:
            return src
    return name


def resolve_setting(
    setting: str, explicit: Optional[Mapping[str, Any]] = None, environ: Optional[Mapping[str, str]] = None
) -> tuple[Optional[str], Optional[str]]:
    """``(value, source)`` of ``setting`` (``api_key``, ``domain`` or ``api_url``) as
    given, without deriving anything: ``"argument"``, ``"code"`` (configure()), the
    variable it comes from, or ``(None, None)``.

    Order: the argument, configure()'s value, then ``ENV_SOURCES`` (``ANONA_COMPUTE_*``,
    ``ANONA_*``, ``E2B_*``). ``ANONA_API_KEY`` counts only with a compute key. An
    ``E2B_*`` variable that holds apply_env's copy reports the variable it was copied from.
    """
    explicit = explicit or {}
    if explicit.get(setting):
        return explicit[setting], "argument"
    env = os.environ if environ is None else environ
    e2b = E2B_NAMES[setting]
    if _source(e2b, env) == "code":
        return env[e2b], "code"
    for name in ENV_SOURCES[setting]:
        value = env.get(name)
        if name == "ANONA_API_KEY":
            value = compute_key(value)
        if value:
            return value, (_source(name, env) if name == e2b else name)
    return None, None


def _anona_key_name(explicit: Mapping[str, Any], env: Mapping[str, str]) -> Optional[str]:
    """The Anona variable the request's key comes from, or ``None`` when the
    key was passed in code, comes from ``E2B_API_KEY``, or there is none."""
    _, source = resolve_setting("api_key", explicit, env)
    return source if source is not None and source.startswith("ANONA_") else None


def _resolve_api_url(explicit: Mapping[str, Any], env: Mapping[str, str], hidden: Collection[str]) -> tuple[str, str]:
    """``(API URL, what decided it)`` as this SDK and E2B resolve it, with the
    variables in ``hidden`` treated as unset."""

    def get(name: str) -> Optional[str]:
        return None if name in hidden else (env.get(name) or None)

    def first(setting: str) -> tuple[Optional[str], str]:
        e2b = E2B_NAMES[setting]
        if e2b not in hidden and _source(e2b, env) == "code":
            return env[e2b], "code"
        for name in ENV_SOURCES[setting]:
            if get(name):
                return get(name), (_source(name, env) or name) if name == e2b else name
        return None, ""

    if explicit.get("api_url"):
        return explicit["api_url"], "argument"
    debug = explicit.get("debug")
    if debug is None:
        debug = (get("E2B_DEBUG") or "false").lower() == "true"
    if explicit.get("domain") and not debug:
        return f"https://api.{explicit['domain']}", "argument"
    url, by = first("api_url")
    if url:
        return url, by
    if debug:
        return "http://localhost:3000", "E2B_DEBUG"
    if explicit.get("domain"):
        return f"https://api.{explicit['domain']}", "argument"
    domain, by = first("domain")
    if domain:
        return f"https://api.{domain.strip()}", by
    return DEFAULT_API_URL, "default"


def resolve_api_url(explicit: Optional[Mapping[str, Any]] = None, environ: Optional[Mapping[str, str]] = None) -> tuple[str, str]:
    """``(API URL, what decided it)`` for a request: ``"argument"``, ``"code"``,
    the variable, ``"E2B_DEBUG"`` or ``"default"``. Resolves; sends nothing."""
    return _resolve_api_url(explicit or {}, os.environ if environ is None else environ, ())


def credential_refusal(
    explicit: Optional[Mapping[str, Any]] = None, environ: Optional[Mapping[str, str]] = None
) -> Optional[str]:
    """The refusal message when the request would send an Anona key to a host
    only an ``E2B_*`` variable chose, else ``None``. Resolves; sends nothing."""
    explicit = explicit or {}
    env = os.environ if environ is None else environ
    key_name = _anona_key_name(explicit, env)
    if key_name is None:
        return None
    # The E2B_* host variables the user set (not configure()'s or apply_env's copies).
    user_vars = [n for n in _E2B_HOST_VARS if _source(n, env) == n]
    full, decided_by = _resolve_api_url(explicit, env, ())
    hidden, _ = _resolve_api_url(explicit, env, user_vars)
    if decided_by in user_vars and _origin(full)[0] != _origin(hidden)[0] and not _is_anona(full):
        return _refusal(decided_by, _origin(full)[1], key_name)
    if not explicit.get("sandbox_url") and "E2B_SANDBOX_URL" in user_vars:
        sandbox_url = env["E2B_SANDBOX_URL"]
        if not _is_anona(sandbox_url):
            return _refusal("E2B_SANDBOX_URL", _origin(sandbox_url)[1], key_name)
    return None


def _refusal(var: str, host: Optional[str], key_name: str) -> str:
    where = f"points at {host}" if host else "is set"
    return (
        f"anona-compute: {var} {where}, which may be another provider's host; refusing to send "
        f"{key_name} there. Use E2B_API_KEY (and unset {key_name}) for that host, unset {var}, "
        "or use ANONA_COMPUTE_DOMAIN to point at another Anona Compute host."
    )


def guard_credentials(explicit: Optional[Mapping[str, Any]] = None) -> None:
    """Raise ``AnonaCredentialError`` if the request would send an Anona key to
    a host only an ``E2B_*`` variable chose. Called before any request."""
    message = credential_refusal(explicit)
    if message is not None:
        raise AnonaCredentialError(message)
