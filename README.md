# Ayar

Ayar is a self-hosted settings dashboard: apps declare their settings, Ayar renders a page for each
app, and apps get changes over a WebSocket as soon as someone saves.

It is one Go binary with SQLite storage and the Svelte dashboard embedded. SDKs for Go, Python and
TypeScript are in this repository, and `ayar-agent` connects a Linux host without writing code.

## Quick start

With Docker (the image is `ghcr.io/mantikafasi/ayar`, built for amd64 and arm64):

```sh
docker compose up -d                                  # http://localhost:8080
docker compose exec ayar ayar admin create manti      # asks for a password (8+ characters)
```

Use `docker compose up -d --build` to build the image from this checkout instead.

Data lives in the `ayar-data` volume at `/data`, including the secret key (`/data/secret.key`); keep a
copy of it outside the volume. Set `AYAR_PUBLIC_URL` in `docker-compose.yml` to the address people and
apps use. Apps in the same compose project can reach the server at `http://ayar:8080`.

From a release: download the archive for your platform from the
[releases page](https://github.com/mantikafasi/ayar/releases). It has `ayar`, `ayar-agent`, an example
config and the agent's systemd unit.

```sh
./ayar admin create manti
./ayar serve                    # http://127.0.0.1:8080, data in ./data
```

From source (Go 1.26+; Node 22 only if you rebuild the dashboard, since `web/dist` is checked in):

```sh
go build -o ayar ./cmd/ayar     # or `make build`, which rebuilds the dashboard first
./ayar admin create manti
./ayar serve                    # http://127.0.0.1:8080, data in ./data
```

Sign in, press New app and copy the API key (`ayk_...`); it is shown once. To try it with the sample
bot, which reads chat lines from stdin when `DISCORD_TOKEN` is not set:

```sh
cd examples/discord-bot
AYAR_URL=http://127.0.0.1:8080 AYAR_KEY=ayk_music-bot_... go run .
!ping        # pong; now set "Command prefix" to ? in the dashboard and save
?ping        # pong
```

## Go example

```go
type Settings struct {
	Prefix   string        `ayar:"prefix" label:"Command prefix" default:"!" max_len:"5"`
	Cooldown time.Duration `ayar:"cooldown" default:"2s"`
	Automod  string        `ayar:"automod" options:"off,low,high" default:"low" section:"moderation"`
	Webhook  string        `ayar:"webhook" type:"secret"`
}

cli, err := ayarclient.Connect(ctx, ayarclient.Options{
	URL:       "https://settings.example.com",
	Key:       os.Getenv("AYAR_KEY"),
	CacheFile: "ayar-cache.json",
})
if err != nil {
	log.Fatal(err)
}
cfg := ayarclient.Bind[Settings](cli) // sends the schema and connects

// Get returns the latest values and is safe to call from any goroutine.
log.Println("prefix is", cfg.Get().Prefix)
cfg.OnChange("automod", func(old, new any) { log.Println("automod:", new) })
cli.Count("commands", 1) // shows up on the Stats tab
```

The package is `github.com/mantikafasi/ayar/ayarclient`. The full list of struct tags and the
schema-document API (`StartWithSchema`, `Value`, `ValueFor`) are in the
[integration skill](skills/ayar-integrate/SKILL.md).

## Features

- Setting pages built from a JSON schema: 17 types (string, int, duration, color, enum, map, ...) and widgets.
- Live updates over WebSocket, with catch-up from the last applied revision after a reconnect.
- An offline cache in every SDK, so apps start while the server is down.
- History of every change with who made it, and revert.
- Overrides per scope (a Discord server, a host, a tenant), set in the dashboard or by the app.
- Action buttons that run code in the app, with inputs and output shown on the page.
- A Stats tab with charts of numbers the app sends.
- Alert rules on metrics or on the app going offline, sent to Discord, Slack or a webhook.
- Users with view, edit or manage access per app; admins see everything.
- Passkey sign-in and personal API tokens.
- Secret settings encrypted at rest, and never sent to the browser.
- Online backups, scheduled backups and offline restore.

## Configuration

Settings come from `ayar.toml` in the working directory (or `ayar serve -config <file>`, see
[ayar.example.toml](ayar.example.toml)) and from environment variables, which win.

| Env var | Default | |
| --- | --- | --- |
| `AYAR_LISTEN` | `127.0.0.1:8080` | listen address (`0.0.0.0:8080` in the Docker image) |
| `AYAR_DATA_DIR` | `data` | holds `ayar.db`, `secret.key` and `backups/` |
| `AYAR_PUBLIC_URL` | | the address people open; used for passkeys, connection snippets and `/skill.md` |
| `AYAR_HISTORY_DAYS` | `90` | how long the change history is kept |
| `AYAR_METRICS_DAYS` | `30` | how long Stats samples are kept |
| `AYAR_TRUST_PROXY` | `false` | take the client IP from `X-Forwarded-For` |
| `AYAR_SECURE_COOKIE` | `false` | mark cookies Secure; set when served over HTTPS |
| `AYAR_SECRET_KEY` | | 32-byte key for secrets, base64 or hex (`ayar keygen` makes one) |
| `AYAR_SECRET_KEY_FILE` | | file holding that key; it must exist |
| `AYAR_BACKUP_EVERY` | off | scheduled backups, e.g. `24h` (at least `1m`) |
| `AYAR_BACKUP_KEEP` | `7` | scheduled backups kept |

Put Caddy or another TLS proxy in front for HTTPS, and set `AYAR_SECURE_COOKIE` and
`AYAR_TRUST_PROXY` when you do.

Passkeys only work over HTTPS or on `localhost` (not an IP address such as `127.0.0.1`), and they are
bound to the host name, so set `AYAR_PUBLIC_URL` to the address people open. Passwords keep working
alongside passkeys.

### Secret key and backups

Secret settings and notification channel URLs are encrypted with AES-256-GCM. The key is taken from
`AYAR_SECRET_KEY`, else `AYAR_SECRET_KEY_FILE`, else `<data_dir>/secret.key`, which is created (mode
0600) on first start. Apps still receive secrets in plain text over their authenticated connection.

The key is not in any backup. Keep a copy somewhere else: without it, stored secrets can't be read.
The server refuses to start with a key that doesn't open the stored secrets, and won't make a new key
while encrypted values exist.

Backups are consistent copies of the SQLite database, written mode 0600, and safe to take while the
server runs: `ayar backup [-force] <file>`, the Backup page in the dashboard (admins), or
`AYAR_BACKUP_EVERY`, which writes to `<data_dir>/backups/`. To restore, stop the server, put the key the
backup was made with in place, and run:

```sh
./ayar restore data/backups/ayar-20261214-030000.db
```

The current database is moved aside to `ayar.db.before-restore-<time>`. With Docker:
`docker compose stop ayar`, `docker compose run --rm ayar restore /data/backups/<file>`,
`docker compose start ayar`.

## Commands

```
ayar serve [-config ayar.toml]   run the server
ayar admin create <username>     make an admin login (asks for a password)
ayar admin passwd <username>     change a password
ayar get [key]                   print an app's settings (needs AYAR_URL and AYAR_KEY)
ayar set <key> <value>           change one setting (JSON if it parses, else plain text)
ayar keygen                      print a new secret key
ayar backup [-force] <file>      copy the database while the server runs
ayar restore <file>              replace the database with a backup (server stopped)
ayar healthcheck                 exit 0 if the local server answers /healthz
```

## Users and API

`ayar admin create` makes an admin; admins see every app and manage users, notification channels and
backups. Other users see only the apps they are given, at one of three levels: view (read only), edit
(change settings and overrides, revert, press action buttons) or manage (also the key, schema, alert
rules and deleting the app).

Apps authenticate with `Authorization: Bearer ayk_...`:

- `GET /v1/ws`, WebSocket, subprotocol `ayar.v1`
- `GET /v1/settings`, `POST /v1/settings`, `PUT /v1/schema`, `POST /v1/metrics`, `POST /v1/scopes`

Personal API tokens (`ayu_...`, made under Account & security) call the dashboard API under
`/ui/api/` as that user, with that user's access. They can't change passwords, passkeys or tokens.

The protocol and both APIs are documented in
[skills/ayar-integrate/references](skills/ayar-integrate/references/). The server also serves that
skill at `/skill.md` and `/skill/<name>.md` with its own address filled in, so a coding agent can be
pointed at `https://settings.example.com/skill.md` to wire an app in.

## Other docs

- [cmd/ayar-agent/README.md](cmd/ayar-agent/README.md): host agent with hooks, actions and host metrics
- [sdk/python/README.md](sdk/python/README.md): Python SDK (asyncio)
- [sdk/ts/README.md](sdk/ts/README.md): TypeScript SDK (Node 22+, Bun, Deno)
- [skills/ayar-integrate/references/schema.md](skills/ayar-integrate/references/schema.md): schema reference

## Development

```sh
go test -race ./...
cd sdk/python && AYAR_BIN=/path/to/ayar python -m unittest -v
cd sdk/ts && npm test                    # needs tsc; builds the server unless AYAR_BIN is set
cd web && npm ci && npm run build:demo   # web/dist-demo/demo.html: the dashboard with a fake server
```

The demo signs in as `manti` / `demo1234`.

Schemas accept `validate: "app"`, but it isn't enforced yet.
