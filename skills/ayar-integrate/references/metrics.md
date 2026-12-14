# Stats

Apps send numbers and the Stats tab charts them.

- Gauge: a value right now, such as memory in MB, queue length or players online. Send the current
  value every few seconds. Chart it with `agg: "avg"` (line) or `"last"` (stat, gauge).
- Counter: things that happen, such as commands run or errors. Send how many happened since the last
  send, not a running total. Chart it with `agg: "sum"` (per bucket) or `"rate"` (per second).

Send every 5 to 60 seconds, batching points. The server keeps points for `metrics_days` (30 by
default) and buckets them for charts, so sending more often than once a second only costs space.

Names match `^[a-zA-Z_][a-zA-Z0-9_.:-]{0,63}$`. Group with dots (`voice.players`, `net.in_kbps`) and
put the unit in the panel's `unit`, or in the name when it helps (`latency.ms`).

## Sending

The SDKs send the latest gauge value and the sum of counts every 5 s while online, and keep counts
that couldn't be sent.

```go
cli.Gauge("mem.mb", float64(m.Alloc)/1e6)
cli.Count("commands.run", 1) // interval is Options.MetricsEvery; FlushMetrics(ctx) sends now
```

```python
ayar.gauge("mem.mb", rss / 1e6)
ayar.count("commands.run")        # n defaults to 1; await ayar.flush_metrics() sends now
```

```ts
ayar.gauge("mem.mb", process.memoryUsage().rss / 1e6);
ayar.count("commands.run");       // flushMetrics() sends now
```

Without an SDK, send `{"t":"metrics","points":[{"name":"mem.mb","value":182}]}` on the WebSocket, or
`POST {{AYAR_URL}}/v1/metrics` with `{"points":[{"name":"mem.mb","value":182}]}` (a bare list is
refused). `ts` (unix milliseconds) is optional; at most 1000 points per message.

## Dashboard

```json
"dashboard": { "panels": [
  { "title": "Servers", "metric": "guilds", "type": "stat", "agg": "last" },
  { "title": "Commands", "metric": "commands.run", "type": "bar", "agg": "sum", "width": 2 },
  { "title": "Memory", "metric": "mem.mb", "type": "gauge", "agg": "last", "unit": "MB", "max": 512 },
  { "title": "Network", "metrics": ["net.in_kbps", "net.out_kbps"], "unit": "kB/s", "width": 3 }
] }
```

Panel properties are in [schema.md]({{AYAR_URL}}/skill/schema.md#dashboard).

## Alerts

People add alert rules in the dashboard: a metric's `avg`, `max`, `min`, `sum` or `last` over a window
compared with a threshold, or no instance connected for N seconds, sent to Discord, Slack or a
webhook. A window with no samples never fires, so send gauges you want alerts on at a steady rate.
