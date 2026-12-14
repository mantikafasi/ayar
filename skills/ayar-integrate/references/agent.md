# ayar-agent: connect a Linux host

For a server there is no code to write. `ayar-agent` (in the Ayar repository under `cmd/ayar-agent`)
runs as a systemd service and connects the host to {{AYAR_URL}} as an app. Its manual is
`cmd/ayar-agent/README.md`.

It gives the host a settings page described in its local JSON config, hooks that run local commands
when settings change (values in `AYAR_<KEY>` env vars), action buttons that run local commands and
show their output, and host metrics every 15 s with a ready-made Stats tab: `cpu_percent`,
`mem_used_percent`, `swap_used_percent`, `load1`, `disk_used_percent_<mount>`, `net_rx_bytes_per_s`,
`net_tx_bytes_per_s`, `uptime_hours`. Good alert rules: `disk_used_percent_root` `last` `>` `90` over
300 s, and an offline rule.

## Security model

Keep it intact. Everything the agent can run is in its config file on the host; the dashboard only
sends values and action ids. Commands are argv lists with an absolute program path, run without a
shell and with a minimal environment that never includes the API key. Secret settings reach a hook
only if the hook lists them in `secrets`; actions never get secrets. The agent refuses a config file
or folder that group or others can write. In hook scripts, quote every `$AYAR_...` variable and never
`eval` one.

## Install

```sh
go build -o ayar-agent ./cmd/ayar-agent                  # in the ayar repository; no cgo
install -m 0755 ayar-agent /usr/local/bin/ayar-agent
install -d -m 0755 /etc/ayar-agent
install -m 0600 agent.json /etc/ayar-agent/agent.json    # from cmd/ayar-agent/agent.example.json
install -m 0600 /dev/stdin /etc/ayar-agent/key <<< 'ayk_web-1_...'
ayar-agent check -config /etc/ayar-agent/agent.json
install -m 0644 cmd/ayar-agent/ayar-agent.service /etc/systemd/system/
systemctl daemon-reload && systemctl enable --now ayar-agent
```

Create one app per host in the dashboard and put its key in the key file.

## Config

```json
{
  "url": "{{AYAR_URL}}",
  "key_file": "/etc/ayar-agent/key",
  "cache_path": "/var/lib/ayar-agent/cache.json",
  "schema": {"sections": [{"id": "nginx", "label": "Web server", "fields": [
    {"key": "server_name", "type": "string", "default": "example.com"},
    {"key": "gzip", "type": "bool", "default": true}
  ]}]},
  "hooks": [
    {"name": "nginx", "keys": ["server_name", "gzip"], "run": ["/etc/ayar-agent/hooks/nginx.sh"],
     "timeout": "30s", "on_start": true}
  ],
  "actions": [
    {"id": "nginx-test", "label": "Test nginx config", "run": ["/usr/sbin/nginx", "-t"], "timeout": "15s"},
    {"id": "restart-app", "label": "Restart app", "confirm": "Restart?", "danger": true, "access": "manage",
     "run": ["/usr/bin/systemctl", "restart", "myapp.service"]}
  ],
  "metrics": {"every": "15s", "mounts": ["/"]}
}
```

- `schema` holds sections and an optional `dashboard`. `scope` isn't supported, and actions go in the
  top-level `actions` list, each with its `run` command.
- A hook never runs twice at once; changes during a run are merged into one more run. `AYAR_CHANGED`,
  `AYAR_TRIGGER` (`change` or `start`) and `AYAR_HOOK` tell the script why it runs.
- Action inputs (`fields`) arrive as `AYAR_PARAM_<NAME>`, never as arguments. Exit 0 is success, and
  the first 16 KiB of output is shown in the dashboard. Action timeouts default to 60 s, at most 9 m.
- Run `ayar-agent check` after every config change; it validates the schema the way the server does.
