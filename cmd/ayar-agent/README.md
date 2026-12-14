# ayar-agent

ayar-agent connects a Linux host to Ayar as an app. From one JSON config file it gives the host a
settings page, runs local commands (hooks) when settings change, adds action buttons that run local
commands, and reports host metrics every 15 seconds with a ready-made Stats tab.

## Security model

The dashboard can't add or change a command. Everything the agent can run is in its local config;
the dashboard only sends setting values and action ids.

- Commands are argv lists with an absolute program path, run without a shell. A value like
  `$(rm -rf /)` arrives as a literal string in an environment variable.
- Values are checked against the local schema before a hook sees them, and action inputs against the
  action's fields. Unknown action ids and unknown inputs are refused.
- Commands get a minimal environment: `PATH`, `HOME`, `USER`, `LOGNAME`, `LANG`, `LANGUAGE`, `LC_ALL`,
  `LC_CTYPE`, `LC_MESSAGES`, `TZ` and `TMPDIR`, plus the `AYAR_*` variables below. The API key is
  never passed on.
- Secret settings reach a hook only if the hook lists them in `secrets`. Actions never get secrets.
- The agent refuses to start if the config file or its folder is writable by group or others, or
  owned by anyone but root or the agent's user. `ayar-agent check` also warns about hook and action
  programs other users can write, and about a readable key file.

Anyone with edit access to the host's app can change values and press buttons, so write hook scripts
that treat every value as untrusted: quote variables (`"$AYAR_SERVER_NAME"`) and never `eval` them.

## Install

```sh
go build -ldflags "-X github.com/mantikafasi/ayar/internal/agent.Version=1.0.0" -o ayar-agent ./cmd/ayar-agent
install -m 0755 ayar-agent /usr/local/bin/ayar-agent
install -d -m 0755 /etc/ayar-agent
install -m 0600 agent.json /etc/ayar-agent/agent.json       # start from agent.example.json
install -m 0600 /dev/stdin /etc/ayar-agent/key <<< 'ayk_web-1_...'
ayar-agent check -config /etc/ayar-agent/agent.json
install -m 0644 cmd/ayar-agent/ayar-agent.service /etc/systemd/system/
systemctl daemon-reload && systemctl enable --now ayar-agent
```

Create one app per host in the dashboard and put its key in the key file. The agent sends its schema
on every connect, so the page appears as soon as it connects.

```
ayar-agent run   [-config FILE] [-debug]   connect and run until SIGTERM or SIGINT
ayar-agent check [-config FILE]            validate the config, exit 0 or 1
ayar-agent version
```

The config path defaults to `/etc/ayar-agent/agent.json`. Run `check` after every config change; it
validates the schema the same way the server does.

## Config

JSON; see [agent.example.json](agent.example.json). Unknown fields are errors.

| Field | |
| --- | --- |
| `url` | the dashboard, e.g. `https://settings.example.com` (a `wss://.../v1/ws` URL works too) |
| `key_file`, `key` | the app's API key; the `AYAR_KEY` env var wins over both. Prefer `key_file`, mode 0600 |
| `instance` | name on the Connection tab; defaults to the hostname |
| `cache_path` | last values (mode 0600, holds secrets), e.g. `/var/lib/ayar-agent/cache.json`; lets the agent start while the dashboard is down and catch up afterwards |
| `schema` | `{"sections": [...]}` as in any app schema, optionally with a `dashboard`; `scope` and `actions` are not allowed here |
| `hooks` | commands run when settings change |
| `actions` | buttons |
| `metrics` | `{"enabled": true, "every": "15s", "mounts": ["/"]}` (the defaults; `every` at least 5s) |

Durations are strings like `"30s"` or a number of seconds.

### Hooks

```json
{"name": "nginx", "keys": ["server_name", "gzip"], "run": ["/etc/ayar-agent/hooks/nginx.sh"],
 "timeout": "30s", "dir": "/etc/nginx", "secrets": [], "on_start": true}
```

