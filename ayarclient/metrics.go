package ayarclient

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	"github.com/mantikafasi/ayar/proto"
)

// Panel is one chart on the app's Stats tab. Set Options.Dashboard to send
// panels with the schema; without them the dashboard draws one chart per metric.
type Panel struct {
	Title   string   `json:"title,omitempty"`
	Metric  string   `json:"metric,omitempty"`
	Metrics []string `json:"metrics,omitempty"` // several series on one chart
	Type    string   `json:"type,omitempty"`    // line (default), area, bar, stat, gauge
	Agg     string   `json:"agg,omitempty"`     // avg (default), min, max, sum, count, last, rate
	Unit    string   `json:"unit,omitempty"`
	Min     *float64 `json:"min,omitempty"`
	Max     *float64 `json:"max,omitempty"`
	Width   int      `json:"width,omitempty"` // 1-3 grid columns
}

type metrics struct {
	mu     sync.Mutex
	gauges map[string]float64
	counts map[string]float64
}

// Gauge records the current value of something (memory in MB, queue length,
// players online). The latest value is sent every MetricsEvery.
func (c *Client) Gauge(name string, value float64) {
	c.met.mu.Lock()
	c.met.gauges[name] = value
	c.met.mu.Unlock()
}

// Count adds to a counter (commands run, errors). The sum since the last send
// goes out every MetricsEvery; chart it with agg "sum" or "rate".
func (c *Client) Count(name string, delta float64) {
	c.met.mu.Lock()
	c.met.counts[name] += delta
	c.met.mu.Unlock()
}

// FlushMetrics sends pending samples now. It returns ErrOffline (and keeps the
// samples for the next try) when not connected.
func (c *Client) FlushMetrics(ctx context.Context) error {
	c.met.mu.Lock()
	if len(c.met.gauges) == 0 && len(c.met.counts) == 0 {
		c.met.mu.Unlock()
		return nil
	}
	c.connMu.Lock()
	conn := c.conn
	c.connMu.Unlock()
	if conn == nil || c.State() != StateOnline {
		c.met.mu.Unlock()
		return ErrOffline
	}
	ts := time.Now().UnixMilli()
	pts := make([]proto.Point, 0, len(c.met.gauges)+len(c.met.counts))
	for n, v := range c.met.gauges {
		pts = append(pts, proto.Point{Name: n, Value: v, TS: ts})
	}
	for n, v := range c.met.counts {
		pts = append(pts, proto.Point{Name: n, Value: v, TS: ts})
	}
	counts := c.met.counts
	c.met.gauges, c.met.counts = map[string]float64{}, map[string]float64{}
	c.met.mu.Unlock()

	if err := c.write(ctx, conn, &proto.Message{T: proto.TMetrics, Points: pts}); err != nil {
		c.met.mu.Lock() // put counters back so nothing is lost
		for n, v := range counts {
			c.met.counts[n] += v
		}
		c.met.mu.Unlock()
		return ErrOffline
	}
	return nil
}

func (c *Client) metricsLoop(ctx context.Context) {
	t := time.NewTicker(c.opts.MetricsEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			wctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			c.FlushMetrics(wctx)
			cancel()
		}
	}
}

// withExtras adds the dashboard, scope and actions from Options to a schema document.
func withExtras(schema json.RawMessage, o Options) json.RawMessage {
	if len(schema) == 0 || (len(o.Dashboard) == 0 && o.Scope == nil && len(o.Actions) == 0) {
		return schema
	}
	var m map[string]any
	if json.Unmarshal(schema, &m) != nil {
		return schema
	}
	if len(o.Dashboard) > 0 {
		m["dashboard"] = map[string]any{"panels": o.Dashboard}
	}
	if o.Scope != nil {
		m["scope"] = o.Scope
	}
	if len(o.Actions) > 0 {
		m["actions"] = o.Actions
	}
	out, err := json.Marshal(m)
	if err != nil {
		return schema
	}
	return out
}
