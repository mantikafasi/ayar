package agent

import (
	"errors"
	"math"
	"testing"
	"time"
)

const procStat1 = `cpu  1000 0 500 8000 500 0 0 0 0 0
cpu0 500 0 250 4000 250 0 0 0 0 0
intr 12345
`

const procStat2 = `cpu  1600 0 700 8600 600 0 0 0 0 0
cpu0 800 0 350 4300 300 0 0 0 0 0
`

const meminfo = `MemTotal:        8000000 kB
MemFree:          500000 kB
MemAvailable:    6000000 kB
Buffers:          100000 kB
Cached:          2000000 kB
SwapTotal:       2000000 kB
SwapFree:        1500000 kB
`

const netDev1 = `Inter-|   Receive                                                |  Transmit
 face |bytes    packets errs drop fifo frame compressed multicast|bytes    packets errs drop fifo colls carrier compressed
    lo: 999999    100    0    0    0     0          0         0   999999    100    0    0    0     0       0          0
  eth0: 1000000   2000    0    0    0     0          0         0   500000   1500    0    0    0     0       0          0
  eth1:    1000     10    0    0    0     0          0         0     2000     10    0    0    0     0       0          0
`

const netDev2 = `Inter-|   Receive                                                |  Transmit
 face |bytes    packets errs drop fifo frame compressed multicast|bytes    packets errs drop fifo colls carrier compressed
    lo: 5999999    100    0    0    0     0          0         0   5999999    100    0    0    0     0       0          0
  eth0: 1150000   2000    0    0    0     0          0         0   530000   1500    0    0    0     0       0          0
  eth1:    1000     10    0    0    0     0          0         0     2000     10    0    0    0     0       0          0
`

func near(a, b float64) bool { return math.Abs(a-b) < 1e-6 }

func TestParseProc(t *testing.T) {
	a, err := parseCPU(procStat1)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := parseCPU(procStat2)
	// total 10000 → 11500 (+1500), idle+iowait 8500 → 9200 (+700): busy 800/1500.
	if p, ok := cpuPercent(a, b); !ok || !near(p, 800.0/1500*100) {
		t.Errorf("cpu %v %v", p, ok)
	}
	if _, ok := cpuPercent(b, a); ok {
		t.Error("counter going back gave a value")
	}
	if _, err := parseCPU("intr 1\n"); err == nil {
		t.Error("no cpu line accepted")
	}

	mem, swap, err := parseMeminfo(meminfo)
	if err != nil || !near(mem, 25) || !near(swap, 25) {
		t.Errorf("meminfo %v %v %v", mem, swap, err)
	}
	mem, swap, _ = parseMeminfo("MemTotal: 1000 kB\nMemFree: 100 kB\nBuffers: 100 kB\nCached: 300 kB\nSwapTotal: 0 kB\n")
	if !near(mem, 50) || swap != 0 {
		t.Errorf("old kernel meminfo %v %v", mem, swap)
	}
	if _, _, err := parseMeminfo("nothing"); err == nil {
		t.Error("empty meminfo accepted")
	}

	if l, err := parseLoadavg("0.42 0.30 0.10 1/123 4567\n"); err != nil || l != 0.42 {
		t.Errorf("loadavg %v %v", l, err)
	}
	if u, err := parseUptime("7200.50 12345.00\n"); err != nil || u != 7200.5 {
		t.Errorf("uptime %v %v", u, err)
	}
	rx, tx, err := parseNetDev(netDev1)
	if err != nil || rx != 1001000 || tx != 502000 {
		t.Errorf("net/dev %d %d %v", rx, tx, err)
	}
}

func TestDiskMetricName(t *testing.T) {
	for in, want := range map[string]string{"/": "disk_used_percent_root", "/var": "disk_used_percent_var", "/var/lib/docker/": "disk_used_percent_var_lib_docker", "/mnt/data-1": "disk_used_percent_mnt_data_1"} {
		if got := DiskMetricName(in); got != want {
			t.Errorf("%s: %s, want %s", in, got, want)
		}
	}
}

type fakeHost struct{ files map[string]string }

func (f *fakeHost) ReadFile(name string) (string, error) {
	s, ok := f.files[name]
	if !ok {
		return "", errors.New(name + ": missing")
	}
	return s, nil
}

func (f *fakeHost) DiskUsedPercent(mount string) (float64, error) {
	if mount == "/broken" {
		return 0, errors.New("no such file")
	}
	return 42, nil
}

func TestCollector(t *testing.T) {
	h := &fakeHost{files: map[string]string{
		"/proc/stat": procStat1, "/proc/meminfo": meminfo, "/proc/loadavg": "1.5 1 1 1/1 1",
		"/proc/uptime": "3600 1", "/proc/net/dev": netDev1,
	}}
	c := newCollector(h, []string{"/", "/broken"})
	t0 := time.Unix(1000, 0)
	v, errs := c.Sample(t0)
	if _, ok := v[MetricCPU]; ok {
		t.Error("cpu on the first sample")
	}
	if _, ok := v[MetricNetRx]; ok {
		t.Error("net rate on the first sample")
	}
	if v[MetricMem] != 25 || v[MetricLoad1] != 1.5 || v[MetricUptime] != 1 || v["disk_used_percent_root"] != 42 {
		t.Errorf("first sample %v", v)
	}
	if len(errs) != 1 {
		t.Errorf("errs %v", errs)
	}
	h.files["/proc/stat"], h.files["/proc/net/dev"] = procStat2, netDev2
	v, _ = c.Sample(t0.Add(10 * time.Second))
	// eth0 +150000 rx, +30000 tx in 10 s; lo ignored.
	if !near(v[MetricNetRx], 15000) || !near(v[MetricNetTx], 3000) {
		t.Errorf("net rates %v %v", v[MetricNetRx], v[MetricNetTx])
	}
	if !near(v[MetricCPU], 800.0/1500*100) {
		t.Errorf("cpu %v", v[MetricCPU])
	}
}

func TestDefaultPanelsValid(t *testing.T) {
	c := mustParse(t, `{"url":"https://a","key":"k","schema":{"sections":[{"id":"s","fields":[]}]},"metrics":{"mounts":["/","/srv"]}}`)
	if c.ParsedSchema().Dashboard == nil || len(c.ParsedSchema().Dashboard.Panels) != len(DefaultPanels([]string{"/", "/srv"})) {
		t.Errorf("dashboard: %+v", c.ParsedSchema().Dashboard)
	}
	off := mustParse(t, `{"url":"https://a","key":"k","schema":{"sections":[{"id":"s","fields":[]}]},"metrics":{"enabled":false}}`)
	if off.ParsedSchema().Dashboard != nil {
		t.Error("dashboard with metrics off")
	}
}
