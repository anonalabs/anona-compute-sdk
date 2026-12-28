"""Refuse, or warn about, settings the E2B SDK would drop without a word.

The stock SDK rebuilds ``network`` and ``lifecycle`` from the keys it knows, and its
instance methods copy only the connection options out of ``**opts``. A misspelled
``deny_out`` or ``sandbox.fork(network=...)`` therefore succeeds with the setting
missing. Where that changes who can reach the sandbox or what it can reach (the
network settings), whether it is paused or deleted (``lifecycle``, and the options of
``kill`` and ``set_timeout``), which sandboxes a listing returns (its filters), or what
a link or token grants, the call is refused before any request; anything else is
ignored with an ``AnonaSettingWarning``, once per key. A key set to ``None`` asks for nothing.
The known keys are read from the installed E2B SDK's own types and signatures, so a
setting a newer E2B adds is not refused here.
"""

from __future__ import annotations

import difflib
import functools
import inspect
import warnings
from typing import Any, Callable, Collection, Mapping, Optional

import e2b
from e2b.connection_config import ApiParams
from e2b.exceptions import InvalidArgumentException
from e2b.sandbox import sandbox_api as _types

from anona_compute._config import _caller_stacklevel

#: The options every E2B request takes.
CONNECTION_KEYS = frozenset(ApiParams.__annotations__)


class UnknownSettingError(InvalidArgumentException, TypeError):
    """A setting the call does not take. It is an ``InvalidArgumentException``, and a ``TypeError`` as
    Python raises for an unexpected keyword."""


class AnonaSettingWarning(UserWarning):
    """A setting the call does not take was ignored. Raised as a warning, once per key in a process."""


_warned: set[str] = set()


#: Settings of ``fork`` that would change the copy's network: refused, where its other unknown options warn.
_FORK_NETWORK = frozenset({"network", "allow_internet_access", "allowInternetAccess"})


def typed_keys(*names: str) -> Optional[frozenset[str]]:
    """The keys of the installed E2B SDK's ``TypedDict`` types of these names, or ``None`` if it has none of
    them: an E2B without the type cannot say which keys are known, so nothing is refused on its behalf."""
    keys: set[str] = set()
    found = False
    for name in names:
        annotations = getattr(getattr(_types, name, None), "__annotations__", None)
        if annotations is not None:
            found = True
            keys.update(annotations)
    return frozenset(keys) if found else None


def _plain(name: str) -> str:
    return name.replace("_", "").lower()


def _hint(key: str, known: Collection[str], aliases: Mapping[str, str]) -> Optional[str]:
    if key in aliases:
        return f"{key}: {aliases[key]}"
    match = next((k for k in sorted(known) if _plain(k) == _plain(key)), None)
    match = match or next(iter(difflib.get_close_matches(key, sorted(known), 1, 0.75)), None)
    return f"{key}: did you mean {match}?" if match else None


def refuse(where: str, unknown: Collection[str], known: Collection[str], aliases: Mapping[str, str] = {}) -> None:
    """Raise ``UnknownSettingError`` naming ``unknown``, if there is any."""
    if not unknown:
        return
    names = sorted(str(k) for k in unknown)
    hints = [_hint(k, known, aliases) for k in names]
    tail = " ".join(h for h in hints if h) if all(hints) else f"It takes {', '.join(sorted(known))}"
    raise UnknownSettingError(f"{where} does not take {', '.join(names)}; nothing was sent. {tail}")


def warn_ignored(where: str, unknown: Collection[str], known: Collection[str], aliases: Mapping[str, str] = {}) -> None:
    """Warn, once per key per process, about settings the call ignores."""
    for key in sorted(str(k) for k in unknown):
        if key in _warned:
            continue
        _warned.add(key)
        hint = _hint(key, known, aliases)
        warnings.warn(
            f"{where} does not take {key}; it is ignored." + (f" {hint}" if hint else ""),
            AnonaSettingWarning,
            stacklevel=_caller_stacklevel(),
        )


