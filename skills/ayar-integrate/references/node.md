# TypeScript and Node

Use the SDK in the Ayar repository: `sdk/ts`, package `@ayar/client`. It handles the whole protocol,
including catch-up after reconnects, the offline cache, scopes, actions and metrics. No runtime
dependencies; runs on Node 22+ (built-in `WebSocket`), Bun and Deno. On older Node, pass a
`webSocket` factory for the `ws` package (see `sdk/ts/README.md`).

```sh
cd /path/to/ayar/sdk/ts && npm i -D typescript && npm run build   # builds dist/
cd /path/to/your-app && npm install /path/to/ayar/sdk/ts
```

The full API is in `sdk/ts/README.md`; `sdk/ts/examples/bot.ts` is a complete example.

## Minimal app

```ts
import { Client, type Schema } from "@ayar/client";

const schema: Schema = {
  sections: [{ id: "general", label: "General", fields: [
    { key: "prefix", type: "string", label: "Command prefix", default: "!", max_len: 5 },
    { key: "volume", type: "int", default: 80, min: 0, max: 150, unit: "%", widget: "slider" },
    { key: "token", type: "secret", label: "Bot token" },
  ] }],
};

const ayar = new Client({
  url: process.env.AYAR_URL ?? "{{AYAR_URL}}",
  key: process.env.AYAR_KEY!,
  schema,
  cachePath: "ayar-cache.json",   // mode 0600, holds secrets; lets the app start while ayar is down
});
ayar.onChange((keys) => console.log("changed:", keys));
ayar.start();
await ayar.ready(10_000).catch(() => console.warn("ayar unreachable, using cached values"));

const prefix = ayar.get<string>("prefix", "!");
```

## Scopes

```ts
const ayar = new Client({ ..., scope: { label: "Server", plural: "Servers" } });

await ayar.reportScopes(guilds.map((g) => ({ id: g.id, name: g.name })));  // once online
ayar.getFor<number>("123", "volume");          // the override, else the global value
ayar.valuesFor("123");
await ayar.setFor("123", { volume: null });     // set an override, or remove it with null
ayar.onScopeChange((scope, keys) => {});
```

## Actions

```ts
const ayar = new Client({ ..., actions: [
  { id: "restart", label: "Restart", confirm: "Restart the bot?", danger: true },
  { id: "say", scoped: true, fields: [{ key: "text", type: "string", required: true }] },
] });

ayar.handle("restart", async (req) => {
  req.print("stopping\n");          // output shown under the run
  return `restarted by ${req.by}`;  // the run's message; throw to fail the run
});
ayar.handle("say", (req) => `${req.scope} said ${req.param<string>("text")}`);
```

## Metrics

`ayar.gauge("mem.mb", process.memoryUsage().rss / 1e6)` and `ayar.count("commands.run")` are sent
every 5 s; `flushMetrics()` sends now and `close()` sends what is pending. Pass
`dashboard: [{ title: "Commands", metric: "commands.run", type: "bar", agg: "sum" }]` to lay out the
Stats tab.

## Setting values from the app

`await ayar.set({ version: "1.8.2" })` resolves with the new revision. It throws `SetError` (`errors`
per key) when a value is refused and `OfflineError` when not connected. Mark such fields
`readonly: true`.
