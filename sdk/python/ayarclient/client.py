"""The ayar.v1 client: live settings, per-scope overrides, actions and stats."""

from __future__ import annotations

import asyncio
import copy
import inspect
import json
import logging
import os
import random
import re
import socket
import tempfile
import time
from datetime import timedelta
from enum import Enum
from typing import Any, Awaitable, Callable, Iterable, Mapping, Sequence, Union
from urllib.parse import urlsplit, urlunsplit

from websockets.exceptions import WebSocketException

try:  # websockets >= 13
    from websockets.asyncio.client import connect as _ws_connect

    _HEADERS_ARG = "additional_headers"
except ImportError:  # websockets 12
    from websockets.client import connect as _ws_connect  # type: ignore[no-redef]

    _HEADERS_ARG = "extra_headers"

ClientConnection = Any  # the connection object of either websockets API


def _status_of(e: Exception) -> int | None:
    """The HTTP status of a refused WebSocket handshake, if e is one."""
    resp = getattr(e, "response", None)
    if resp is not None and hasattr(resp, "status_code"):
        return int(resp.status_code)
    code = getattr(e, "status_code", None)
    return int(code) if code is not None else None

__all__ = [
    "VERSION",
    "SUBPROTOCOL",
    "State",
    "AyarError",
    "OfflineError",
    "SetError",
    "FatalError",
    "ActionRequest",
    "Client",
    "format_duration",
    "parse_duration",
]

VERSION = "python/0.1.0"
"""SDK version sent in hello."""

SUBPROTOCOL = "ayar.v1"

# Error codes after which reconnecting right away is pointless. The client
# keeps trying, but only every max_backoff seconds (as the Go SDK does), so a
# new key or a fixed schema on the server is picked up without a restart.
FATAL_CODES = frozenset({"key_revoked", "schema_invalid", "app_deleted"})

_MISSING: Any = object()

ChangeCallback = Callable[[list[str]], Union[Awaitable[Any], Any]]
ScopeChangeCallback = Callable[[str, list[str]], Union[Awaitable[Any], Any]]
ActionHandler = Callable[["ActionRequest"], Union[Awaitable[Any], Any]]


class State(str, Enum):
    """Connection state."""

    CONNECTING = "connecting"  # dialing or waiting to retry, never synced yet
    ONLINE = "online"  # connected and in sync
    OFFLINE = "offline"  # lost the connection, retrying


class AyarError(Exception):
    """Base class for ayarclient errors."""


class OfflineError(AyarError):
    """The client is not connected to the settings server."""

    def __init__(self, message: str = "ayarclient: not connected to the settings server") -> None:
        super().__init__(message)


class SetError(AyarError):
    """The server refused a set; ``errors`` maps keys to reasons."""

    def __init__(self, errors: Mapping[str, str] | None = None, message: str = "") -> None:
        self.errors: dict[str, str] = dict(errors or {})
        self.message = message
        if message:
            text = "ayarclient: " + message
        else:
            text = "ayarclient: rejected: " + "; ".join(f"{k}: {v}" for k, v in self.errors.items())
        super().__init__(text)


class FatalError(AyarError):
    """The server refused the app (bad key, revoked key, invalid schema, deleted app)."""


class _Resync(Exception):
    """A revision gap: reconnect right away and catch up."""


_DUR_RE = re.compile(r"(\d+(?:\.\d*)?|\.\d+)(ns|us|µs|μs|ms|s|m|h)")
_DUR_UNITS = {
    "ns": 1e-9,
    "us": 1e-6,
    "µs": 1e-6,
    "μs": 1e-6,
    "ms": 1e-3,
    "s": 1.0,
    "m": 60.0,
    "h": 3600.0,
}