def _check(
    where: str,
    value: Any,
    known: Optional[Collection[str]],
    aliases: Mapping[str, str] = {},
    report: Callable[..., None] = refuse,
) -> Mapping[str, Any]:
    """Refuse (or ``report``) unknown keys of a settings dict. A key set to ``None`` asks for nothing and is let
    through. ``known`` is ``None`` when the installed E2B has no type to check against: then nothing is said."""
    if not isinstance(value, Mapping):
        return {}
    if known is None:
        return value
    report(where, [k for k, v in value.items() if k not in known and v is not None], known, aliases)
    return value


_CREATE_NETWORK_KEYS = frozenset(
    {"allow_out", "allow_public_traffic", "deny_out", "dns_servers", "egress_proxy", "https_ports", "mask_request_host", "rules"}
)


def _refuse_nothing_sent(where: str, value: Mapping[str, Any], sent: Collection[str]) -> None:
    """Refuse settings of which none would be sent."""
    unknown = [k for k, v in value.items() if k not in sent and v is not None]
    if unknown and not any(value.get(k) is not None for k in sent):
        raise UnknownSettingError(
            f"{where}: {', '.join(unknown)} would not be sent and nothing else is set; nothing was sent. "
            f"It takes {', '.join(sorted(sent))}"
        )


def check_network(network: Any, *, where: str = "network", known: Optional[Collection[str]] = None) -> None:
    """``network`` on create (or the given ``known`` keys, for an update), with its rules and egress proxy."""
    if known is None:
        known = typed_keys("SandboxNetworkOpts")
    aliases = {
        k: "it goes beside network, not inside it: create(allow_internet_access=...)"
        for k in ("allow_internet_access", "allowInternetAccess")
        if known is not None and "allow_internet_access" not in known
    }
    network = _check(where, network, known, aliases)
    # An E2B without the type cannot say what it sends; judge by the keys E2B 2.61 sends, so settings that
    # would all be dropped are not turned into a sandbox with the default network.
    _refuse_nothing_sent(where, network, known if known is not None else _CREATE_NETWORK_KEYS)
    rules = network.get("rules")
    if isinstance(rules, Mapping):
        for host, entries in rules.items():
            for i, rule in enumerate(entries if isinstance(entries, (list, tuple)) else []):
                at = f"{where}.rules[{host!r}][{i}]"
                rule = _check(at, rule, typed_keys("SandboxNetworkRule"))
                _check(f"{at}.transform", rule.get("transform"), typed_keys("SandboxNetworkTransform"))
    proxy = _check(f"{where}.egress_proxy", network.get("egress_proxy"), typed_keys("SandboxEgressProxyOpts"))
    # "enabled" is let through: E2B refuses it itself, saying what to pass instead.
    tls = typed_keys("SandboxEgressProxyTLSOpts")
    _check(f"{where}.egress_proxy.tls", proxy.get("tls"), None if tls is None else tls | {"enabled"})


#: What E2B 2.61 sends of ``lifecycle`` and of an ``on_timeout`` object.
_LIFECYCLE_KEYS = frozenset({"on_timeout", "auto_resume"})
_ON_TIMEOUT_KEYS = frozenset({"action", "mode", "keep_memory"})


def check_lifecycle(lifecycle: Any) -> None:
    """``lifecycle`` on create: a dropped key can leave a sandbox to be deleted at its deadline, not paused."""
    known = typed_keys("SandboxLifecycle")
    lifecycle = _check("lifecycle", lifecycle, known)
    _refuse_nothing_sent("lifecycle", lifecycle, known if known is not None else _LIFECYCLE_KEYS)
    known = typed_keys("SandboxOnTimeoutPause", "SandboxOnTimeoutKill")
    on_timeout = _check("lifecycle.on_timeout", lifecycle.get("on_timeout"), known)
    _refuse_nothing_sent("lifecycle.on_timeout", on_timeout, known if known is not None else _ON_TIMEOUT_KEYS)