A hook runs `run` when any of `keys` changes. `timeout` (default 60s, at most 1h) kills the command
and everything it started; `dir` is the working directory. A hook never runs twice at once: changes
that arrive during a run are merged into one more run. `on_start` also runs it after the first sync;
with a `cache_path`, hooks whose keys changed while the agent was stopped run then too. Output (first
16 KiB) and the exit status go to the journal.

| Variable | |
| --- | --- |
| `AYAR_<KEY>` | every setting; the key uppercased, anything but letters and digits as `_` (`max-body` → `AYAR_MAX_BODY`). Strings as is, numbers and bools as written, lists and maps as compact JSON, unset as empty. Secrets only if listed in `secrets` |
| `AYAR_CHANGED` | the hook's keys that changed, comma separated |
| `AYAR_TRIGGER` | `change` or `start` |
| `AYAR_HOOK` | the hook's name |

Two keys that map to the same variable, or a key that would collide with `AYAR_CHANGED`,
`AYAR_TRIGGER`, `AYAR_HOOK`, `AYAR_ACTION`, `AYAR_BY` or `AYAR_PARAM_*`, are config errors.

```sh
#!/bin/sh
# /etc/ayar-agent/hooks/nginx.sh, owned by root, mode 0755
set -eu
tmp=$(mktemp)
{
  echo "server_name ${AYAR_SERVER_NAME};"
  [ "$AYAR_GZIP" = true ] && echo "gzip on;" || echo "gzip off;"
} > "$tmp"
install -m 0644 "$tmp" /etc/nginx/snippets/ayar.conf && rm -f "$tmp"
nginx -t && systemctl reload nginx
```

### Actions

```json
{"id": "restart-app", "label": "Restart app", "confirm": "Restart the app?", "danger": true,
 "access": "manage", "run": ["/usr/bin/systemctl", "restart", "myapp.service"], "timeout": "90s"}
```

Properties: `id` (lowercase, `-`, `_`), `label`, `help`, `confirm`, `danger`, `access` (`edit` by
default, or `manage`), `fields`, `run`, `timeout` (default 60s, at most 9m) and `dir`.

`fields` are inputs asked for when the button is pressed, shaped like setting fields. Each arrives as
`AYAR_PARAM_<NAME>`, never as a command argument. The command also gets the non-secret settings,
`AYAR_ACTION` and `AYAR_BY` (who pressed it). Exit 0 is success; anything else, or a timeout, fails
the run. The first 16 KiB of output is shown under the run. A second press while the action is still
running is answered "already running".

## Metrics

Read from `/proc` and `statfs` every `metrics.every`. Linux only; elsewhere set `"enabled": false`.

| Metric | |
| --- | --- |
| `cpu_percent` | busy CPU over the last interval, all cores |
| `mem_used_percent` | (MemTotal - MemAvailable) / MemTotal |
| `swap_used_percent` | 0 without swap |
| `load1` | 1-minute load average |
| `disk_used_percent_<mount>` | per `metrics.mounts`, like `df`: `/` → `_root`, `/var/lib` → `_var_lib` |
| `net_rx_bytes_per_s`, `net_tx_bytes_per_s` | all interfaces except `lo` |
| `uptime_hours` | |

Unless the schema has its own `dashboard`, the agent lays out the Stats tab with these. Useful alert
rules: `disk_used_percent_root` `last` `>` `90` over 300 s, `mem_used_percent` `avg` `>` `95`.

## systemd

[ayar-agent.service](ayar-agent.service) runs `ayar-agent check` before starting, restarts on crashes
but not on config errors, keeps the cache in `/var/lib/ayar-agent` (mode 0700) and stops hooks with the
agent. It runs as root because hooks usually write under `/etc` and reload services. It sets
`NoNewPrivileges`, `PrivateTmp`, read-only `/home` and the kernel, clock and hostname protections, but
leaves out `ProtectSystem` and `MemoryDenyWriteExecute` on purpose; adjust with
`systemctl edit ayar-agent`.
