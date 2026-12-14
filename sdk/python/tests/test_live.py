"""End-to-end tests against a real ayar server binary.

The server binary comes from $AYAR_BIN, or is built with `go build` from the
repository this folder lives in. Run from sdk/python:

    python -m unittest -v
"""

from __future__ import annotations

import asyncio
import http.cookiejar
import json
import logging
import os
import shutil
import socket
import stat
import subprocess
import sys
import tempfile
import time
import unittest
import urllib.error
import urllib.request
from datetime import timedelta
from pathlib import Path
from typing import Any, Awaitable, Callable

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))

from ayarclient import Client, FatalError, OfflineError, SetError, State  # noqa: E402

REPO = Path(__file__).resolve().parents[3]
PASSWORD = "correct horse"

# Client logs go nowhere unless AYAR_TEST_LOG is set.
QUIET = logging.getLogger("ayarclient.test")
QUIET.propagate = bool(os.environ.get("AYAR_TEST_LOG"))
QUIET.addHandler(logging.NullHandler())


def free_port() -> int:
    with socket.socket() as s:
        s.bind(("127.0.0.1", 0))
        return int(s.getsockname()[1])


class Server:
    """One ayar server process with its own data directory."""

    def __init__(self, workdir: str) -> None:
        self.workdir = workdir
        self.data = os.path.join(workdir, "data")
        self.port = free_port()
        self.url = f"http://127.0.0.1:{self.port}"
        self.bin = os.environ.get("AYAR_BIN") or self._build()
        self.env = dict(os.environ, AYAR_DATA_DIR=self.data, AYAR_LISTEN=f"127.0.0.1:{self.port}")
        self.proc: subprocess.Popen[bytes] | None = None
        subprocess.run([self.bin, "admin", "create", "manti"], input=(PASSWORD + "\n").encode(),
                       env=self.env, check=True, capture_output=True)

    def _build(self) -> str:
        if not shutil.which("go"):
            raise unittest.SkipTest("set AYAR_BIN or install Go to build the server")
        out = os.path.join(self.workdir, "ayar")
        subprocess.run(["go", "build", "-o", out, "./cmd/ayar"], cwd=REPO, check=True)
        return out

    def start(self) -> None:
        log = open(os.path.join(self.workdir, "server.log"), "ab")
        self.proc = subprocess.Popen([self.bin, "serve"], env=self.env, stdout=log, stderr=log)
        log.close()
        deadline = time.time() + 15
        while time.time() < deadline:
            try:
                with socket.create_connection(("127.0.0.1", self.port), timeout=0.2):
                    return
            except OSError:
                time.sleep(0.05)
        raise RuntimeError("server did not start")

    def stop(self) -> None:
        if self.proc is not None:
            self.proc.terminate()
            try:
                self.proc.wait(10)
            except subprocess.TimeoutExpired:
                self.proc.kill()
                self.proc.wait()
            self.proc = None


class UI:
    """The dashboard API, signed in as the admin (cookie + CSRF header)."""

    def __init__(self, base: str) -> None:
        self.base = base
        self.opener = urllib.request.build_opener(
            urllib.request.ProxyHandler({}), urllib.request.HTTPCookieProcessor(http.cookiejar.CookieJar())
        )
        self.csrf = ""
        code, body = self.call("POST", "/ui/api/login", {"username": "manti", "password": PASSWORD})
        assert code == 200, (code, body)
        self.csrf = body["csrf"] if "csrf" in body else body.get("CSRF", "")

    def call(self, method: str, path: str, body: Any = None) -> tuple[int, Any]:
        data = json.dumps(body).encode() if body is not None else None
        req = urllib.request.Request(self.base + path, data=data, method=method)
        req.add_header("Content-Type", "application/json")
        if self.csrf:
            req.add_header("X-CSRF-Token", self.csrf)
        try:
            with self.opener.open(req, timeout=10) as r:
                raw = r.read()
                return r.status, json.loads(raw) if raw else None
        except urllib.error.HTTPError as e:
            raw = e.read()
            try:
                return e.code, json.loads(raw)
            except ValueError:
                return e.code, raw.decode()

    async def acall(self, method: str, path: str, body: Any = None) -> tuple[int, Any]:
        return await asyncio.to_thread(self.call, method, path, body)

    def new_app(self, slug: str) -> str:
        code, body = self.call("POST", "/ui/api/apps", {"slug": slug, "name": slug})
        assert code == 201, (code, body)
        return str(body["key"])


