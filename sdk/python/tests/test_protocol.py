"""Protocol edge cases against a scripted in-process server."""

from __future__ import annotations

import asyncio
import json
import logging
import sys
import time
import unittest
from pathlib import Path
from typing import Any, Awaitable, Callable

from websockets.asyncio.server import ServerConnection, serve

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))

from ayarclient import Client, FatalError, State  # noqa: E402

QUIET = logging.getLogger("ayarclient.test")
QUIET.propagate = False
QUIET.addHandler(logging.NullHandler())

Script = Callable[[ServerConnection, dict[str, Any], int], Awaitable[None]]


class Fake:
    """A server that runs `script(ws, hello, n)` for the n-th connection (from 0)."""

    def __init__(self, script: Script) -> None:
        self.script = script
        self.hellos: list[dict[str, Any]] = []
        self.times: list[float] = []
        self.received: list[dict[str, Any]] = []

    async def handler(self, ws: ServerConnection) -> None:
        hello = json.loads(await ws.recv())
        self.hellos.append(hello)
        self.times.append(time.monotonic())
        await self.script(ws, hello, len(self.hellos) - 1)

    async def __aenter__(self) -> str:
        self.srv = await serve(self.handler, "127.0.0.1", 0, subprotocols=["ayar.v1"])  # type: ignore[list-item]
        port = next(iter(self.srv.sockets)).getsockname()[1]
        return f"http://127.0.0.1:{port}"

    async def __aexit__(self, *exc: object) -> None:
        self.srv.close()
        await self.srv.wait_closed()


async def send(ws: ServerConnection, **m: Any) -> None:
    await ws.send(json.dumps(m))


async def eventually(what: str, cond: Callable[[], bool], timeout: float = 5.0) -> None:
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        if cond():
            return
        await asyncio.sleep(0.02)
    raise AssertionError("timed out waiting for: " + what)


class TestProtocol(unittest.IsolatedAsyncioTestCase):
    async def test_hello_and_resync_on_gap(self) -> None:
        acks: list[int] = []

        async def script(ws: ServerConnection, hello: dict[str, Any], n: int) -> None:
            if n == 0:
                await send(ws, t="snapshot", rev=5, values={"a": 1, "b": "x"}, scoped={"s1": {"a": 9}})
                await send(ws, t="ready", rev=5)
                acks.append(json.loads(await ws.recv())["rev"])
                await send(ws, t="changes", rev=8, **{"from": 7}, items=[{"key": "a", "value": 2}])
                await ws.wait_closed()  # the client must drop and catch up
            else:
                await send(ws, t="changes", rev=6, **{"from": 5},
                           items=[{"key": "a", "value": 3}, {"scope": "s1", "key": "a", "value": None}])
                await send(ws, t="ready", rev=6)
                acks.append(json.loads(await ws.recv())["rev"])
                await ws.wait_closed()

        fake = Fake(script)
        async with fake as url:
            c = Client(url, "ayk_k", instance="i1", schema={"sections": []}, scope={"label": "Host"},
                       actions=[{"id": "go"}], dashboard=[{"metric": "m"}], logger=QUIET, min_backoff=0.05)
            seen: list[tuple[str, list[str]]] = []
            c.on_scope_change(lambda s, k: seen.append((s, k)))
            await c.start()
            try:
                await eventually("caught up", lambda: c.rev == 6 and len(acks) == 2)
                h = fake.hellos[0]
                self.assertEqual((h["t"], h["last_rev"], h["sdk"], h["instance"]), ("hello", 0, "python/0.1.0", "i1"))
                self.assertEqual(h["schema"], {"sections": [], "scope": {"label": "Host"}, "actions": [{"id": "go"}],
                                               "dashboard": {"panels": [{"metric": "m"}]}})
                self.assertEqual(fake.hellos[1]["last_rev"], 5)
                self.assertEqual(acks, [5, 6])
                self.assertEqual(c.get("a"), 3)  # the out-of-order change was never applied
                self.assertEqual(c.get("b"), "x")
                self.assertEqual(c.overrides(), {})
                self.assertIn(("s1", ["a"]), seen)  # override removed
                self.assertEqual(c.state, State.ONLINE)
            finally:
                await c.close()

    async def test_fatal_error_slows_retries(self) -> None:
        async def script(ws: ServerConnection, hello: dict[str, Any], n: int) -> None:
            await send(ws, t="error", code="schema_invalid", message="sections[0]: bad id")
            await ws.close()

        fake = Fake(script)
        async with fake as url:
            c = Client(url, "ayk_k", schema={"sections": []}, logger=QUIET, min_backoff=0.05, max_backoff=0.6)
            await c.start()
            try:
                await eventually("second try", lambda: len(fake.times) >= 2)
                self.assertIsInstance(c.last_error, FatalError)
                self.assertIn("schema_invalid", str(c.last_error))
                self.assertGreaterEqual(fake.times[1] - fake.times[0], 0.6)
                self.assertFalse(c.ready)
            finally:
                await c.close()

    async def test_set_timeout_and_action_without_handler(self) -> None:
        got: list[dict[str, Any]] = []

        async def script(ws: ServerConnection, hello: dict[str, Any], n: int) -> None:
            await send(ws, t="snapshot", rev=1, values={})
            await send(ws, t="ready", rev=1)
            await ws.recv()  # ack
            await send(ws, t="action", id="r1", action="nope", by="manti")
            async for raw in ws:  # never answers a set
                got.append(json.loads(raw))

        fake = Fake(script)
        async with fake as url:
            c = Client(url, "ayk_k", logger=QUIET)
            await c.start()
            try:
                self.assertTrue(await c.wait_ready(5))
                await eventually("action result", lambda: any(m["t"] == "action_result" for m in got))
                res = next(m for m in got if m["t"] == "action_result")
                self.assertEqual(res, {"t": "action_result", "id": "r1", "ok": False,
                                       "message": "this instance has no handler for nope"})
                self.assertNotIn("schema", fake.hellos[0])  # no schema given: the server keeps its own
                with self.assertRaises(asyncio.TimeoutError):
                    await c.set({"x": 1}, timeout=0.2)
                sets = [m for m in got if m["t"] == "set"]
                self.assertEqual(sets, [{"t": "set", "id": "1", "values": {"x": 1}}])
            finally:
                await c.close()


if __name__ == "__main__":
    unittest.main()
