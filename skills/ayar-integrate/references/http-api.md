# HTTP API

Bodies and answers are JSON, bodies are limited to 1 MB, and errors are `{"error":"..."}`.

## App API: `Authorization: Bearer <app key>`

| Call | Body | Answer |
| --- | --- | --- |
| `GET /v1/settings` | | `{"rev":12,"values":{...},"scoped":{"scope-id":{"key":value}}}`, secrets included |
| `POST /v1/settings` | `{"values":{"key":value}}`; add `"scope":"id"` to set that scope's overrides (`null` removes one) | `{"rev":13}`, or 422 with `{"errors":{"key":"why"}}` |
| `PUT /v1/schema` | the schema | `{"changed":true}` |
| `POST /v1/metrics` | `{"points":[{"name":"cpu","value":12.5,"ts":1797260000000}]}`, `ts` optional (unix ms) | `{"stored":1}` |
| `POST /v1/scopes` | `{"scopes":[{"id":"guild-1","name":"My server"}]}` | `{"ok":true}` |

`X-Ayar-Actor: deploy-script` on `POST /v1/settings` names who made the change in History. Status
codes: 400 for a bad body or scope id, 401 for a wrong key, 409 when the app has no schema yet, 422
for values that fail the schema.

```sh
curl -s -H "Authorization: Bearer $AYAR_KEY" {{AYAR_URL}}/v1/settings
curl -s -X POST -H "Authorization: Bearer $AYAR_KEY" {{AYAR_URL}}/v1/metrics \
  -d '{"points":[{"name":"backup.seconds","value":42}]}'
curl -s -X POST -H "Authorization: Bearer $AYAR_KEY" {{AYAR_URL}}/v1/settings \
  -d '{"scope":"guild-1","values":{"prefix":"?"}}'
```

A cron job can read its settings this way at start; it won't see later changes, which need the
WebSocket. A setting's value for a scope is its entry in `scoped`, else the one in `values`. Actions
need a connected instance, so apps can't receive them over HTTP.

## Dashboard API: `Authorization: Bearer <personal token>`

Personal tokens (`ayu_...`) are made under Account & security. They act as that user, with the same
access, on `/ui/api`, but can't change passwords, passkeys or tokens. "Who" below is the access level
needed on the app.

| Call | Who | What |
| --- | --- | --- |
| `GET /ui/api/apps` | anyone | apps you can see, with your `access` |
| `POST /ui/api/apps` | admins | `{"slug","name","schema"?}` → `{"slug","key"}`; the key is shown once |
| `GET /ui/api/apps/{app}` | view | schema, values (no secrets), instances |
| `PATCH /ui/api/apps/{app}/values` | edit | `{"values":{...}}` → `{"rev"}` |
| `GET /ui/api/apps/{app}/history` | view | `?limit=50&before=<id>` |
| `POST /ui/api/apps/{app}/history/{id}/revert` | edit | undo one change |
| `GET /ui/api/apps/{app}/metrics` | view | series with latest values, and panels |
| `GET /ui/api/apps/{app}/metrics/query` | view | `?name=cpu&agg=avg&range=1h&points=120` → buckets `{ts, v}` |
| `PUT /ui/api/apps/{app}/schema` | manage | the schema |
| `POST /ui/api/apps/{app}/key` | manage | new key; the old one stops working |
| `DELETE /ui/api/apps/{app}` | manage | deletes the app |

### Scopes

| Call | Who | What |
| --- | --- | --- |
| `GET /ui/api/apps/{app}/scopes` | view | `[{id, name, added_by, created_at, seen_at, overrides, values, secrets_set}]`; secret values are `null`, times are unix seconds |
| `GET /ui/api/apps/{app}/scopes/{scope}` | view | one of those |
| `POST /ui/api/apps/{app}/scopes` | edit | `{"id","name"}` → 201 |
| `PATCH /ui/api/apps/{app}/scopes/{scope}` | edit | `{"name"?, "values"?}` → `{"rev"}`; `null` removes an override |
| `DELETE /ui/api/apps/{app}/scopes/{scope}` | edit | removes the scope and its overrides |

### Actions

| Call | Who | What |
| --- | --- | --- |
| `POST /ui/api/apps/{app}/actions/{action}` | edit, or manage for `"access": "manage"` | `{"params":{...},"scope"?}` → 202 with the run, still `running`. 409 if no instance is connected, 404 for an unknown action, 422 for bad inputs, 400 when a scoped action has no valid scope |
| `GET /ui/api/apps/{app}/runs` | view | `?limit=30` (at most 200), newest first |

A run is `{id, action, label, scope, params, actor, status, message, results, started_at, finished_at}`
with times in unix seconds. `status` is `running`, `ok`, `error` or `timeout`; `results` has one
`{instance, ok, message, output, at}` per instance that answered. Poll `runs`, or listen on
`/ui/events`, for the outcome.

### Alerts and notification channels

| Call | Who | What |
| --- | --- | --- |
| `GET /ui/api/apps/{app}/alerts` | view | the app's rules |
| `POST /ui/api/apps/{app}/alerts` | manage | a rule → 201 |
| `PATCH /ui/api/apps/{app}/alerts/{id}` | manage | some of a rule's fields; resets it to `ok` |
| `DELETE /ui/api/apps/{app}/alerts/{id}` | manage | |
| `GET /ui/api/apps/{app}/alerts/events` | view | `?limit=50` → `[{id, rule_id, rule_name, state, value, message, sent, at}]`, newest first |
| `GET /ui/api/channels` | anyone | `[{id, name, kind}]` |
| `GET /ui/api/admin/channels` | admins | `[{id, name, kind, target, created_at}]`; `target` shows only `scheme://host/…` |
| `POST /ui/api/admin/channels` | admins | `{"name","kind","url"}` → 201; `kind` is `discord`, `slack` or `webhook` |
| `PATCH /ui/api/admin/channels/{id}` | admins | `{"name"?, "url"?}` |
| `DELETE /ui/api/admin/channels/{id}` | admins | also removes it from rules |
| `POST /ui/api/admin/channels/{id}/test` | admins | sends a test message; 502 with the reason on failure |

A rule:

```json
{"name": "Disk almost full", "kind": "metric", "metric": "disk_used_percent_root", "agg": "last",
 "op": ">", "threshold": 90, "for_secs": 300, "channels": [1], "enabled": true}
```

- `"kind": "metric"`: every 30 s, `agg` (`avg`, `max`, `min`, `sum`, `last`) of the metric's samples
  over the last `for_secs` (default 300, window at least 60) is compared with `threshold` by `op`
  (`>`, `>=`, `<`, `<=`, `==`). No samples in the window means not firing.
- `"kind": "offline"`: no connected instance for `for_secs` (default 120). No `metric`.
- Rules also carry `state` (`ok` or `firing`), `state_since`, `last_value` and `last_eval`, with times
  as RFC 3339 strings. Each change of state is an event and a message to the rule's channels; a
  `webhook` channel receives `{"app","rule","state","value","threshold","message","at"}`.

### Backup

`GET /ui/api/admin/backup` (admins) downloads a consistent copy of the database,
`ayar-backup-YYYYMMDD-HHMMSS.db`. It doesn't include the server's secret key.