SERVER: Server | None = None
UI_API: UI | None = None
WORKDIR = ""


def setUpModule() -> None:
    global SERVER, UI_API, WORKDIR
    WORKDIR = tempfile.mkdtemp(prefix="ayarclient-test-")
    SERVER = Server(WORKDIR)
    SERVER.start()
    UI_API = UI(SERVER.url)


def tearDownModule() -> None:
    if SERVER is not None:
        SERVER.stop()
    if WORKDIR:
        shutil.rmtree(WORKDIR, ignore_errors=True)


async def eventually(what: str, cond: Callable[[], bool | Awaitable[bool]], timeout: float = 8.0) -> None:
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        r = cond()
        if not isinstance(r, bool):
            r = await r
        if r:
            return
        await asyncio.sleep(0.05)
    raise AssertionError("timed out waiting for: " + what)


BOT_SCHEMA = {
    "sections": [
        {
            "id": "general",
            "label": "General",
            "fields": [
                {"key": "prefix", "type": "string", "label": "Command prefix", "default": "!", "max_len": 5},
                {"key": "volume", "type": "int", "default": 50, "min": 0, "max": 100},
                {"key": "interval", "type": "duration", "default": "10s"},
                {"key": "token", "type": "secret"},
                {"key": "version", "type": "string", "readonly": True},
            ],
        }
    ]
}

SCOPED_SCHEMA = {
    "sections": [
        {
            "id": "general",
            "label": "General",
            "fields": [
                {"key": "greeting", "type": "string", "default": "hello", "scoped": True},
                {"key": "volume", "type": "int", "default": 50, "min": 0, "max": 100, "scoped": True},
                {"key": "region", "type": "string", "default": "eu"},
            ],
        }
    ]
}

ACTIONS = [
    {"id": "restart", "label": "Restart", "danger": True, "confirm": "Restart it?"},
    {"id": "say", "scoped": True, "fields": [{"key": "text", "type": "string", "required": True}]},
    {"id": "ping", "timeout": "3s"},
]


class Base(unittest.IsolatedAsyncioTestCase):
    slug = ""

    async def asyncSetUp(self) -> None:
        assert SERVER is not None and UI_API is not None
        self.server, self.ui = SERVER, UI_API
        self.slug = self.id().rsplit(".", 1)[-1].replace("_", "-")[:40]
        self.key = self.ui.new_app(self.slug)
        self.tmp = tempfile.mkdtemp(dir=WORKDIR)
        self.clients: list[Client] = []

    async def asyncTearDown(self) -> None:
        for c in self.clients:
            await c.close()

    def client(self, **kw: Any) -> Client:
        kw.setdefault("instance", "t1")
        kw.setdefault("logger", QUIET)
        c = Client(self.server.url, kw.pop("key", self.key), min_backoff=kw.pop("min_backoff", 0.05),
                   max_backoff=kw.pop("max_backoff", 0.5), **kw)
        self.clients.append(c)
        return c

    async def runs(self) -> list[dict[str, Any]]:
        _, body = await self.ui.acall("GET", f"/ui/api/apps/{self.slug}/runs")
        return list(body or [])