def parse_duration(value: str) -> timedelta:
    """Parse a Go duration string such as ``"1h30m"``, ``"500ms"`` or ``"2.5s"``."""
    s = value.strip()
    sign = 1.0
    if s[:1] in "+-":
        sign = -1.0 if s[0] == "-" else 1.0
        s = s[1:]
    if s == "0":
        return timedelta(0)
    if not s:
        raise ValueError(f"invalid duration {value!r}")
    total, pos = 0.0, 0
    for m in _DUR_RE.finditer(s):
        if m.start() != pos:
            raise ValueError(f"invalid duration {value!r}")
        total += float(m.group(1)) * _DUR_UNITS[m.group(2)]
        pos = m.end()
    if pos != len(s):
        raise ValueError(f"invalid duration {value!r}")
    return timedelta(seconds=sign * total)


def format_duration(value: timedelta) -> str:
    """Format a timedelta as a Go duration string (``timedelta(seconds=90)`` -> ``"1m30s"``)."""
    us = (value.days * 86400 + value.seconds) * 1_000_000 + value.microseconds
    if us == 0:
        return "0s"
    sign = "-" if us < 0 else ""
    us = abs(us)
    if us < 1_000_000:
        return f"{sign}{us // 1000}ms" if us % 1000 == 0 else f"{sign}{us}us"
    h, rest = divmod(us, 3_600_000_000)
    m, rest = divmod(rest, 60_000_000)
    s, frac = divmod(rest, 1_000_000)
    out = sign
    if h:
        out += f"{h}h"
    if h or m:
        out += f"{m}m"
    out += f"{s}.{frac:06d}".rstrip("0").rstrip(".") + "s"
    return out


def _ws_url(raw: str) -> str:
    u = urlsplit(raw)
    if not u.netloc:
        raise ValueError(f"ayarclient: bad URL {raw!r}")
    scheme = {"http": "ws", "https": "wss", "ws": "ws", "wss": "wss"}.get(u.scheme)
    if scheme is None:
        raise ValueError("ayarclient: URL scheme must be ws, wss, http or https")
    path = u.path if u.path not in ("", "/") else "/v1/ws"
    return urlunsplit((scheme, u.netloc, path, u.query, u.fragment))


def _canon(v: Any) -> str:
    return json.dumps(v, sort_keys=True, separators=(",", ":"), ensure_ascii=False)


def _same(a: Any, b: Any) -> bool:
    if a is _MISSING or b is _MISSING:
        return a is b
    return _canon(a) == _canon(b)


def _to_wire(v: Any) -> Any:
    """Turn a Python value into something json.dumps takes (timedelta -> duration string)."""
    if isinstance(v, timedelta):
        return format_duration(v)
    if isinstance(v, (list, tuple)):
        return [_to_wire(x) for x in v]
    if isinstance(v, dict):
        return {k: _to_wire(x) for k, x in v.items()}
    return v


def _scope_info(s: Any) -> dict[str, str]:
    if isinstance(s, str):
        return {"id": s}
    if isinstance(s, Mapping):
        out = {"id": str(s["id"])}
        if s.get("name"):
            out["name"] = str(s["name"])
        return out
    sid, name = s
    out = {"id": str(sid)}
    if name:
        out["name"] = str(name)
    return out


class ActionRequest:
    """One press of an action button in the dashboard."""

    def __init__(self, action: str, scope: str, params: dict[str, Any], by: str, run_id: str) -> None:
        self.action = action
        self.scope = scope  # set for scoped actions, else ""
        self.params = params  # inputs, already checked against the action's fields
        self.by = by  # who pressed it
        self.id = run_id
        self._out: list[str] = []

    def param(self, key: str, default: Any = None) -> Any:
        """Return one input, or ``default`` if it was not given."""
        v = self.params.get(key)
        return default if v is None else v

    def print(self, *args: Any, sep: str = " ", end: str = "\n") -> None:
        """Add text to the output shown under the run in the dashboard (like print())."""
        self._out.append(sep.join(str(a) for a in args) + end)

    @property
    def output(self) -> str:
        return "".join(self._out)


