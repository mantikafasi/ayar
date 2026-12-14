---
name: ayar-integrate
description: Connect an app (a bot, a server, a script, a VPS host) to the Ayar settings dashboard at {{AYAR_URL}} so its settings get a web page, changes reach the app live, values can differ per server/host/tenant, buttons on the page run code in the app, and its numbers show up as charts with alerts. Use when asked to "add dashboard settings", "make this configurable from Ayar", "add a button to Ayar", "send stats to Ayar", or to wire any program or host into this dashboard.
---

# Connect an app to Ayar

This skill is for coding agents wiring an app into the Ayar dashboard at {{AYAR_URL}}. An app
describes its settings in a schema; Ayar renders a page from it, keeps a history of changes with
revert, and pushes every saved change to the app over a WebSocket. Optionally an app also gets
overrides per scope, action buttons, and a Stats tab with alert rules.

## App and key

An admin creates the app in the dashboard (New app) and copies its key, `ayk_<app>_...`, which is
shown once. With a personal API token (`ayu_...`, from Account & security) an admin can do it from a
script:

```sh
curl -X POST {{AYAR_URL}}/ui/api/apps -H "Authorization: Bearer $AYAR_TOKEN" \
  -H 'Content-Type: application/json' -d '{"slug":"my-bot","name":"My bot"}'
# {"slug":"my-bot","key":"ayk_my-bot_..."}
```

Pass the key to the app as `AYAR_KEY` (env var or secret store). Never commit it or log it.

## Pick a client

- Go: package `github.com/mantikafasi/ayar/ayarclient`, below.
- Python (asyncio): [python.md]({{AYAR_URL}}/skill/python.md).
- TypeScript on Node 22+, Bun or Deno: [node.md]({{AYAR_URL}}/skill/node.md).
- Another language, long-running process: the WebSocket protocol, [protocol.md]({{AYAR_URL}}/skill/protocol.md).
- Cron job or script: plain HTTP, [http-api.md]({{AYAR_URL}}/skill/http-api.md).
- A Linux host (config files, services, CPU and disk charts): install `ayar-agent` instead of writing
  code, [agent.md]({{AYAR_URL}}/skill/agent.md).

The Python and TypeScript SDKs are not published; install them from a checkout of the Ayar
repository. If you can't get one, speak the protocol directly.

## Steps

1. List the settings the app reads today from env vars, flags or config files. Tokens and webhook
   URLs become `secret` fields: the dashboard never shows them back and the server encrypts them.
2. Write the schema ([schema.md]({{AYAR_URL}}/skill/schema.md)). Prefer specific types (`duration`,
   `color`, `url`, `enum`, `int` with `min`/`max`/`unit`) so the page validates input, not the app.
3. Read settings from Ayar instead of the old source, and set the SDK's cache file so the app still
   starts when Ayar is down.
4. Apply changes without a restart where possible. Mark fields that need a restart with
   `"restart": true`.
5. Optional: a `scope` and `scoped` fields, if values differ per server, host or tenant.
6. Optional: `actions` for things people trigger by hand.
7. Optional: gauges and counters, plus a `dashboard` to lay out the charts
   ([metrics.md]({{AYAR_URL}}/skill/metrics.md)).
8. Check it: change a setting at {{AYAR_URL}} and watch the app apply it. The Connection tab lists
   connected instances and the revision each has applied.

## Go

```go
type Settings struct {
	Prefix   string        `ayar:"prefix" label:"Command prefix" default:"!" max_len:"5" required:"true" scoped:"true"`
	Volume   int           `ayar:"volume" default:"80" min:"0" max:"150" unit:"%" widget:"slider" scoped:"true"`
	Color    string        `ayar:"embed_color" type:"color" default:"#5865f2"`
	Cooldown time.Duration `ayar:"cooldown" default:"2s" max:"1h"`
	Automod  string        `ayar:"automod" options:"off,low,high" default:"low" widget:"segmented" section:"moderation"`
	LogChan  string        `ayar:"log_channel" section:"moderation" show_if:"automod=high"`
	Webhook  string        `ayar:"webhook" type:"secret"`
}

cli, err := ayarclient.Connect(ctx, ayarclient.Options{
	URL:       "{{AYAR_URL}}",
	Key:       os.Getenv("AYAR_KEY"),
	CacheFile: "ayar-cache.json",
	Dashboard: []ayarclient.Panel{{Title: "Players", Metric: "players", Type: "area"}},
	Scope:     &ayarclient.Scope{Label: "Server", Plural: "Servers"},
	Actions:   []ayarclient.Action{{ID: "resync", Label: "Resync commands", Confirm: "Resync now?"}},
})
if err != nil {
	return err
}
cli.Handle("resync", func(ctx context.Context, r *ayarclient.ActionRequest) (string, error) {
	return "done", nil
})
cfg := ayarclient.Bind[Settings](cli) // sends the schema and connects; register handlers first

_ = cfg.Get().Prefix        // latest global values, safe from any goroutine
_ = cfg.For(guildID).Prefix // values as one scope sees them
cfg.OnChange("automod", func(old, new any) {})
cli.Gauge("players", float64(n)) // sent every 5s
cli.Count("commands", 1)
```