class TestSettings(Base):
    async def test_snapshot_change_and_cache(self) -> None:
        cache = os.path.join(self.tmp, "cache.json")
        c = self.client(schema=BOT_SCHEMA, cache_path=cache)
        seen_sync: list[list[str]] = []
        seen_async: list[list[str]] = []
        c.on_change(seen_sync.append)

        async def on_async(keys: list[str]) -> None:
            await asyncio.sleep(0)
            seen_async.append(keys)

        c.on_change(on_async)
        self.assertEqual(c.state, State.CONNECTING)
        await c.start()
        self.assertTrue(await c.wait_ready(10))
        self.assertEqual(c.state, State.ONLINE)
        self.assertEqual(c.get("prefix"), "!")
        self.assertEqual(c.get("volume"), 50)
        self.assertEqual(c.get("missing", "dflt"), "dflt")
        self.assertIn("interval", c.values())
        self.assertGreater(c.rev, 0)
        await eventually("first sync reported", lambda: bool(seen_async))
        self.assertEqual(seen_sync, [["interval", "prefix", "token", "version", "volume"]])
        seen_sync.clear()
        seen_async.clear()

        code, _ = await self.ui.acall("PATCH", f"/ui/api/apps/{self.slug}/values",
                                      {"values": {"prefix": "?", "token": "s3cret"}})
        self.assertEqual(code, 200)
        await eventually("change applied", lambda: c.get("prefix") == "?")
        await eventually("async callback", lambda: bool(seen_async))
        self.assertEqual(seen_sync, [["prefix", "token"]])
        self.assertEqual(seen_async, [["prefix", "token"]])
        self.assertEqual(c.get("token"), "s3cret")  # secrets reach the app

        # The cache holds the values, with mode 0600.
        self.assertEqual(stat.S_IMODE(os.stat(cache).st_mode), 0o600)
        with open(cache) as f:
            doc = json.load(f)
        self.assertEqual(doc["values"]["prefix"], "?")
        self.assertEqual(doc["rev"], c.rev)
        await c.close()

        # A new client starts from the cache while the server is unreachable.
        off = Client(f"http://127.0.0.1:{free_port()}", self.key, cache_path=cache, min_backoff=0.05, logger=QUIET)
        self.clients.append(off)
        self.assertEqual(off.get("prefix"), "?")
        await off.start()
        self.assertFalse(await off.wait_ready(0.3))
        self.assertEqual(off.get("prefix"), "?")
        with self.assertRaises(OfflineError):
            await off.set({"prefix": "x"})

    async def test_set(self) -> None:
        async with Client(self.server.url, self.key, instance="t1", schema=BOT_SCHEMA, logger=QUIET) as c:
            self.assertTrue(await c.wait_ready(10))
            changed: list[list[str]] = []
            c.on_change(changed.append)
            rev = await c.set({"prefix": "$", "interval": timedelta(minutes=1, seconds=30), "version": "1.2.3"})
            self.assertGreater(rev, 0)
            await eventually("set echoed back", lambda: c.get("prefix") == "$")
            self.assertEqual(c.get("interval"), "1m30s")
            self.assertEqual(c.get("version"), "1.2.3")
            self.assertEqual(changed, [["interval", "prefix", "version"]])
            _, app = await self.ui.acall("GET", f"/ui/api/apps/{self.slug}")
            self.assertEqual(app["values"]["prefix"], "$")

            with self.assertRaises(SetError) as cm:
                await c.set({"prefix": "far too long", "volume": 7})
            self.assertIn("prefix", cm.exception.errors)
            self.assertEqual(c.get("volume"), 50)  # nothing applied

    async def test_bad_key(self) -> None:
        c = self.client(key="ayk_nope_0000", schema=BOT_SCHEMA)
        await c.start()
        self.assertFalse(await c.wait_ready(0.5))
        self.assertIsInstance(c.last_error, FatalError)
        self.assertEqual(c.state, State.CONNECTING)

    async def test_key_revoked(self) -> None:
        c = self.client(schema=BOT_SCHEMA, min_backoff=0.05, max_backoff=5.0)
        await c.start()
        self.assertTrue(await c.wait_ready(10))
        code, _ = await self.ui.acall("POST", f"/ui/api/apps/{self.slug}/key")
        self.assertEqual(code, 200)
        await eventually("revoked", lambda: isinstance(c.last_error, FatalError) and "key_revoked" in str(c.last_error))
        await eventually("offline", lambda: c.state == State.OFFLINE)
        # Slow retries only: the client waits max_backoff before trying the old key again.
        await asyncio.sleep(0.5)
        self.assertIn("key_revoked", str(c.last_error))