#: Calls that delete a sandbox or set when it ends, and what to say when one is given an option it does not take.
_ENDING_TIPS = {
    "kill": "kill() deletes the sandbox; to keep its state call create_snapshot() first, or pause()",
    "set_timeout": 'set_timeout() only moves the deadline; what happens then is create(lifecycle={"on_timeout": ...})',
}


def _connection_typo(key: str) -> bool:
    """Whether ``key`` is a near miss of an option that only changes how the request is made."""
    options = CONNECTION_KEYS | {"logger"}
    return _plain(key) in map(_plain, options) or bool(difflib.get_close_matches(key, options, 1, 0.8))


def _parameters(function: Any) -> Mapping[str, inspect.Parameter]:
    return inspect.signature(getattr(function, "method", function)).parameters


def _named(parameters: Mapping[str, inspect.Parameter]) -> set[str]:
    variadic = (inspect.Parameter.VAR_POSITIONAL, inspect.Parameter.VAR_KEYWORD)
    return {n for n, p in parameters.items() if p.kind not in variadic and n not in ("self", "cls")}


def _drop_unknown(where: str, kwargs: dict[str, Any], known: Collection[str], aliases: Mapping[str, str] = {}) -> dict[str, Any]:
    """``kwargs`` without the keywords the call has no use for, warning about those that are set."""
    warn_ignored(where, [k for k, v in kwargs.items() if k not in known and v is not None], known, aliases)
    return {k: v for k, v in kwargs.items() if k in known}


def refuses_unknown(aliases: Mapping[str, str] = {}, *, also: Collection[str] = ()) -> Callable[[Any], Any]:
    """For our own calls that return a link or a token: a keyword the call does not take is refused, whatever
    E2B is installed, with a hint from ``aliases``. One set to ``None`` asks for nothing and is left out."""

    def wrap(function: Any) -> Any:
        known = _named(inspect.signature(function).parameters) | set(also)
        public = {k for k in known if not k.startswith("_")}

        @functools.wraps(function)
        def checked(*args: Any, **kwargs: Any) -> Any:
            unknown = [k for k, v in kwargs.items() if k not in known and v is not None]
            refuse(f"{function.__qualname__}()", unknown, public, aliases)
            return function(*args, **{k: v for k, v in kwargs.items() if k in known})

        return checked

    return wrap


#: Spellings of a link or token lifetime we do not take.
TTL_ALIASES = dict.fromkeys(("ttlSeconds", "ttl_seconds"), "did you mean ttl?")


#: The filters of a listing: they go in ``query``. Dropped from anywhere else, the listing is every sandbox.
_QUERY_FILTERS = (typed_keys("SandboxQuery") or frozenset()) | {"metadata", "state", "started_after", "template"}


def _refuse_filters(where: str, kwargs: Mapping[str, Any], known: Collection[str], tip: str) -> None:
    """Refuse a query filter passed as a keyword the call does not take; ``tip`` may name it as ``{0}``."""
    filters = {_plain(f): f for f in _QUERY_FILTERS}
    dropped = [k for k, v in kwargs.items() if k not in known and v is not None and _plain(k) in filters]
    refuse(where, dropped, known, {k: tip.format(filters[_plain(k)]) for k in dropped})


_SNAPSHOT_TIP = "snapshots cannot be filtered by it"


