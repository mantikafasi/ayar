"""A small worker wired into ayar: live settings, per-server overrides, actions and stats.

    AYAR_URL=http://127.0.0.1:8080 AYAR_KEY=ayk_my-bot_... python examples/bot.py

Change "Greeting" or "Work every" in the dashboard and the loop picks it up on
the next round; override them for one server on the Servers tab; press the
Restart or Say buttons on the Actions tab; watch the Stats tab fill up.
"""

from __future__ import annotations

import asyncio
import logging
import os
import random
import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))  # run from a checkout

from ayarclient import ActionRequest, Client, OfflineError, SetError, parse_duration  # noqa: E402

SCHEMA = {
    "sections": [
        {
            "id": "general",
            "label": "General",
            "fields": [
                {"key": "greeting", "type": "string", "label": "Greeting", "default": "hello", "scoped": True},
                {"key": "interval", "type": "duration", "label": "Work every", "default": "5s", "min": "1s"},
                {"key": "mode", "type": "enum", "options": ["fast", "safe"], "default": "safe", "widget": "segmented"},
                {"key": "version", "type": "string", "label": "Running version", "readonly": True},
            ],
        }
    ]
}

ACTIONS = [
    {"id": "restart", "label": "Restart worker", "confirm": "Restart the worker?", "danger": True},
    {"id": "say", "label": "Say something", "scoped": True,
     "fields": [{"key": "text", "type": "string", "label": "Text", "required": True}]},
]

DASHBOARD = [
    {"title": "Jobs", "metric": "jobs.done", "type": "bar", "agg": "sum"},
    {"title": "Queue", "metric": "queue.len", "type": "stat", "agg": "last"},
]

SERVERS = [{"id": "100", "name": "Lobby"}, {"id": "200", "name": "Dev corner"}]


async def main() -> None:
    logging.basicConfig(level=logging.INFO, format="%(asctime)s %(name)s %(message)s")
    ayar = Client(
        os.environ.get("AYAR_URL", "http://127.0.0.1:8080"),
        os.environ["AYAR_KEY"],
        schema=SCHEMA,
        scope={"label": "Server", "plural": "Servers"},
        actions=ACTIONS,
        dashboard=DASHBOARD,
        cache_path="ayar-cache.json",  # start with the last values when ayar is down
    )

    @ayar.on_change
    def changed(keys: list[str]) -> None:
        print("settings changed:", ", ".join(f"{k}={ayar.get(k)!r}" for k in keys))

    @ayar.on_scope_change
    async def scope_changed(scope: str, keys: list[str]) -> None:
        print(f"server {scope} now sees", {k: ayar.get_for(scope, k) for k in keys})

    @ayar.handle("restart")
    async def restart(req: ActionRequest) -> str:
        req.print("stopping worker")
        await asyncio.sleep(0.5)
        req.print("starting worker")
        return f"restarted by {req.by}"

    @ayar.handle("say")
    def say(req: ActionRequest) -> str:
        text = req.param("text", "")
        if not text.strip():
            raise ValueError("nothing to say")
        return f"{ayar.get_for(req.scope, 'greeting')} from server {req.scope}: {text}"

    async with ayar:
        if not await ayar.wait_ready(10):
            print("ayar is unreachable; running with cached values", file=sys.stderr)
        else:
            await ayar.report_scopes(SERVERS)
            try:
                await ayar.set({"version": "1.0.0"})
            except (SetError, OfflineError) as e:
                print("could not report version:", e, file=sys.stderr)

        while True:
            for server in SERVERS:
                print(ayar.get_for(server["id"], "greeting", "hello"), server["name"], "in", ayar.get("mode"), "mode")
            ayar.count("jobs.done")
            ayar.gauge("queue.len", random.randint(0, 20))
            await asyncio.sleep(parse_duration(ayar.get("interval", "5s")).total_seconds())


if __name__ == "__main__":
    try:
        asyncio.run(main())
    except KeyboardInterrupt:
        pass