class TestScopes(Base):
    async def test_overrides_and_report_scopes(self) -> None:
        cache = os.path.join(self.tmp, "cache.json")
        c = self.client(schema=SCOPED_SCHEMA, scope={"label": "Host", "plural": "Hosts"}, cache_path=cache)
        await c.start()
        self.assertTrue(await c.wait_ready(10))

        await c.report_scopes([{"id": "web-1", "name": "Web 1"}, ("db-1", "Database")])
        scopes: list[dict[str, Any]] = []

        async def listed() -> bool:
            nonlocal scopes
            _, scopes = await self.ui.acall("GET", f"/ui/api/apps/{self.slug}/scopes")
            return len(scopes or []) == 2

        await eventually("scopes listed", listed)
        self.assertEqual({s["id"]: s["name"] for s in scopes}, {"web-1": "Web 1", "db-1": "Database"})

        events: list[tuple[str, list[str]]] = []

        async def on_scope(scope: str, keys: list[str]) -> None:
            events.append((scope, keys))

        c.on_scope_change(on_scope)

        code, _ = await self.ui.acall("PATCH", f"/ui/api/apps/{self.slug}/scopes/web-1",
                                      {"values": {"greeting": "hi web"}})
        self.assertEqual(code, 200)
        await eventually("override applied", lambda: c.get_for("web-1", "greeting") == "hi web")
        await eventually("scope callback", lambda: ("web-1", ["greeting"]) in events)
        self.assertEqual(c.get("greeting"), "hello")
        self.assertEqual(c.get_for("db-1", "greeting"), "hello")
        self.assertEqual(c.values_for("web-1"), {"greeting": "hi web", "volume": 50, "region": "eu"})
        self.assertEqual(c.overrides("web-1"), {"greeting": "hi web"})

        # A global change reaches scopes that don't override that key.
        events.clear()
        await self.ui.acall("PATCH", f"/ui/api/apps/{self.slug}/values", {"values": {"greeting": "hey", "volume": 70}})
        await eventually("global applied", lambda: c.get("volume") == 70)
        await eventually("scope sees global", lambda: ("web-1", ["volume"]) in events)
        self.assertEqual(c.get_for("web-1", "greeting"), "hi web")
        self.assertEqual(c.get_for("web-1", "volume"), 70)
        self.assertEqual(c.get_for("db-1", "greeting"), "hey")

        # The app sets and removes overrides itself.
        await c.set_for("db-1", {"volume": 10})
        await eventually("app override", lambda: c.get_for("db-1", "volume") == 10)
        with self.assertRaises(SetError):
            await c.set_for("db-1", {"volume": 500})
        with self.assertRaises(SetError):
            await c.set_for("db-1", {"region": "us"})  # not a scoped field
        self.assertEqual(c.overrides(), {"web-1": {"greeting": "hi web"}, "db-1": {"volume": 10}})
        self.assertEqual(c.scopes_with_overrides(), ["db-1", "web-1"])
        await c.set_for("web-1", {"greeting": None})
        await eventually("override removed", lambda: c.get_for("web-1", "greeting") == "hey")
        self.assertEqual(c.scopes_with_overrides(), ["db-1"])
        await c.close()

        # Overrides come back from the cache while offline...
        with open(cache) as f:
            self.assertEqual(json.load(f)["scoped"], {"db-1": {"volume": 10}})
        off = Client(f"http://127.0.0.1:{free_port()}", self.key, cache_path=cache, logger=QUIET)
        self.assertEqual(off.get_for("db-1", "volume"), 10)
        # ...and in a new snapshot.
        c2 = self.client(instance="t2", schema=SCOPED_SCHEMA, scope={"label": "Host"})
        await c2.start()
        self.assertTrue(await c2.wait_ready(10))
        self.assertEqual(c2.get_for("db-1", "volume"), 10)
        self.assertEqual(c2.get_for("web-1", "greeting"), "hey")


