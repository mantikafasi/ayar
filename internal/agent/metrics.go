package agent

import (
	"bufio"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Metric names reported by the agent.
const (
	MetricCPU    = "cpu_percent"
	MetricMem    = "mem_used_percent"
	MetricSwap   = "swap_used_percent"
	MetricLoad1  = "load1"
	MetricNetRx  = "net_rx_bytes_per_s"
	MetricNetTx  = "net_tx_bytes_per_s"
	MetricUptime = "uptime_hours"
)

// DiskMetricName is the gauge for one mount: "/" → disk_used_percent_root,
// "/var/lib" → disk_used_percent_var_lib.
func DiskMetricName(mount string) string {
	m := strings.Trim(mount, "/")
	if m == "" {
		return "disk_used_percent_root"
	}
	var b strings.Builder
	for _, r := range m {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	return "disk_used_percent_" + b.String()
}

// Panel is one chart in the default Stats tab (the schema's dashboard shape).
type Panel struct {
	Title   string   `json:"title"`
	Metrics []string `json:"metrics"`
	Type    string   `json:"type,omitempty"`
	Agg     string   `json:"agg,omitempty"`
	Unit    string   `json:"unit,omitempty"`
	Min     *float64 `json:"min,omitempty"`
	Max     *float64 `json:"max,omitempty"`
	Width   int      `json:"width,omitempty"`
}

// DefaultPanels lays out the host metrics on the Stats tab.
func DefaultPanels(mounts []string) []Panel {
	zero, hundred := 0.0, 100.0
	pct := func(title string, typ string, width int, ms ...string) Panel {
		return Panel{Title: title, Metrics: ms, Type: typ, Unit: "%", Min: &zero, Max: &hundred, Width: width}
	}
	ps := []Panel{
		pct("CPU", "line", 2, MetricCPU),
		{Title: "Load (1 min)", Metrics: []string{MetricLoad1}, Type: "stat", Agg: "last"},
		pct("Memory and swap", "area", 2, MetricMem, MetricSwap),
		{Title: "Uptime", Metrics: []string{MetricUptime}, Type: "stat", Agg: "last", Unit: "h"},
	}
	for _, m := range mounts {
		ps = append(ps, Panel{Title: "Disk " + m, Metrics: []string{DiskMetricName(m)}, Type: "gauge", Agg: "last", Unit: "%", Min: &zero, Max: &hundred})
	}
	ps = append(ps, Panel{Title: "Network", Metrics: []string{MetricNetRx, MetricNetTx}, Type: "line", Unit: "B/s", Width: 3})
	return ps
}

// cpuTimes is the first line of /proc/stat, summed.
type cpuTimes struct{ idle, total uint64 }

// parseCPU reads the aggregate "cpu" line of /proc/stat.
func parseCPU(text string) (cpuTimes, error) {
	sc := bufio.NewScanner(strings.NewReader(text))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) < 5 || f[0] != "cpu" {
			continue
		}
		var t cpuTimes
		// user nice system idle iowait irq softirq steal guest guest_nice;
		// guest time is already counted in user and nice.
		for i, s := range f[1:] {
			if i >= 8 {
				break
			}
			v, err := strconv.ParseUint(s, 10, 64)
			if err != nil {
				return cpuTimes{}, fmt.Errorf("/proc/stat: %w", err)
			}
			t.total += v
			if i == 3 || i == 4 { // idle, iowait
				t.idle += v
			}
		}
		return t, nil
	}
	return cpuTimes{}, errors.New("/proc/stat: no cpu line")
}

// cpuPercent is the busy share between two readings.
func cpuPercent(prev, cur cpuTimes) (float64, bool) {
	if cur.total <= prev.total || cur.idle < prev.idle {
		return 0, false
	}
	dt := float64(cur.total - prev.total)
	di := float64(cur.idle - prev.idle)
	return clampPct(100 * (dt - di) / dt), true
}

// parseMeminfo returns used memory and swap as percentages. Used memory is
// MemTotal - MemAvailable (what `free` calls used plus unreclaimable cache).
func parseMeminfo(text string) (mem, swap float64, err error) {
	v := map[string]float64{}
	sc := bufio.NewScanner(strings.NewReader(text))
	for sc.Scan() {
		name, rest, ok := strings.Cut(sc.Text(), ":")
		if !ok {
			continue
		}
		f := strings.Fields(rest)
		if len(f) == 0 {
			continue
		}
		n, err := strconv.ParseFloat(f[0], 64)
		if err != nil {
			continue
		}
		v[name] = n
	}
	total, ok := v["MemTotal"]
	if !ok || total <= 0 {
		return 0, 0, errors.New("/proc/meminfo: no MemTotal")
	}
	avail, ok := v["MemAvailable"]
	if !ok { // kernels before 3.14
		avail = v["MemFree"] + v["Buffers"] + v["Cached"]
	}
	mem = clampPct(100 * (total - avail) / total)
	if st := v["SwapTotal"]; st > 0 {
		swap = clampPct(100 * (st - v["SwapFree"]) / st)
	}
	return mem, swap, nil
}