Struct tags: `ayar` (key; default is the field name in snake_case, `-` skips), `label`, `help`,
`default`, `section`, `section_label`, `section_description`, `type`, `options`, `min`, `max`,
`step`, `min_len`, `max_len`, `pattern`, `max_items`, `required`, `restart`, `readonly`, `scoped`,
`widget`, `placeholder`, `unit`, `show_if:"key=value"`. Go types map to string, bool, ints, floats,
`time.Duration`, slices of those, `map[string]T` (a `map` field) and `json.RawMessage`; a `[]string`
with `options` is a `multiselect`.

Other calls: `cli.Set(ctx, key, value)`, `cli.SetMany(ctx, values)`, `cli.SetFor(ctx, scope, values)`
(nil removes an override), `cli.ReportScopes(ctx, []ayarclient.ScopeInfo{{ID: id, Name: name}})`,
`cli.OnScopeChange(func(scope string, keys []string) {})`, `cfg.Watch(func(old, new Settings) {})`,
`<-cli.Ready()` (first sync), `cli.FlushMetrics(ctx)`, `cli.Close()`. `Set` returns `*SetError` when
a value is refused.

Without a struct: `cli.StartWithSchema(schemaJSON)`, then `cli.Value(key)`, `cli.ValueFor(scope, key)`,
`cli.ValuesFor(scope)` (raw JSON) and `cli.OnChange(func(rev int64, keys []string) {})`, registered
before starting. `Options.Scope`, `Actions` and `Dashboard` are merged into that schema too.

The SDK reconnects with backoff (1s to 30s plus jitter), catches up from its last revision, and
writes the cache file (mode 0600, it holds secrets) after each change.

## Scopes

For one app serving many things that need their own values. Add `"scope": {"label": "Server",
"plural": "Servers"}` to the schema and mark fields, or whole sections, `"scoped": true`. The page
gets a tab named after the scope where people override fields; unset fields keep the global value.

- Report the scopes the app knows, with names, so people pick from a list: `ReportScopes` (Go),
  `report_scopes` (Python), `reportScopes` (TS), a `scopes` message, or `POST /v1/scopes`. Do it on
  start and whenever the list changes. Ids are 1-128 characters of `A-Z a-z 0-9 _ . : @ -`.
- Read resolved values per scope: `cfg.For(id)` or `cli.ValueFor(id, key)` (Go), `get_for` (Python),
  `getFor` (TS). Listen with `OnScopeChange`, `on_scope_change` or `onScopeChange`.
- The app can set overrides itself: `SetFor`, `set_for`, `setFor`; null removes one.

## Actions

Buttons on the app's page. The schema lists them ([schema.md#actions]({{AYAR_URL}}/skill/schema.md#actions));
the app registers a handler per id: `cli.Handle` (Go), `@ayar.handle(id)` (Python),
`ayar.handle(id, fn)` (TS). The handler gets the validated inputs, the scope for scoped actions and
who pressed it; it returns a short message and may print output (up to 16 KiB). An error, exception
or throw marks the run failed. A run ends `ok`, `error` or `timeout` (default 60s, at most 10m).
Keep handlers short: start long work in the background and return.

## Rules

- Field keys, action ids and app ids match `^[a-z][a-z0-9_-]{0,62}$`. Section ids are unique.
- The schema sent on connect replaces the stored one. New keys get their defaults; stored values
  that no longer fit are reset to the default, and the reset shows in History.
- An app may change its own settings (`set` on the socket, `POST /v1/settings`). Use that for values
  the app owns and mark those fields `"readonly": true` so people see them but can't edit them.
- Secrets reach the app in plain text. Don't log them; SDK cache files are written 0600.
- Access is per app: admins see everything; other users get view, edit or manage. Editing values and
  pressing actions needs edit; alert rules, the schema, the key and `"access": "manage"` actions
  need manage.
- Alert rules are set up by people in the dashboard, not by the app. Stable metric names make them
  easy to write.