class _Guarded:
    """An instance method that warns about, and drops, a keyword it has no use for; ``fork`` refuses a network
    setting, ``list_snapshots`` a query filter, and ``kill`` and ``set_timeout`` anything but a misspelled
    connection option. Called on the class, it is left as it is: the class forms raise ``TypeError`` for one already."""

    def __init__(self, name: str, inner: Any, known: frozenset[str]):
        self.name, self.inner, self.known = name, inner, known

    def __get__(self, obj: Any, objtype: Any = None) -> Any:
        bound = self.inner.__get__(obj, objtype)

        @functools.wraps(bound)
        def guarded(*args: Any, **kwargs: Any) -> Any:
            # Class.method(instance, ...) is an instance call too.
            if obj is not None or (args and objtype is not None and isinstance(args[0], objtype)):
                where = f"{self.name}()"
                if self.name == "fork":
                    network = [k for k in _FORK_NETWORK - self.known if kwargs.get(k) is not None]
                    set_by_source = dict.fromkeys(network, "a fork has the settings of the sandbox it copies")
                    refuse(where, network, self.known, set_by_source)
                if self.name == "list_snapshots":
                    _refuse_filters(where, kwargs, self.known, _SNAPSHOT_TIP)
                if self.name == "connect":
                    # A dropped timeout leaves the sandbox the default deadline, so it can be deleted early.
                    late = [k for k, v in kwargs.items()
                            if k not in self.known and v is not None and difflib.get_close_matches(k, ["timeout"], 1, 0.75)]
                    refuse(where, late, self.known)
                if self.name in _ENDING_TIPS:
                    lost = [k for k, v in kwargs.items()
                            if k not in self.known and v is not None and not _connection_typo(k)]
                    refuse(where, lost, self.known, dict.fromkeys(lost, _ENDING_TIPS[self.name]))
                kwargs = _drop_unknown(where, kwargs, self.known)
            return bound(*args, **kwargs)

        return guarded


def guard_instance_methods(cls: type) -> type:
    """Guard every public method of ``cls``, wrapped or inherited, that takes ``**opts`` of connection options."""
    for name in dir(cls):
        if name.startswith("_"):
            continue
        attr = inspect.getattr_static(cls, name)
        if isinstance(attr, (classmethod, staticmethod)):
            continue
        if not (inspect.isfunction(attr) or hasattr(attr, "method")):
            continue
        known: set[str] = set()
        takes_options = False
        # An override may forward **kwargs, so the names come from every definition.
        for klass in cls.__mro__:
            if name not in vars(klass):
                continue
            definition = vars(klass)[name]
            if not (inspect.isfunction(definition) or hasattr(definition, "method")):
                continue
            parameters = _parameters(definition)
            known |= _named(parameters)
            takes_options |= any(
                p.kind is inspect.Parameter.VAR_KEYWORD and "ApiParams" in str(p.annotation)
                for p in parameters.values()
            )
        if takes_options:
            setattr(cls, name, _Guarded(name, attr, frozenset(known) | CONNECTION_KEYS | {"logger"}))
    return cls


class SettingsGuardMixin(e2b.Sandbox):
    """Checks ``network`` and ``lifecycle`` on create, and the options of ``list`` and ``list_snapshots``."""

    @classmethod
    def _create(cls, *args: Any, **kwargs: Any):  # type: ignore[override]
        check_network(kwargs.get("network"))
        check_lifecycle(kwargs.get("lifecycle"))
        return super()._create(*args, **kwargs)

    @classmethod
    def list(cls, *args: Any, **kwargs: Any):  # type: ignore[override]
        known = _named(inspect.signature(e2b.Sandbox.list).parameters) | CONNECTION_KEYS | {"logger"}
        _refuse_filters("list()", kwargs, known, "pass it in query: query=SandboxQuery({0}=...)")
        kwargs = _drop_unknown("list()", kwargs, known)
        return super().list(*args, **kwargs)

    @classmethod
    def _cls_list_snapshots(cls, *args: Any, **kwargs: Any):  # type: ignore[override]
        known = _named(inspect.signature(e2b.Sandbox._cls_list_snapshots).parameters) | CONNECTION_KEYS | {"logger"}
        _refuse_filters("list_snapshots()", kwargs, known, _SNAPSHOT_TIP)
        kwargs = _drop_unknown("list_snapshots()", kwargs, known)
        return super()._cls_list_snapshots(*args, **kwargs)