class Client:
    """A live connection to the settings server.

    ``await client.start()`` connects in the background; values are available
    right away from ``cache_path`` (if given) and kept current afterwards.
    """

    def __init__(
        self,
        url: str,
        key: str,
        instance: str | None = None,
        schema: Mapping[str, Any] | None = None,
        scope: Mapping[str, Any] | None = None,
        actions: Sequence[Mapping[str, Any]] | None = None,
        dashboard: Sequence[Mapping[str, Any]] | Mapping[str, Any] | None = None,
        cache_path: str | os.PathLike[str] | None = None,
        logger: logging.Logger | None = None,
        *,
        min_backoff: float = 1.0,
        max_backoff: float = 30.0,
        metrics_every: float = 5.0,
    ) -> None:
        if not key:
            raise ValueError("ayarclient: key is required")
        self._url = _ws_url(url)
        self._key = key
        self.instance = instance or f"{socket.gethostname()}-{os.getpid()}"
        self._log = logger or logging.getLogger("ayarclient")
        self._min_backoff = min_backoff if min_backoff > 0 else 1.0
        self._max_backoff = max_backoff if max_backoff > 0 else 30.0
        self._metrics_every = metrics_every if metrics_every > 0 else 5.0
        self._cache_path = os.fspath(cache_path) if cache_path is not None else None
        self._schema = self._with_extras(schema, scope, actions, dashboard)

        self._values: dict[str, Any] = {}
        self._scoped: dict[str, dict[str, Any]] = {}
        self._rev = 0
        self._state = State.CONNECTING
        self._change_ls: list[ChangeCallback] = []
        self._scope_ls: list[ScopeChangeCallback] = []
        self._handlers: dict[str, ActionHandler] = {}

        self._ws: ClientConnection | None = None
        self._wlock = asyncio.Lock()
        self._pending: dict[str, asyncio.Future[dict[str, Any]]] = {}
        self._seq = 0
        self._ready = asyncio.Event()
        self._gauges: dict[str, float] = {}
        self._counts: dict[str, float] = {}
        self._tasks: set[asyncio.Task[Any]] = set()
        self._run_task: asyncio.Task[None] | None = None
        self._metrics_task: asyncio.Task[None] | None = None
        self._closing = False
        self.last_error: Exception | None = None

        if self._cache_path:
            try:
                self._load_cache()
            except FileNotFoundError:
                pass
            except Exception as e:  # a broken cache must not stop the app
                self._log.warning("ignoring settings cache: %s", e)

    @staticmethod
    def _with_extras(
        schema: Mapping[str, Any] | None,
        scope: Mapping[str, Any] | None,
        actions: Sequence[Mapping[str, Any]] | None,
        dashboard: Sequence[Mapping[str, Any]] | Mapping[str, Any] | None,
    ) -> dict[str, Any] | None:
        if schema is None:
            return None
        out = copy.deepcopy(dict(schema))
        if dashboard:
            out["dashboard"] = dict(dashboard) if isinstance(dashboard, Mapping) else {"panels": list(dashboard)}
        if scope:
            out["scope"] = dict(scope)
        if actions:
            out["actions"] = [dict(a) for a in actions]
        return out

    async def start(self) -> None:
        """Start connecting in the background. Returns at once."""
        if self._run_task is not None:
            return
        self._closing = False
        self._run_task = asyncio.create_task(self._run(), name="ayarclient-run")
        self._metrics_task = asyncio.create_task(self._metrics_loop(), name="ayarclient-metrics")

    async def close(self) -> None:
        """Disconnect and stop reconnecting."""
        self._closing = True
        tasks = [t for t in (self._run_task, self._metrics_task) if t is not None]
        tasks += list(self._tasks)
        for t in tasks:
            t.cancel()
        if tasks:
            await asyncio.gather(*tasks, return_exceptions=True)
        self._run_task = self._metrics_task = None
        ws = self._ws
        if ws is not None:
            await ws.close()

    async def __aenter__(self) -> Client:
        await self.start()
        return self

    async def __aexit__(self, *exc: object) -> None:
        await self.close()

    async def wait_ready(self, timeout: float | None = None) -> bool:
        """Wait for the first sync with the server. Returns False on timeout."""
        try:
            await asyncio.wait_for(self._ready.wait(), timeout)
            return True
        except asyncio.TimeoutError:
            return False

    @property
    def ready(self) -> bool:
        """True after the first successful sync."""
        return self._ready.is_set()

    @property
    def state(self) -> State:
        return self._state

    @property
    def rev(self) -> int:
        """The last revision applied."""
        return self._rev

    def _set_state(self, s: State) -> None:
        if self._state != s:
            self._state = s
            self._log.info("settings connection: %s", s.value)

    def get(self, key: str, default: Any = None) -> Any:
        """The current value of a key, or ``default``."""
        v = self._values.get(key, _MISSING)
        return default if v is _MISSING else copy.deepcopy(v)

    def values(self) -> dict[str, Any]:
        """A copy of every global value."""
        return copy.deepcopy(self._values)

    def get_for(self, scope: str, key: str, default: Any = None) -> Any:
        """A key's value for one scope: its override if it has one, else the global value."""
        v = self._scoped.get(scope, {}).get(key, _MISSING)
        if v is _MISSING:
            v = self._values.get(key, _MISSING)
        return default if v is _MISSING else copy.deepcopy(v)

    def values_for(self, scope: str) -> dict[str, Any]:
        """Every value as one scope sees it: global values merged with its overrides."""
        out = copy.deepcopy(self._values)
        out.update(copy.deepcopy(self._scoped.get(scope, {})))
        return out

    def overrides(self, scope: str | None = None) -> dict[str, Any]:
        """One scope's overrides, or with no scope every scope's: ``{scope: {key: value}}``."""
        if scope is None:
            return copy.deepcopy(self._scoped)
        return copy.deepcopy(self._scoped.get(scope, {}))

    def scopes_with_overrides(self) -> list[str]:
        """The scopes that override anything, sorted."""
        return sorted(self._scoped)

    def on_change(self, callback: ChangeCallback) -> ChangeCallback:
        """Call ``callback(keys)`` after global values change. Usable as a decorator."""
        self._change_ls.append(callback)
        return callback

    def on_scope_change(self, callback: ScopeChangeCallback) -> ScopeChangeCallback:
        """Call ``callback(scope, keys)`` when what a scope sees changes: its overrides,
        or a global value it doesn't override. Usable as a decorator."""
        self._scope_ls.append(callback)
        return callback

    async def set(self, values: Mapping[str, Any], timeout: float = 10.0) -> int:
        """Change the app's own settings in one revision; returns the new revision.

        The change also comes back (to this and every other instance) as a normal
        update. Raises SetError when the server refuses a value, OfflineError when
        not connected, and asyncio.TimeoutError when no answer comes in ``timeout`` seconds.
        """
        return await self._set("", values, timeout)

    async def set_for(self, scope: str, values: Mapping[str, Any], timeout: float = 10.0) -> int:
        """Set overrides for one scope. A None value removes that override."""
        if not scope:
            raise ValueError("ayarclient: set_for needs a scope")
        return await self._set(scope, values, timeout)

    async def _set(self, scope: str, values: Mapping[str, Any], timeout: float) -> int:
        raw: dict[str, Any] = {}
        for k, v in values.items():
            w = _to_wire(v)
            try:
                json.dumps(w)
            except (TypeError, ValueError) as e:
                raise TypeError(f"ayarclient: {k}: {e}") from e
            raw[k] = w
        ws = self._ws
        if ws is None or self._state != State.ONLINE:
            raise OfflineError()
        self._seq += 1
        sid = str(self._seq)
        fut: asyncio.Future[dict[str, Any]] = asyncio.get_running_loop().create_future()
        self._pending[sid] = fut
        try:
            msg: dict[str, Any] = {"t": "set", "id": sid, "values": raw}
            if scope:
                msg["scope"] = scope
            try:
                await self._write(ws, msg)
            except Exception as e:
                raise OfflineError() from e
            res = await asyncio.wait_for(fut, timeout)
        finally:
            self._pending.pop(sid, None)
        if res.get("errors") or res.get("message"):
            raise SetError(res.get("errors"), res.get("message") or "")
        return int(res.get("rev") or 0)

    async def report_scopes(self, scopes: Iterable[Mapping[str, Any] | tuple[str, str] | str]) -> None:
        """Tell the dashboard which scopes exist and their names, e.g.
        ``[{"id": "123", "name": "My server"}]``. Safe to call again when the list changes."""
        items = [_scope_info(s) for s in scopes]
        ws = self._ws
        if ws is None:
            raise OfflineError()
        for i in range(0, len(items), 500):
            try:
                await self._write(ws, {"t": "scopes", "scopes": items[i : i + 500]})
            except Exception as e:
                raise OfflineError() from e

    def handle(self, action: str, fn: ActionHandler | None = None) -> Any:
        """Register what an action does: ``client.handle("restart", fn)`` or as a
        decorator ``@client.handle("restart")``. ``fn(req)`` may be sync or async; its
        return value is the message shown in the dashboard, and raising marks the run failed."""
        if fn is None:

            def deco(f: ActionHandler) -> ActionHandler:
                self._handlers[action] = f
                return f

            return deco
        self._handlers[action] = fn
        return fn

    async def _run_action(self, m: dict[str, Any]) -> None:
        action = str(m.get("action") or "")
        fn = self._handlers.get(action)
        req = ActionRequest(action, m.get("scope") or "", dict(m.get("params") or {}), m.get("by") or "", m.get("id") or "")
        ok = False
        msg = ""
        if fn is None:
            msg = "this instance has no handler for " + action
        else:
            try:
                r = fn(req)
                if inspect.isawaitable(r):
                    r = await r
                msg = "" if r is None else str(r)
                ok = True
            except asyncio.CancelledError:
                raise
            except Exception as e:
                msg = str(e) or type(e).__name__
        ws = self._ws
        if ws is None:
            self._log.warning("action %s finished while offline; result lost", action)
            return
        res: dict[str, Any] = {"t": "action_result", "id": m.get("id"), "ok": ok}
        if msg:
            res["message"] = msg
        if req.output:
            res["output"] = req.output
        try:
            await self._write(ws, res)
        except Exception as e:
            self._log.warning("could not send result of action %s: %s", action, e)

    def gauge(self, name: str, value: float) -> None:
        """Record the current value of something; the latest value is sent every 5 s."""
        self._gauges[name] = float(value)

    def count(self, name: str, n: float = 1) -> None:
        """Add to a counter; the sum since the last send goes out every 5 s."""
        self._counts[name] = self._counts.get(name, 0.0) + float(n)

    async def flush_metrics(self) -> None:
        """Send pending samples now. Raises OfflineError (keeping counters) when not connected."""
        if not self._gauges and not self._counts:
            return
        ws = self._ws
        if ws is None or self._state != State.ONLINE:
            raise OfflineError()
        ts = int(time.time() * 1000)
        # (point, is_counter): counters that fail to send are put back.
        pts = [({"name": n, "value": v, "ts": ts}, False) for n, v in self._gauges.items()]
        pts += [({"name": n, "value": v, "ts": ts}, True) for n, v in self._counts.items()]
        self._gauges, self._counts = {}, {}
        for i in range(0, len(pts), 1000):  # the server takes at most 1000 points per message
            chunk = pts[i : i + 1000]
            try:
                await self._write(ws, {"t": "metrics", "points": [p for p, _ in chunk]})
            except BaseException as e:
                for p, is_count in pts[i:]:
                    if is_count:
                        self._counts[p["name"]] = self._counts.get(p["name"], 0.0) + p["value"]
                if isinstance(e, Exception):
                    raise OfflineError() from e
                raise

    async def _metrics_loop(self) -> None:
        while True:
            await asyncio.sleep(self._metrics_every)
            try:
                await asyncio.wait_for(self.flush_metrics(), 5)
            except asyncio.CancelledError:
                raise
            except Exception:
                pass

    async def _run(self) -> None:
        backoff = self._min_backoff
        while True:
            synced, err = await self._session()
            if self._closing:
                return
            if self._ready.is_set():
                self._set_state(State.OFFLINE)
            if synced:
                backoff = self._min_backoff
            if isinstance(err, _Resync):
                continue  # reconnect right away
            if isinstance(err, FatalError):
                backoff = self._max_backoff
            wait = backoff + random.uniform(0, backoff / 2)
            self._log.warning("settings server unreachable (%s), retrying in %.1fs", err, wait)
            await asyncio.sleep(wait)
            backoff = min(backoff * 2, self._max_backoff)

    async def _session(self) -> tuple[bool, Exception | None]:
        """Run one connection. Returns whether it reached ready, and why it ended."""
        synced = False
        try:
            ws = await _ws_connect(
                self._url,
                subprotocols=[SUBPROTOCOL],
                open_timeout=15,
                close_timeout=2,
                max_size=4 << 20,
                **{_HEADERS_ARG: {"Authorization": "Bearer " + self._key}},
            )
        except (OSError, WebSocketException, asyncio.TimeoutError) as e:
            err: Exception = e
            if isinstance(e, WebSocketException) and _status_of(e) == 401:
                err = FatalError("API key rejected")
            self.last_error = err
            return False, err

        try:
            hello: dict[str, Any] = {"t": "hello", "last_rev": self._rev, "sdk": VERSION, "instance": self.instance}
            if self._schema is not None:
                hello["schema"] = self._schema
            await self._write(ws, hello)
            self._ws = ws
            async for raw in ws:
                m = json.loads(raw)
                if not isinstance(m, dict):
                    continue
                t = m.get("t")
                if t == "snapshot":
                    await self._apply(ws, int(m.get("rev") or 0), m.get("values") or {}, m.get("scoped") or {}, [], True)
                elif t == "changes":
                    rev = int(m.get("rev") or 0)
                    if rev <= self._rev:
                        continue  # already applied
                    frm = m.get("from")
                    if frm is not None and frm != self._rev:
                        return synced, _Resync()
                    vals: dict[str, Any] = {}
                    scoped: list[dict[str, Any]] = []
                    for it in m.get("items") or []:
                        if it.get("scope"):
                            scoped.append(it)
                        else:
                            vals[it["key"]] = it.get("value")
                    await self._apply(ws, rev, vals, {}, scoped, False)
                elif t == "ready":
                    synced = True
                    self.last_error = None
                    self._set_state(State.ONLINE)
                    self._ready.set()
                elif t == "set_result":
                    fut = self._pending.get(str(m.get("id")))
                    if fut is not None and not fut.done():
                        fut.set_result(m)
                elif t == "action":
                    self._spawn(self._run_action(m))
                elif t == "error":
                    code, text = m.get("code", ""), m.get("message", "")
                    self._log.error("settings server error %s: %s", code, text)
                    if code in FATAL_CODES:
                        err = FatalError(f"{code}: {text}")
                        self.last_error = err
                        return synced, err
            return synced, ConnectionError("connection closed by the server")
        except Exception as e:  # network errors and malformed messages: reconnect, as the Go SDK does
            self.last_error = e
            return synced, e
        finally:
            self._ws = None
            for fut in self._pending.values():
                if not fut.done():
                    fut.set_exception(OfflineError())
            self._pending.clear()
            try:
                await ws.close()
            except Exception:
                pass

    async def _apply(
        self,
        ws: ClientConnection,
        rev: int,
        vals: Mapping[str, Any],
        snap_scoped: Mapping[str, Mapping[str, Any]],
        items: list[dict[str, Any]],
        full: bool,
    ) -> None:
        scope_changed = self._apply_scoped(snap_scoped, items, full)
        old = self._values
        nxt: dict[str, Any] = {} if full else dict(old)
        changed: list[str] = []
        for k, v in vals.items():
            nxt[k] = v
            if not _same(old.get(k, _MISSING), v):
                changed.append(k)
        self._values = nxt
        self._rev = rev
        self._save_cache()

        if changed:
            keys = sorted(changed)
            for cb in list(self._change_ls):
                self._fire(cb, list(keys))
            # A global change also changes every scope that doesn't override it.
            for scope, over in self._scoped.items():
                ks = [k for k in changed if k not in over]
                if ks:
                    scope_changed.setdefault(scope, []).extend(ks)
        for scope, ks in scope_changed.items():
            ks = sorted(set(ks))
            for scb in list(self._scope_ls):
                self._fire(scb, scope, list(ks))
        try:
            await self._write(ws, {"t": "ack", "rev": rev})
        except Exception as e:
            self._log.debug("ack not sent: %s", e)

    def _apply_scoped(
        self, snap: Mapping[str, Mapping[str, Any]], items: list[dict[str, Any]], full: bool
    ) -> dict[str, list[str]]:
        changed: dict[str, list[str]] = {}
        if full:
            old = self._scoped
            self._scoped = {}
            for scope, vals in snap.items():
                cur = self._scoped[scope] = {}
                for k, v in vals.items():
                    cur[k] = v
                    if not _same(old.get(scope, {}).get(k, _MISSING), v):
                        changed.setdefault(scope, []).append(k)
            for scope, vals in old.items():
                for k in vals:
                    if k not in self._scoped.get(scope, {}):
                        changed.setdefault(scope, []).append(k)
            # Drop scopes the snapshot lists with no overrides.
            self._scoped = {s: v for s, v in self._scoped.items() if v}
            return changed
        for it in items:
            scope, k, v = it["scope"], it["key"], it.get("value")
            if v is None:
                if k in self._scoped.get(scope, {}):
                    del self._scoped[scope][k]
                    if not self._scoped[scope]:
                        del self._scoped[scope]
                    changed.setdefault(scope, []).append(k)
                continue
            cur = self._scoped.setdefault(scope, {})
            if not _same(cur.get(k, _MISSING), v):
                cur[k] = v
                changed.setdefault(scope, []).append(k)
        return changed

    def _fire(self, cb: Callable[..., Any], *args: Any) -> None:
        try:
            r = cb(*args)
            if inspect.isawaitable(r):
                self._spawn(r)
        except Exception:
            self._log.exception("settings callback failed")

    def _spawn(self, aw: Awaitable[Any]) -> None:
        async def wrap() -> None:
            try:
                await aw
            except asyncio.CancelledError:
                raise
            except Exception:
                self._log.exception("settings task failed")

        t = asyncio.create_task(wrap())
        self._tasks.add(t)
        t.add_done_callback(self._tasks.discard)

    async def _write(self, ws: ClientConnection, msg: Mapping[str, Any]) -> None:
        data = json.dumps(msg, separators=(",", ":"), ensure_ascii=False)
        async with self._wlock:
            await asyncio.wait_for(ws.send(data), 10)

    def _load_cache(self) -> None:
        assert self._cache_path
        with open(self._cache_path, encoding="utf-8") as f:
            cf = json.load(f)
        self._values = dict(cf.get("values") or {})
        self._scoped = {s: dict(v) for s, v in (cf.get("scoped") or {}).items()}
        self._rev = int(cf.get("rev") or 0)

    def _save_cache(self) -> None:
        if not self._cache_path:
            return
        doc: dict[str, Any] = {"rev": self._rev, "values": self._values}
        if self._scoped:
            doc["scoped"] = self._scoped
        directory = os.path.dirname(os.path.abspath(self._cache_path))
        try:
            # mkstemp creates the file with mode 0600: the cache holds secrets.
            fd, tmp = tempfile.mkstemp(prefix=".ayar-cache-", dir=directory)
            try:
                with os.fdopen(fd, "w", encoding="utf-8") as f:
                    json.dump(doc, f, indent=2, ensure_ascii=False)
                    f.write("\n")
                os.chmod(tmp, 0o600)
                os.replace(tmp, self._cache_path)
            except BaseException:
                try:
                    os.unlink(tmp)
                except OSError:
                    pass
                raise
        except OSError as e:
            self._log.warning("could not write settings cache: %s", e)
