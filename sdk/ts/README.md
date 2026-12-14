# @ayar/client

TypeScript client for Ayar: live settings, per-scope overrides, action handlers and metrics over the
`ayar.v1` WebSocket protocol, with reconnects and an offline cache. No runtime dependencies. Runs on
Node 22+ (built-in `WebSocket` and `fetch`), Bun and Deno; the cache file needs `node:fs` and is
skipped where that is missing.

```sh
npm run build        # tsc -> dist/; needs TypeScript (npm i -D typescript)
npm test             # runs against a real server: needs Go, or AYAR_BIN=/path/to/ayar
npm install /path/to/ayar/sdk/ts    # from your app
```

```ts
import { Client } from "@ayar/client";

const client = new Client({
  url: "https://settings.example.com",   // or wss://host/v1/ws
  key: process.env.AYAR_KEY!,
  schema: {
    sections: [{
      id: "general", label: "General",
      fields: [
        { key: "prefix", type: "string", default: "!", max_len: 5 },
        { key: "volume", type: "int", default: 80, min: 0, max: 150 },
      ],
    }],
  },
  cachePath: "ayar-cache.json",
});

client.start();
await client.ready(10_000);      // rejects with TimeoutError after 10 s

const prefix = client.get<string>("prefix");
client.onChange((keys) => console.log("changed:", keys));

await client.close();
```

The schema format is in [schema.md](../../skills/ayar-integrate/references/schema.md). Without a
`schema` the server keeps the one it has.

## Options

| Option | |
| --- | --- |
| `url`, `key` | server address and app key (required) |
| `instance` | name on the Connection tab, default `hostname-pid` |
| `schema` | sent in every `hello` |
| `scope`, `actions`, `dashboard` | merged into `schema` before sending, so they need it |
| `cachePath` | last values, overrides and revision; mode 0600, holds secrets in plain text |
| `logger` | `{info, warn, error, debug?}`, default `console` |
| `minBackoffMs`, `maxBackoffMs` | reconnect delay, default 1000 doubling to 30000, plus up to 50% jitter |
| `metricsEveryMs` | default 5000 |
| `setTimeoutMs` | how long `set`/`setFor` wait, default 10000 |
| `webSocket` | WebSocket factory, e.g. for the `ws` package on older Node |

```ts
import WS from "ws";
new Client({ ..., webSocket: (url, o) => new WS(url, o.protocols, { headers: o.headers }) as any });
```

## Reading and listening

| Call | |
| --- | --- |
| `get<T>(key, def?)` | the value, else `def`, else the schema default |
| `values()` | a copy of every value |
| `getFor<T>(scope, key, def?)` | the scope's override, else the global value |
| `valuesFor(scope)` | every value as that scope sees it |
| `overrides(scope?)` | one scope's overrides, or all of them |
| `scopesWithOverrides()` | scopes that override anything |
| `rev`, `state` | last applied revision; `"connecting"`, `"online"` or `"offline"` |

Values come from the cache file until the first sync.

```ts
const off = client.onChange((keys) => {});           // global keys changed in one revision
client.onScopeChange((scope, keys) => {});           // what that scope sees changed
client.onStateChange((state) => {});
off();                                               // every on* returns an unsubscribe
```

`onScopeChange` fires when a scope's overrides change, or when a global value it doesn't override
changes.

## Writing

```ts
await client.set({ version: "1.8.2" });            // resolves with the new revision
await client.setFor("guild-1", { volume: 40 });
await client.setFor("guild-1", { volume: null });  // remove the override
await client.reportScopes([{ id: "guild-1", name: "My server" }]);
```

`set` and `setFor` throw `OfflineError` when not connected and `SetError` (with `errors` per key) when
a value is refused. `reportScopes` sends in chunks of 500; call it again when the list changes.

## Actions

```ts
const client = new Client({ ..., actions: [
  { id: "restart", label: "Restart", danger: true, confirm: "Restart the bot?" },
  { id: "say", scoped: true, fields: [{ key: "text", type: "string", required: true }] },
] });

client.handle("restart", async (req) => {
  req.print("stopping\n");          // output shown under the run
  return `restarted by ${req.by}`;  // the run's message; throw to fail the run
});
client.handle("say", (req) => `${req.scope} said ${req.param<string>("text")}`);
```

An action without a handler is answered "this instance has no handler for ...".

## Metrics

```ts
client.gauge("mem.mb", process.memoryUsage().rss / 1e6);  // latest value is sent
client.count("commands.run");                             // sum since the last send
```

Samples are sent every 5 s while online and kept while offline. `flushMetrics()` sends now and
`close()` sends what is pending.

## Reconnecting

Reconnects use jittered exponential backoff and resume from the last revision; a revision gap
reconnects at once. After a rejected key, `key_revoked`, `schema_invalid` or `app_deleted`, retries
slow to `maxBackoffMs`.

## Example

[examples/bot.ts](examples/bot.ts) is a stdin chat bot with scoped settings, actions and metrics:

```sh
npm run build
AYAR_URL=http://127.0.0.1:8080 AYAR_KEY=ayk_music-bot_... node examples/bot.ts   # Node 22.18+
```
