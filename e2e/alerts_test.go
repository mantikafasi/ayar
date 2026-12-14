package e2e

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mantikafasi/ayar/ayarclient"
	"github.com/mantikafasi/ayar/internal/store"
	"github.com/mantikafasi/ayar/internal/web"
)

// receiver is a fake webhook endpoint that records what it gets.
type receiver struct {
	*httptest.Server
	mu   sync.Mutex
	got  map[string][]map[string]any // path → bodies
	fail bool
}

func newReceiver(t *testing.T) *receiver {
	rc := &receiver{got: map[string][]map[string]any{}}
	rc.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var m map[string]any
		json.Unmarshal(b, &m)
		rc.mu.Lock()
		rc.got[r.URL.Path] = append(rc.got[r.URL.Path], m)
		fail := rc.fail || strings.HasPrefix(r.URL.Path, "/fail")
		rc.mu.Unlock()
		if fail {
			http.Error(w, "nope", http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(rc.Close)
	return rc
}

func (rc *receiver) bodies(path string) []map[string]any {
	rc.mu.Lock()
	defer rc.mu.Unlock()
	return append([]map[string]any(nil), rc.got[path]...)
}

type channelOut struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	Kind      string `json:"kind"`
	Target    string `json:"target"`
	CreatedAt string `json:"created_at"`
	Error     string `json:"error"`
}

type ruleOut struct {
	ID         int64    `json:"id"`
	Name       string   `json:"name"`
	Kind       string   `json:"kind"`
	Metric     string   `json:"metric"`
	Agg        string   `json:"agg"`
	Op         string   `json:"op"`
	Threshold  float64  `json:"threshold"`
	ForSecs    int64    `json:"for_secs"`
	Channels   []int64  `json:"channels"`
	Enabled    bool     `json:"enabled"`
	State      string   `json:"state"`
	StateSince string   `json:"state_since"`
	LastValue  *float64 `json:"last_value"`
	LastEval   *string  `json:"last_eval"`
	CreatedBy  string   `json:"created_by"`
	CreatedAt  string   `json:"created_at"`
	Error      string   `json:"error"`
}

type eventOut struct {
	ID       int64    `json:"id"`
	RuleID   int64    `json:"rule_id"`
	RuleName string   `json:"rule_name"`
	State    string   `json:"state"`
	Value    *float64 `json:"value"`
	Message  string   `json:"message"`
	Sent     bool     `json:"sent"`
	At       string   `json:"at"`
}

func setupBox(t *testing.T) *env {
	key, _ := store.ParseKey(store.NewKey())
	box, _ := store.NewBox(key)
	return setupWith(t, func(s *web.Server, _ string) { s.Svc.Store.SetBox(box) })
}

func (e *env) rule(id int64) ruleOut {
	e.t.Helper()
	var rules []ruleOut
	e.call("GET", "/ui/api/apps/music-bot/alerts", nil, &rules)
	for _, r := range rules {
		if r.ID == id {
			return r
		}
	}
	e.t.Fatalf("rule %d not listed", id)
	return ruleOut{}
}

func (e *env) eval() {
	e.t.Helper()
	if err := e.svc.EvalAlerts(context.Background()); err != nil {
		e.t.Fatal(err)
	}
}

func TestAlertChannels(t *testing.T) {
	e := setupBox(t)
	rc := newReceiver(t)

	var ch channelOut
	if code := e.call("POST", "/ui/api/admin/channels", map[string]any{"name": "ops", "kind": "discord", "url": rc.URL + "/discord/secret-token-123"}, &ch); code != 201 {
		t.Fatalf("create channel: %d %s", code, ch.Error)
	}
	if ch.Target != rc.URL+"/…" || strings.Contains(ch.Target, "secret") || ch.Kind != "discord" {
		t.Fatalf("masked target: %+v", ch)
	}
	if _, err := time.Parse(time.RFC3339, ch.CreatedAt); err != nil {
		t.Fatalf("created_at: %q", ch.CreatedAt)
	}
	for _, bad := range []map[string]any{
		{"name": "x", "kind": "discord", "url": "ftp://example.com/hook"},
		{"name": "x", "kind": "discord", "url": "javascript:alert(1)"},
		{"name": "x", "kind": "email", "url": "https://example.com"},
		{"name": "", "kind": "slack", "url": "https://example.com"},
	} {
		if code := e.call("POST", "/ui/api/admin/channels", bad, nil); code != 400 {
			t.Fatalf("bad channel %v: %d", bad, code)
		}
	}
	if code := e.call("POST", "/ui/api/admin/channels", map[string]any{"name": "ops", "kind": "slack", "url": "https://example.com"}, nil); code != 409 {
		t.Fatalf("duplicate name: %d", code)
	}

	// Test send: Discord body.
	if code := e.call("POST", "/ui/api/admin/channels/"+itoa(ch.ID)+"/test", nil, nil); code != 200 {
		t.Fatalf("test send: %d", code)
	}
	if b := rc.bodies("/discord/secret-token-123"); len(b) != 1 || b[0]["username"] != "ayar" || !strings.HasPrefix(b[0]["content"].(string), "[TEST]") {
		t.Fatalf("test body: %v", b)
	}
	var broken channelOut
	e.call("POST", "/ui/api/admin/channels", map[string]any{"name": "broken", "kind": "webhook", "url": rc.URL + "/fail/tok"}, &broken)
	var errBody struct{ Error string }
	if code := e.call("POST", "/ui/api/admin/channels/"+itoa(broken.ID)+"/test", nil, &errBody); code != 502 || strings.Contains(errBody.Error, "/fail/tok") {
		t.Fatalf("failing test send: %d %q", code, errBody.Error)
	}

	// Patch name and url.
	var patched channelOut
	if code := e.call("PATCH", "/ui/api/admin/channels/"+itoa(ch.ID), map[string]any{"name": "ops-alerts", "url": rc.URL + "/discord/other-token"}, &patched); code != 200 || patched.Name != "ops-alerts" || patched.Kind != "discord" {
		t.Fatalf("patch: %d %+v", code, patched)
	}
	if code := e.call("PATCH", "/ui/api/admin/channels/"+itoa(ch.ID), map[string]any{"url": "file:///etc/passwd"}, nil); code != 400 {
		t.Fatalf("patch bad url: %d", code)
	}
	if code := e.call("PATCH", "/ui/api/admin/channels/"+itoa(ch.ID), map[string]any{"name": "broken"}, nil); code != 409 {
		t.Fatalf("patch to taken name: %d", code)
	}
	e.call("POST", "/ui/api/admin/channels/"+itoa(ch.ID)+"/test", nil, nil)
	if len(rc.bodies("/discord/other-token")) != 1 {
		t.Fatal("test send after url change")
	}

	var list []channelOut
	e.call("GET", "/ui/api/admin/channels", nil, &list)
	if len(list) != 2 || list[1].Name != "ops-alerts" || strings.Contains(list[1].Target, "token") {
		t.Fatalf("list: %+v", list)
	}

	// Non-admins can't manage channels but can list names for rule pickers.
	if code := e.call("POST", "/ui/api/users", map[string]any{"username": "ali", "password": "password1", "role": "user",
		"access": map[string]string{"music-bot": "manage"}}, nil); code != 201 {
		t.Fatalf("create user: %d", code)
	}
	ali := e.as("ali", "password1")
	for _, c := range []struct{ m, p string }{
		{"GET", "/ui/api/admin/channels"},
		{"POST", "/ui/api/admin/channels"},
		{"PATCH", "/ui/api/admin/channels/" + itoa(ch.ID)},
		{"DELETE", "/ui/api/admin/channels/" + itoa(ch.ID)},
		{"POST", "/ui/api/admin/channels/" + itoa(ch.ID) + "/test"},
	} {
		if code := ali.call(c.m, c.p, map[string]any{"name": "x", "kind": "slack", "url": "https://example.com"}, nil); code != 403 {
			t.Fatalf("ali %s %s: %d", c.m, c.p, code)
		}
	}
	var names []map[string]any
	if code := ali.call("GET", "/ui/api/channels", nil, &names); code != 200 || len(names) != 2 {
		t.Fatalf("channel names: %d %v", code, names)
	}
	if _, has := names[0]["target"]; has {
		t.Fatalf("picker list leaks target: %v", names[0])
	}

	// The URL is stored sealed.
	db, err := sql.Open("sqlite", "file:"+e.dir+"/ayar.db?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rows, err := db.Query(`SELECT CAST(config AS TEXT), enc FROM notify_channels`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var cfg string
		var enc int
		rows.Scan(&cfg, &enc)
		if enc != 1 || strings.Contains(cfg, "token") || strings.Contains(cfg, "127.0.0.1") {
			t.Fatalf("channel config stored in plain text: %q enc=%d", cfg, enc)
		}
	}
	rows.Close()

	// Deleting a channel takes it off rules.
	var r ruleOut
	if code := ali.call("POST", "/ui/api/apps/music-bot/alerts", map[string]any{"name": "Down", "kind": "offline", "channels": []int64{ch.ID, broken.ID}}, &r); code != 201 {
		t.Fatalf("create rule: %d %s", code, r.Error)
	}
	if r.ForSecs != 120 || len(r.Channels) != 2 || r.CreatedBy != "ali" || r.State != "ok" || !r.Enabled {
		t.Fatalf("rule defaults: %+v", r)
	}
	if code := e.call("DELETE", "/ui/api/admin/channels/"+itoa(broken.ID), nil, nil); code != 200 {
		t.Fatalf("delete channel: %d", code)
	}
	if got := e.rule(r.ID); len(got.Channels) != 1 || got.Channels[0] != ch.ID {
		t.Fatalf("channel not removed from rule: %v", got.Channels)
	}
	if code := e.call("DELETE", "/ui/api/admin/channels/"+itoa(broken.ID), nil, nil); code != 404 {
		t.Fatalf("delete again: %d", code)
	}
}

func TestMetricAlert(t *testing.T) {
	e := setup(t)
	rc := newReceiver(t)
	mk := func(name, kind, path string) int64 {
		var c channelOut
		if code := e.call("POST", "/ui/api/admin/channels", map[string]any{"name": name, "kind": kind, "url": rc.URL + path}, &c); code != 201 {
			t.Fatalf("channel %s: %d", name, code)
		}
		return c.ID
	}
	dc, sl, wh := mk("dc", "discord", "/dc"), mk("sl", "slack", "/sl"), mk("wh", "webhook", "/wh")

	// view may read rules, manage may change them.
	e.call("POST", "/ui/api/users", map[string]any{"username": "ali", "password": "password1", "role": "user", "access": map[string]string{"music-bot": "view"}}, nil)
	e.call("POST", "/ui/api/users", map[string]any{"username": "veli", "password": "password1", "role": "user", "access": map[string]string{"music-bot": "edit"}}, nil)
	ali, veli := e.as("ali", "password1"), e.as("veli", "password1")
	body := map[string]any{"name": "High CPU", "kind": "metric", "metric": "cpu_percent", "agg": "avg", "op": ">",
		"threshold": 90, "for_secs": 300, "channels": []int64{dc, sl, wh}, "enabled": true}
	if code := ali.call("POST", "/ui/api/apps/music-bot/alerts", body, nil); code != 403 {
		t.Fatalf("view user created a rule: %d", code)
	}
	if code := veli.call("POST", "/ui/api/apps/music-bot/alerts", body, nil); code != 403 {
		t.Fatalf("edit user created a rule: %d", code)
	}
	for _, bad := range []map[string]any{
		{"name": "x", "kind": "cpu"},
		{"name": "x", "kind": "metric", "metric": "bad name!"},
		{"name": "x", "kind": "metric", "metric": "cpu", "op": "!="},
		{"name": "x", "kind": "metric", "metric": "cpu", "agg": "p99"},
		{"name": "x", "kind": "metric", "metric": "cpu", "channels": []int64{999}},
		{"name": "x", "kind": "metric", "metric": "cpu", "for_secs": -1},
		{"name": "", "kind": "offline"},
	} {
		if code := e.call("POST", "/ui/api/apps/music-bot/alerts", bad, nil); code != 400 {
			t.Fatalf("bad rule %v: %d", bad, code)
		}
	}
	var r ruleOut
	if code := e.call("POST", "/ui/api/apps/music-bot/alerts", body, &r); code != 201 {
		t.Fatalf("create rule: %d %s", code, r.Error)
	}
	if r.State != "ok" || r.LastValue != nil || r.LastEval != nil || r.CreatedBy != "manti" {
		t.Fatalf("new rule: %+v", r)
	}
	var rules []ruleOut
	if code := ali.call("GET", "/ui/api/apps/music-bot/alerts", nil, &rules); code != 200 || len(rules) != 1 {
		t.Fatalf("view user lists rules: %d %d", code, len(rules))
	}
	if code := ali.call("PATCH", "/ui/api/apps/music-bot/alerts/"+itoa(r.ID), map[string]any{"threshold": 1}, nil); code != 403 {
		t.Fatalf("view user patched: %d", code)
	}
	if code := ali.call("DELETE", "/ui/api/apps/music-bot/alerts/"+itoa(r.ID), nil, nil); code != 403 {
		t.Fatalf("view user deleted: %d", code)
	}

	// No samples yet: no data, not firing.
	e.eval()
	if got := e.rule(r.ID); got.State != "ok" || got.LastValue != nil || got.LastEval == nil {
		t.Fatalf("no data: %+v", got)
	}

	sse, stop := e.svc.Subscribe()
	defer stop()

	// The SDK reports a high gauge.
	cli, err := ayarclient.Connect(context.Background(), ayarclient.Options{URL: e.ts.URL, Key: e.key, Logger: e.quiet, MetricsEvery: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()
	ayarclient.Bind[BotSettings](cli)
	waitReady(t, cli)
	cli.Gauge("cpu_percent", 92.1)
	if err := cli.FlushMetrics(context.Background()); err != nil {
		t.Fatal(err)
	}
	eventually(t, "sample stored", func() bool {
		ms, _ := e.st.MetricNames("music-bot")
		return len(ms) == 1
	})
	e.eval()
	got := e.rule(r.ID)
	if got.State != "firing" || got.LastValue == nil || *got.LastValue != 92.1 {
		t.Fatalf("should fire: %+v", got)
	}
	want := "[FIRING] music-bot: High CPU — avg cpu_percent 92.1 > 90 over 5m"
	if b := rc.bodies("/dc"); len(b) != 1 || b[0]["content"] != want || b[0]["username"] != "ayar" {
		t.Fatalf("discord: %v", b)
	}
	if b := rc.bodies("/sl"); len(b) != 1 || b[0]["text"] != want {
		t.Fatalf("slack: %v", b)
	}
	wb := rc.bodies("/wh")
	if len(wb) != 1 || wb[0]["app"] != "music-bot" || wb[0]["rule"] != "High CPU" || wb[0]["state"] != "firing" ||
		wb[0]["value"] != 92.1 || wb[0]["threshold"] != 90.0 || wb[0]["message"] != want {
		t.Fatalf("webhook: %v", wb)
	}
	if _, err := time.Parse(time.RFC3339, wb[0]["at"].(string)); err != nil {
		t.Fatalf("webhook at: %v", wb[0]["at"])
	}
	sawAlerts := false
	for !sawAlerts {
		select {
		case ev := <-sse:
			sawAlerts = ev.Type == "alerts" && ev.App == "music-bot"
		case <-time.After(2 * time.Second):
			t.Fatal("no alerts SSE event")
		}
	}

	// Still firing: no repeat.
	e.eval()
	if len(rc.bodies("/dc")) != 1 {
		t.Fatal("repeated notification while firing")
	}

	// Values drop: the 5m average falls under 90.
	if code := e.appCall(e.key, "POST", "/v1/metrics", map[string]any{"points": []map[string]any{{"name": "cpu_percent", "value": 10}, {"name": "cpu_percent", "value": 20}}}, nil); code != 200 {
		t.Fatalf("post metrics: %d", code)
	}
	e.eval()
	if got := e.rule(r.ID); got.State != "ok" {
		t.Fatalf("should resolve: %+v", got)
	}
	b := rc.bodies("/sl")
	if len(b) != 2 || !strings.HasPrefix(b[1]["text"].(string), "[RESOLVED] music-bot: High CPU — avg cpu_percent 40.7") {
		t.Fatalf("resolved: %v", b)
	}

	var evs []eventOut
	if code := ali.call("GET", "/ui/api/apps/music-bot/alerts/events?limit=50", nil, &evs); code != 200 || len(evs) != 2 {
		t.Fatalf("events: %d %+v", code, evs)
	}
	if evs[0].State != "ok" || evs[1].State != "firing" || evs[1].Message != want || !evs[1].Sent || !evs[0].Sent ||
		evs[1].RuleName != "High CPU" || evs[1].RuleID != r.ID || evs[1].Value == nil || *evs[1].Value != 92.1 {
		t.Fatalf("events: %+v", evs)
	}

	// A failing channel marks the event as not sent; an edit resets the state.
	rc.mu.Lock()
	rc.fail = true
	rc.mu.Unlock()
	var p ruleOut
	if code := e.call("PATCH", "/ui/api/apps/music-bot/alerts/"+itoa(r.ID), map[string]any{"threshold": 30, "op": ">="}, &p); code != 200 || p.Threshold != 30 || p.Op != ">=" || p.Metric != "cpu_percent" {
		t.Fatalf("patch: %d %+v", code, p)
	}
	e.eval()
	e.call("GET", "/ui/api/apps/music-bot/alerts/events", nil, &evs)
	if len(evs) != 3 || evs[0].State != "firing" || evs[0].Sent {
		t.Fatalf("failed send: %+v", evs)
	}
	if code := e.call("PATCH", "/ui/api/apps/music-bot/alerts/"+itoa(r.ID), map[string]any{"enabled": false}, &p); code != 200 || p.State != "ok" || p.Enabled {
		t.Fatalf("disable: %d %+v", code, p)
	}
	e.eval()
	if got := e.rule(r.ID); got.State != "ok" {
		t.Fatalf("disabled rule fired: %+v", got)
	}

	// Deleting the app drops its rules; evaluation keeps working.
	if code := e.call("DELETE", "/ui/api/apps/music-bot", nil, nil); code != 200 {
		t.Fatalf("delete app: %d", code)
	}
	e.eval()
	if rs, _ := e.st.AllRules(); len(rs) != 0 {
		t.Fatalf("rules left after app delete: %d", len(rs))
	}
}

func TestOfflineAlert(t *testing.T) {
	e := setup(t)
	rc := newReceiver(t)
	var c channelOut
	e.call("POST", "/ui/api/admin/channels", map[string]any{"name": "wh", "kind": "webhook", "url": rc.URL + "/wh"}, &c)

	cli, _ := e.connect("shard-0", "")
	waitReady(t, cli)
	var r ruleOut
	if code := e.call("POST", "/ui/api/apps/music-bot/alerts", map[string]any{"name": "Bot down", "kind": "offline", "for_secs": 1, "channels": []int64{c.ID}, "enabled": true}, &r); code != 201 {
		t.Fatalf("create: %d %s", code, r.Error)
	}
	e.eval()
	if got := e.rule(r.ID); got.State != "ok" || got.LastValue == nil || *got.LastValue != 0 {
		t.Fatalf("online: %+v", got)
	}
	cli.Close()
	eventually(t, "instance gone", func() bool { return e.svc.Online("music-bot") == 0 })
	e.eval()
	if got := e.rule(r.ID); got.State != "ok" {
		t.Fatalf("fired before for_secs: %+v", got)
	}
	time.Sleep(1100 * time.Millisecond)
	e.eval()
	if got := e.rule(r.ID); got.State != "firing" {
		t.Fatalf("should fire: %+v", got)
	}
	b := rc.bodies("/wh")
	if len(b) != 1 || b[0]["state"] != "firing" || b[0]["message"] != "[FIRING] music-bot: Bot down — no instances connected for 1s" || b[0]["threshold"] != 1.0 {
		t.Fatalf("offline webhook: %v", b)
	}

	cli2, _ := e.connect("shard-1", "")
	waitReady(t, cli2)
	e.eval()
	if got := e.rule(r.ID); got.State != "ok" {
		t.Fatalf("should resolve: %+v", got)
	}
	b = rc.bodies("/wh")
	if len(b) != 2 || b[1]["state"] != "ok" || b[1]["message"] != "[RESOLVED] music-bot: Bot down — back online (1 instance)" {
		t.Fatalf("resolved webhook: %v", b)
	}
	var evs []eventOut
	e.call("GET", "/ui/api/apps/music-bot/alerts/events", nil, &evs)
	if len(evs) != 2 || !evs[0].Sent || evs[0].State != "ok" {
		t.Fatalf("events: %+v", evs)
	}
	if code := e.call("DELETE", "/ui/api/apps/music-bot/alerts/"+itoa(r.ID), nil, nil); code != 200 {
		t.Fatalf("delete rule: %d", code)
	}
	var rules []ruleOut
	e.call("GET", "/ui/api/apps/music-bot/alerts", nil, &rules)
	if len(rules) != 0 {
		t.Fatalf("rule not deleted: %+v", rules)
	}
}