// parseLoadavg returns the 1-minute load average.
func parseLoadavg(text string) (float64, error) {
	f := strings.Fields(text)
	if len(f) == 0 {
		return 0, errors.New("/proc/loadavg: empty")
	}
	return strconv.ParseFloat(f[0], 64)
}

// parseUptime returns the uptime in seconds.
func parseUptime(text string) (float64, error) {
	f := strings.Fields(text)
	if len(f) == 0 {
		return 0, errors.New("/proc/uptime: empty")
	}
	return strconv.ParseFloat(f[0], 64)
}

// parseNetDev sums received and sent bytes over every interface but lo.
func parseNetDev(text string) (rx, tx uint64, err error) {
	sc := bufio.NewScanner(strings.NewReader(text))
	found := false
	for sc.Scan() {
		name, rest, ok := strings.Cut(sc.Text(), ":")
		if !ok {
			continue
		}
		name = strings.TrimSpace(name)
		f := strings.Fields(rest)
		if len(f) < 9 || strings.Contains(name, "|") {
			continue // header lines
		}
		found = true
		if name == "lo" {
			continue
		}
		r, err1 := strconv.ParseUint(f[0], 10, 64)
		t, err2 := strconv.ParseUint(f[8], 10, 64)
		if err1 != nil || err2 != nil {
			return 0, 0, fmt.Errorf("/proc/net/dev: bad numbers for %s", name)
		}
		rx += r
		tx += t
	}
	if !found {
		return 0, 0, errors.New("/proc/net/dev: no interfaces")
	}
	return rx, tx, nil
}

func clampPct(v float64) float64 {
	switch {
	case v < 0:
		return 0
	case v > 100:
		return 100
	}
	return v
}

// hostReader reads the kernel's files; tests replace it.
type hostReader interface {
	ReadFile(name string) (string, error)
	DiskUsedPercent(mount string) (float64, error)
}

// collector turns readings into gauges, keeping the previous counters for
// the rates.
type collector struct {
	r      hostReader
	mounts []string

	prevCPU cpuTimes
	haveCPU bool
	prevRx  uint64
	prevTx  uint64
	prevNet time.Time
	haveNet bool
	warned  map[string]bool
}

func newCollector(r hostReader, mounts []string) *collector {
	return &collector{r: r, mounts: mounts, warned: map[string]bool{}}
}

// Sample reads everything once. Rates need two samples, so the first call
// leaves out cpu_percent and the network rates. errs lists what failed.
func (c *collector) Sample(now time.Time) (map[string]float64, []error) {
	out := map[string]float64{}
	var errs []error
	if s, err := c.r.ReadFile("/proc/stat"); err != nil {
		errs = append(errs, err)
	} else if t, err := parseCPU(s); err != nil {
		errs = append(errs, err)
	} else {
		if c.haveCPU {
			if p, ok := cpuPercent(c.prevCPU, t); ok {
				out[MetricCPU] = p
			}
		}
		c.prevCPU, c.haveCPU = t, true
	}
	if s, err := c.r.ReadFile("/proc/meminfo"); err != nil {
		errs = append(errs, err)
	} else if mem, swap, err := parseMeminfo(s); err != nil {
		errs = append(errs, err)
	} else {
		out[MetricMem], out[MetricSwap] = mem, swap
	}
	if s, err := c.r.ReadFile("/proc/loadavg"); err != nil {
		errs = append(errs, err)
	} else if l, err := parseLoadavg(s); err != nil {
		errs = append(errs, err)
	} else {
		out[MetricLoad1] = l
	}
	if s, err := c.r.ReadFile("/proc/uptime"); err != nil {
		errs = append(errs, err)
	} else if u, err := parseUptime(s); err != nil {
		errs = append(errs, err)
	} else {
		out[MetricUptime] = u / 3600
	}
	if s, err := c.r.ReadFile("/proc/net/dev"); err != nil {
		errs = append(errs, err)
	} else if rx, tx, err := parseNetDev(s); err != nil {
		errs = append(errs, err)
	} else {
		if c.haveNet && rx >= c.prevRx && tx >= c.prevTx {
			if secs := now.Sub(c.prevNet).Seconds(); secs > 0 {
				out[MetricNetRx] = float64(rx-c.prevRx) / secs
				out[MetricNetTx] = float64(tx-c.prevTx) / secs
			}
		}
		c.prevRx, c.prevTx, c.prevNet, c.haveNet = rx, tx, now, true
	}
	for _, m := range c.mounts {
		p, err := c.r.DiskUsedPercent(m)
		if err != nil {
			errs = append(errs, fmt.Errorf("disk %s: %w", m, err))
			continue
		}
		out[DiskMetricName(m)] = p
	}
	return out, errs
}
