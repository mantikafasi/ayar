# Python

Use the SDK in the Ayar repository: `sdk/python`, package `ayarclient`. It handles the whole
protocol, including catch-up after reconnects, the offline cache, scopes, actions and metrics.
Python 3.10+, asyncio, one dependency (`websockets>=12`).

```sh
pip install /path/to/ayar/sdk/python
# or copy sdk/python/ayarclient/ into the app and pip install websockets
```

The full API is in `sdk/python/README.md`; `sdk/python/examples/bot.py` is a complete example.

## Minimal app

```python
import asyncio, os
from ayarclient import Client, parse_duration

SCHEMA = {"sections": [{"id": "general", "label": "General", "fields": [
    {"key": "greeting", "type": "string", "label": "Greeting", "default": "hello"},
    {"key": "interval", "type": "duration", "label": "Work every", "default": "10s", "min": "1s"},
    {"key": "api_token", "type": "secret", "label": "API token"},
]}]}

async def main() -> None:
    async with Client(os.environ.get("AYAR_URL", "{{AYAR_URL}}"), os.environ["AYAR_KEY"],
                      schema=SCHEMA, cache_path="ayar-cache.json") as ayar:
        ayar.on_change(lambda keys: print("changed:", keys))
        await ayar.wait_ready(10)        # False if unreachable; cached values are used
        while True:
            print(ayar.get("greeting"))
            ayar.count("jobs.done")
            await asyncio.sleep(parse_duration(ayar.get("interval", "10s")).total_seconds())

asyncio.run(main())
```

`cache_path` is written mode 0600 because it holds secrets. Callbacks may be plain functions, which
run inline and should be quick, or coroutines.

## Scopes

```python
ayar = Client(url, key, schema=SCHEMA, scope={"label": "Server", "plural": "Servers"})

await ayar.report_scopes([{"id": str(g.id), "name": g.name} for g in guilds])  # once connected
ayar.get_for("123", "greeting")                # the override, else the global value
ayar.values_for("123")
await ayar.set_for("123", {"greeting": None})  # set an override, or remove it with None

@ayar.on_scope_change
def scope_changed(scope: str, keys: list[str]) -> None: ...
```

## Actions

```python
ayar = Client(url, key, schema=SCHEMA, actions=[
    {"id": "restart", "label": "Restart", "confirm": "Restart the worker?", "danger": True},
    {"id": "say", "scoped": True, "fields": [{"key": "text", "type": "string", "required": True}]},
])

@ayar.handle("restart")
async def restart(req) -> str:
    req.print("stopping")               # output shown under the run
    return f"restarted by {req.by}"     # the run's message; raise to fail the run

@ayar.handle("say")
def say(req) -> str:
    return f"{req.scope} said {req.param('text')}"
```

## Metrics

`ayar.gauge("queue.len", n)` and `ayar.count("errors")` (or `ayar.count("bytes", 512)`) are sent every
5 s; `await ayar.flush_metrics()` sends now. Pass `dashboard=[{"title": "Jobs", "metric": "jobs.done",
"type": "bar", "agg": "sum"}]` to lay out the Stats tab.

## Setting values from the app

`await ayar.set({"version": "1.8.2"})` returns the new revision. It raises `SetError` (`.errors` per
key) when a value is refused and `OfflineError` when not connected. Mark such fields
`"readonly": true`.
