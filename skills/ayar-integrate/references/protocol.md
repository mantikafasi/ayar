# WebSocket protocol `ayar.v1`

Connect to `/v1/ws` on {{AYAR_URL}} (`ws://` for an http address, `wss://` for https) with the header
`Authorization: Bearer <app key>` and subprotocol `ayar.v1`. A missing or wrong key gets HTTP 401
before the upgrade. Browsers can't set that header and must never hold an app key, so connect from a
server.

Every message is one JSON object with a `t` field. The server pings every 30 s and drops a client
that doesn't answer; most WebSocket libraries answer pings for you.

## Session

1. The app sends `hello` within 10 s of connecting:
   ```json
   {"t":"hello","last_rev":0,"schema":{...},"sdk":"python/0.1","instance":"worker-1"}
   ```
   - `last_rev`: the last revision the app applied, 0 if none. Store it with your cache.
   - `schema`: the full schema. Sending it every time is simplest. Alternatively send `schema_hash`
     from an earlier session; if the server doesn't know it, it sends `error` `schema_needed`, and
     you reconnect with the full schema.
   - `instance`: a name for this process, shown on the Connection tab.
2. The server sends `snapshot` (all values) or `changes` (what changed since `last_rev`), then
   `ready`:
   ```json
   {"t":"snapshot","rev":12,"values":{"prefix":"!","volume":80},"scoped":{"guild-1":{"prefix":"?"}}}
   {"t":"ready","rev":12}
   ```
   A snapshot replaces everything you hold, overrides included. `scoped` (scope → key → value) is
   present only when the schema has a `scope` and something is overridden.
3. Each save in the dashboard then arrives as `changes`:
   ```json
   {"t":"changes","rev":13,"from":12,"items":[{"key":"prefix","value":"?"}],"by":"manti"}
   ```
   Apply items only when `from` equals your current revision. Otherwise you missed something:
   reconnect with your `last_rev` and the server catches you up. An item with a `scope` is an
   override for that scope, and a `null` value means the override was removed:
   ```json
   {"t":"changes","rev":14,"from":13,"items":[{"scope":"guild-1","key":"volume","value":40}],"by":"manti"}
   {"t":"changes","rev":15,"from":14,"items":[{"scope":"guild-1","key":"volume","value":null}],"by":"manti"}
   ```
   A setting's value for a scope is its override if there is one, else the global value.
4. After applying a `snapshot` or `changes`, send `ack`. Values the app can't use may be rejected
   per key; the dashboard shows the reason:
   ```json
   {"t":"ack","rev":13}
   {"t":"ack","rev":13,"rejected":{"log_channel":"channel not found"}}
   ```

Secret values are sent to the app in plain text.

## Setting values from the app

```json
{"t":"set","id":"1","values":{"version":"1.8.2"}}
{"t":"set","id":"2","scope":"guild-1","values":{"prefix":"?","volume":null}}
```

With `scope`, the values are overrides for that scope and `null` removes one; only `scoped` fields can
be overridden. Apps may set `readonly` fields. The answer carries the same `id`:

```json
{"t":"set_result","id":"1","rev":14}
{"t":"set_result","id":"1","errors":{"version":"must be at most 32 characters"}}
{"t":"set_result","id":"2","message":"..."}
```

`message` is for failures not tied to one key, such as an invalid scope id. A successful set also
comes back as a normal `changes` message.

## Scopes

```json
{"t":"scopes","scopes":[{"id":"guild-1","name":"My server"},{"id":"guild-2","name":"Test server"}]}
```

Tells the dashboard which scopes exist and their names. Send it after `ready` and whenever the list
changes. At most 1000 per message; ids are 1-128 characters of `A-Z a-z 0-9 _ . : @ -`, names up to
200 characters. Known scopes get their names updated. No answer unless it is invalid (`error`
`bad_message`).

## Actions

When someone presses an action button, each targeted instance gets:

```json
{"t":"action","id":"17","action":"say","params":{"text":"hi"},"scope":"guild-1","by":"manti"}
```

`params` are already validated against the action's `fields`, with defaults filled in; `scope` is set
only for `scoped` actions. Answer with the same `id`:

```json
{"t":"action_result","id":"17","ok":true,"message":"said hi","output":"optional longer text\n"}
{"t":"action_result","id":"17","ok":false,"message":"channel not found"}
```

`message` is cut at 1000 bytes and `output` at 16 KiB. Answer within the action's `timeout` (60 s by
default) or the run ends as `timeout`; if the instance disconnects first, its part fails. Answer
unknown action ids with `"ok":false` so the run doesn't wait for the timeout. Run actions
concurrently instead of blocking the read loop.

## Metrics

```json
{"t":"metrics","points":[{"name":"players","value":42},{"name":"commands","value":3,"ts":1797260000000}]}
```

`ts` is unix milliseconds; leave it out for now. At most 1000 points per message; names match
`^[a-zA-Z_][a-zA-Z0-9_.:-]{0,63}$`. No answer unless it is invalid (`error` `bad_message`).

## Errors

`{"t":"error","code":"...","message":"..."}`

| Code | Meaning | What to do |
| --- | --- | --- |
| `key_revoked` | the key was replaced; the socket closes | stop and get the new key; don't retry in a tight loop |
| `app_deleted` | the app was deleted; the socket closes | stop |
| `schema_invalid` | `message` says what is wrong; the socket closes | fix the schema; don't retry in a tight loop |
| `schema_needed` | the server doesn't know your `schema_hash` | reconnect with the full `schema` |
| `bad_message` | a message didn't parse or was out of place | fix the message |

## Reconnecting

Reconnect with backoff, for example 1 s doubling to 30 s plus jitter, and send your `last_rev` so you
get only what you missed. If the server is unreachable at startup, run with the cached values.
