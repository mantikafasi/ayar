# ayarclient (Python)

Python client for Ayar: live settings, per-scope overrides, action handlers and stats over the
`ayar.v1` WebSocket protocol, with reconnects and an offline cache. Python 3.10+ and asyncio; the only
dependency is `websockets>=12`.

```sh
pip install ./sdk/python      # or copy ayarclient/ into your app and install websockets
```

```python
import asyncio, os
from ayarclient import Client

SCHEMA = {"sections": [{"id": "general", "label": "General", "fields": [
    {"key": "prefix", "type": "string", "label": "Command prefix", "default": "!", "max_len": 5},
    {"key": "volume", "type": "int", "default": 50, "min": 0, "max": 100, "widget": "slider"},
]}]}

async def main() -> None:
    async with Client(os.environ["AYAR_URL"], os.environ["AYAR_KEY"], schema=SCHEMA,
                      cache_path="ayar-cache.json") as ayar:
        ayar.on_change(lambda keys: print("changed:", keys))
        await ayar.wait_ready(10)          # False if the server can't be reached
        while True:
            print(ayar.get("prefix", "!"))
            await asyncio.sleep(5)

asyncio.run(main())
```

`AYAR_URL` is the server address (`https://settings.example.com`, or a `wss://.../v1/ws` URL) and
`AYAR_KEY` the app's key. The schema format is in
[schema.md](../../skills/ayar-integrate/references/schema.md). [examples/bot.py](examples/bot.py) also
uses scopes, actions and stats.

## Client

```python
Client(url, key, instance=None, schema=None, scope=None, actions=None, dashboard=None,
       cache_path=None, logger=None, *, min_backoff=1.0, max_backoff=30.0, metrics_every=5.0)
```

- `instance`: name on the Connection tab, default `hostname-pid`.
- `schema`: sent in every `hello`; with `None` the server keeps the schema it has. `scope`, `actions`
  and `dashboard` (a list of panels, or `{"panels": [...]}`) are merged into it, so they need it.
- `cache_path`: last values, written mode 0600 because it holds secrets.
- `logger`: defaults to `logging.getLogger("ayarclient")`.

`await client.start()` connects in the background and `await client.close()` stops; `async with`
does both. `await client.wait_ready(timeout)` waits for the first sync and returns `False` on timeout.
`client.state` is `State.CONNECTING`, `ONLINE` or `OFFLINE`, `client.rev` the last applied revision,
and `client.last_error` why the last connection failed.

Reconnects back off from 1 s to 30 s with up to 50% jitter and resume from the last revision. After
`key_revoked`, `app_deleted`, `schema_invalid` or a rejected key the client keeps retrying every
`max_backoff` seconds, and `last_error` is a `FatalError`.

## Reading

```python
client.get("prefix", "!")             # JSON types: str, int, float, bool, list, dict, None
client.values()
client.get_for("guild-1", "prefix")   # the scope's override, else the global value
client.values_for("guild-1")
client.overrides("guild-1")           # only that scope's overrides; overrides() for all
client.scopes_with_overrides()
```

Durations are Go duration strings; `parse_duration("1m30s")` returns a `timedelta`.

```python
@client.on_change
def changed(keys: list[str]) -> None: ...

@client.on_scope_change
async def scope_changed(scope: str, keys: list[str]) -> None: ...
```

Callbacks fire after a snapshot or change that altered something; the first sync reports every key.
A scope callback fires when that scope's overrides change, or when a global value it doesn't override
changes. Coroutines run as tasks; plain functions run inline, so keep them short.

## Writing

```python
rev = await client.set({"version": "1.8.2"})        # readonly fields allowed
await client.set_for("guild-1", {"prefix": "?"})    # None removes an override
await client.report_scopes([{"id": "123", "name": "My server"}])
```

`set` and `set_for` raise `SetError` (`.errors` maps key to reason) when the server refuses a value,
`OfflineError` when not connected, and `asyncio.TimeoutError` after `timeout` (10 s). `timedelta`
values are sent as duration strings. `report_scopes` also takes `(id, name)` tuples or bare ids; call
it again when the list changes.

## Actions

```python
@client.handle("restart")
async def restart(req) -> str:
    req.print("stopping")              # output shown under the run
    return f"restarted by {req.by}"    # the run's message; raise to fail the run
```

`req` has `action`, `scope`, `params` (validated by the server), `param(key, default)`, `by` and
`print()`. `client.handle("restart", fn)` works too, and `fn` may be sync. An action without a handler
is answered "this instance has no handler for ...".

## Stats

```python
client.gauge("players", 42)       # latest value is sent
client.count("commands")          # sum since the last send
client.count("bytes", 512)
await client.flush_metrics()
```

Samples are sent every 5 s while online; counts that couldn't be sent are kept. Names must match
`^[a-zA-Z_][a-zA-Z0-9_.:-]{0,63}$`.

## Tests

The tests run against a real server: set `AYAR_BIN`, or have Go installed and they build one.

```sh
AYAR_BIN=/path/to/ayar python -m unittest -v
```