class TestActions(Base):
    async def test_actions(self) -> None:
        c = self.client(schema=SCOPED_SCHEMA, scope={"label": "Host"}, actions=ACTIONS)

        @c.handle("restart")
        async def restart(req: Any) -> str:
            req.print("stopping")
            await asyncio.sleep(0.01)
            req.print("starting", 2)
            return "restarted by " + req.by

        def say(req: Any) -> str:
            if req.param("text") == "boom":
                raise RuntimeError("it blew up")
            return f"{req.scope} said {req.params['text']}"

        c.handle("say", say)
        await c.start()
        self.assertTrue(await c.wait_ready(10))

        async def run(action: str, body: dict[str, Any]) -> dict[str, Any]:
            code, r = await self.ui.acall("POST", f"/ui/api/apps/{self.slug}/actions/{action}", body)
            self.assertEqual(code, 202, r)
            out: dict[str, Any] = {}

            async def done() -> bool:
                for x in await self.runs():
                    if x["id"] == r["id"] and x["status"] != "running":
                        out.update(x)
                        return True
                return False

            await eventually(f"run of {action} finished", done)
            return out

        r = await run("restart", {})
        self.assertEqual(r["status"], "ok", r)
        self.assertEqual(r["message"], "restarted by manti")
        self.assertEqual(r["results"][0]["instance"], "t1")
        self.assertEqual(r["results"][0]["output"], "stopping\nstarting 2\n")

        r = await run("say", {"scope": "web-1", "params": {"text": "hi"}})
        self.assertEqual((r["status"], r["message"]), ("ok", "web-1 said hi"))

        r = await run("say", {"scope": "web-1", "params": {"text": "boom"}})
        self.assertEqual(r["status"], "error", r)
        self.assertEqual(r["message"], "it blew up")

        r = await run("ping", {})  # no handler registered
        self.assertEqual(r["status"], "error", r)
        self.assertIn("no handler for ping", r["message"])


class TestMetrics(Base):
    async def test_metrics(self) -> None:
        c = self.client(schema=BOT_SCHEMA, dashboard=[{"title": "Jobs", "metric": "jobs.done", "type": "bar", "agg": "sum"}],
                        metrics_every=0.3)
        await c.start()
        self.assertTrue(await c.wait_ready(10))
        c.gauge("players", 42)
        c.count("jobs.done")
        c.count("jobs.done", 2)
        info: dict[str, Any] = {}

        async def stored() -> bool:
            nonlocal info
            _, info = await self.ui.acall("GET", f"/ui/api/apps/{self.slug}/metrics")
            return len(info.get("series") or []) == 2

        await eventually("metrics stored", stored)
        series = {s["name"]: s["last"] for s in info["series"]}
        self.assertEqual(series, {"jobs.done": 3, "players": 42})
        self.assertEqual(info["panels"][0]["metrics"], ["jobs.done"])
        # Nothing pending: a flush sends nothing and does not fail.
        await c.flush_metrics()

    async def test_default_interval(self) -> None:
        c = self.client(schema=BOT_SCHEMA)
        await c.start()
        self.assertTrue(await c.wait_ready(10))
        c.gauge("cpu", 12.5)
        t0 = time.monotonic()

        async def stored() -> bool:
            _, info = await self.ui.acall("GET", f"/ui/api/apps/{self.slug}/metrics")
            return any(s["name"] == "cpu" for s in info.get("series") or [])

        await eventually("metrics after 5 s", stored, timeout=10)
        self.assertLess(time.monotonic() - t0, 7)


class TestReconnect(Base):
    async def test_catch_up_after_restart(self) -> None:
        c = self.client(schema=BOT_SCHEMA, min_backoff=2.0, max_backoff=4.0)
        changes: list[list[str]] = []
        c.on_change(changes.append)
        await c.start()
        self.assertTrue(await c.wait_ready(10))
        rev = c.rev
        changes.clear()

        await asyncio.to_thread(self.server.stop)
        await eventually("client offline", lambda: c.state == State.OFFLINE)
        with self.assertRaises(OfflineError):
            await c.set({"prefix": "x"})
        await asyncio.to_thread(self.server.start)
        # Change values before the client's next retry (at least 2 s away).
        ui = UI(self.server.url)
        code, _ = await ui.acall("PATCH", f"/ui/api/apps/{self.slug}/values", {"values": {"prefix": "%", "volume": 9}})
        self.assertEqual(code, 200)
        self.assertNotEqual(c.state, State.ONLINE)

        await eventually("back online", lambda: c.state == State.ONLINE, timeout=15)
        await eventually("caught up", lambda: c.get("prefix") == "%")
        self.assertEqual(c.get("volume"), 9)
        self.assertGreater(c.rev, rev)
        self.assertEqual(changes, [["prefix", "volume"]])
        await c.set({"prefix": "&"})  # works on the new connection
        await eventually("set after reconnect", lambda: c.get("prefix") == "&")


if __name__ == "__main__":
    unittest.main()
