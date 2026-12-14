package core

import (
	"testing"

	"github.com/mantikafasi/ayar/internal/store"
)

func TestAlertFormatting(t *testing.T) {
	for in, want := range map[int64]string{0: "0s", 45: "45s", 60: "1m", 300: "5m", 3600: "1h", 5400: "1h30m", 7200: "2h", 90: "90s"} {
		if got := fmtSecs(in); got != want {
			t.Errorf("fmtSecs(%d) = %q, want %q", in, got, want)
		}
	}
	for in, want := range map[float64]string{92.1: "92.1", 90: "90", 40.7333: "40.73", -0.001: "0", 1e6: "1000000"} {
		if got := fmtNum(in); got != want {
			t.Errorf("fmtNum(%v) = %q, want %q", in, got, want)
		}
	}
	v := 92.1
	r := &store.Rule{App: "music-bot", Name: "High CPU", Kind: AlertMetric, Metric: "cpu_percent", Agg: "avg", Op: ">", Threshold: 90, ForSecs: 30, State: store.AlertFiring}
	if got := alertText(r, &v, 1); got != "[FIRING] music-bot: High CPU — avg cpu_percent 92.1 > 90 over 1m" {
		t.Errorf("firing text: %q", got)
	}
	r.State = store.AlertOK
	if got := alertText(r, nil, 1); got != "[RESOLVED] music-bot: High CPU — no cpu_percent data over 1m" {
		t.Errorf("no-data text: %q", got)
	}
	for _, c := range []struct {
		v, t float64
		op   string
		want bool
	}{{1, 1, ">", false}, {1, 1, ">=", true}, {0, 1, "<", true}, {1, 1, "<=", true}, {1, 1, "==", true}, {1, 2, "==", false}} {
		if compare(c.v, c.op, c.t) != c.want {
			t.Errorf("compare(%v %s %v)", c.v, c.op, c.t)
		}
	}
}
