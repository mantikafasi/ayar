package e2e

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"strings"
	"testing"
	"time"

	"github.com/mantikafasi/ayar/ayarclient"
)

// login signs in another user on a fresh cookie jar.
func (e *env) as(username, password string) *env {
	e.t.Helper()
	jar, _ := cookiejar.New(nil)
	o := *e
	o.ui, o.csrf = &http.Client{Jar: jar}, ""
	var login struct{ CSRF string }
	if code := o.call("POST", "/ui/api/login", map[string]string{"username": username, "password": password}, &login); code != 200 {
		e.t.Fatalf("login %s: %d", username, code)
	}
	o.csrf = login.CSRF
	return &o
}

func TestPermissions(t *testing.T) {
	e := setup(t)
	var other struct{ Key string }
	e.call("POST", "/ui/api/apps", map[string]string{"slug": "vps", "name": "VPS"}, &other)
	schema := `{"sections":[{"id":"g","fields":[{"key":"name","type":"string"},{"key":"build","type":"string","readonly":true}]}]}`
	for _, slug := range []string{"music-bot", "vps"} {
		req, _ := http.NewRequest("PUT", e.ts.URL+"/ui/api/apps/"+slug+"/schema", strings.NewReader(schema))
		req.Header.Set("X-CSRF-Token", e.csrf)
		resp, err := e.ui.Do(req)
		if err != nil || resp.StatusCode != 200 {
			t.Fatalf("schema %s: %v %d", slug, err, resp.StatusCode)
		}
		resp.Body.Close()
	}

	// Admin makes a user who may view music-bot only.
	var made struct{ ID int64 }
	if code := e.call("POST", "/ui/api/users", map[string]any{"username": "ali", "password": "password1", "role": "user",
		"access": map[string]string{"music-bot": "view"}}, &made); code != 201 {
		t.Fatalf("create user: %d", code)
	}
	ali := e.as("ali", "password1")

	var apps []struct {
		Slug, Access string
	}
	ali.call("GET", "/ui/api/apps", nil, &apps)
	if len(apps) != 1 || apps[0].Slug != "music-bot" || apps[0].Access != "view" {
		t.Fatalf("ali's apps: %+v", apps)
	}
	if code := ali.call("GET", "/ui/api/apps/vps", nil, nil); code != 404 {
		t.Fatalf("hidden app: %d", code)
	}
	if code := ali.call("PATCH", "/ui/api/apps/music-bot/values", map[string]any{"values": map[string]any{"name": "x"}}, nil); code != 403 {
		t.Fatalf("view can't edit: %d", code)
	}
	if code := ali.call("POST", "/ui/api/apps", map[string]string{"slug": "mine"}, nil); code != 403 {
		t.Fatalf("user can't create apps: %d", code)
	}
	if code := ali.call("GET", "/ui/api/users", nil, nil); code != 403 {
		t.Fatalf("user can't list users: %d", code)
	}

	// Edit access: values yes, key rotation and schema no, read-only field no.
	e.call("PUT", "/ui/api/users/"+itoa(made.ID)+"/access", map[string]string{"music-bot": "edit"}, nil)
	if code := ali.call("PATCH", "/ui/api/apps/music-bot/values", map[string]any{"values": map[string]any{"name": "x"}}, nil); code != 200 {
		t.Fatalf("edit: %d", code)
	}
	if code := ali.call("PATCH", "/ui/api/apps/music-bot/values", map[string]any{"values": map[string]any{"build": "x"}}, nil); code != 422 {
		t.Fatalf("readonly from dashboard: %d", code)
	}
	if code := ali.call("POST", "/ui/api/apps/music-bot/key", nil, nil); code != 403 {
		t.Fatalf("edit can't rotate: %d", code)
	}
	// The app itself may set a read-only field.
	if code := e.appCall(e.key, "POST", "/v1/settings", map[string]any{"values": map[string]any{"build": "v1.2"}}, nil); code != 200 {
		t.Fatalf("app sets readonly: %d", code)
	}

	// Last admin can't be demoted or deleted; nobody deletes themselves.
	var me struct{ ID int64 }
	e.call("GET", "/ui/api/me", nil, &me)
	if code := e.call("PATCH", "/ui/api/users/"+itoa(me.ID), map[string]string{"role": "user"}, nil); code != 409 {
		t.Fatalf("demote last admin: %d", code)
	}
	if code := e.call("DELETE", "/ui/api/users/"+itoa(me.ID), nil, nil); code != 409 {
		t.Fatalf("delete self: %d", code)
	}

	// Personal API token works without CSRF, and only as that user.
	var tok struct{ Token string }
	if code := e.call("POST", "/ui/api/me/tokens", map[string]string{"name": "agent"}, &tok); code != 201 || !strings.HasPrefix(tok.Token, "ayu_") {
		t.Fatalf("token: %d %q", code, tok.Token)
	}
	var created struct{ Key string }
	if code := e.appCall(tok.Token, "POST", "/ui/api/apps", map[string]string{"slug": "from-agent"}, &created); code != 201 || created.Key == "" {
		t.Fatalf("create app with token: %d", code)
	}
	if code := e.appCall(tok.Token, "POST", "/ui/api/me/tokens", map[string]string{"name": "x"}, nil); code != 403 {
		t.Fatalf("token can't mint tokens: %d", code)
	}

	// Removing access hides the app again; deleting the user ends their session.
	e.call("PUT", "/ui/api/users/"+itoa(made.ID)+"/access", map[string]string{}, nil)
	if code := ali.call("GET", "/ui/api/apps/music-bot", nil, nil); code != 404 {
		t.Fatalf("after revoke: %d", code)
	}
	e.call("DELETE", "/ui/api/users/"+itoa(made.ID), nil, nil)
	if code := ali.call("GET", "/ui/api/me", nil, nil); code != 401 {
		t.Fatalf("deleted user: %d", code)
	}
}

func TestMetrics(t *testing.T) {
	e := setup(t)
	now := time.Now().UnixMilli()
	var pts []map[string]any
	for i := 0; i < 60; i++ {
		pts = append(pts, map[string]any{"name": "players", "value": float64(i), "ts": now - int64(60-i)*1000})
	}
	if code := e.appCall(e.key, "POST", "/v1/metrics", map[string]any{"points": pts}, nil); code != 200 {
		t.Fatalf("post metrics: %d", code)
	}
	if code := e.appCall(e.key, "POST", "/v1/metrics", map[string]any{"points": []map[string]any{{"name": "bad name!", "value": 1}}}, nil); code != 400 {
		t.Fatalf("bad name: %d", code)
	}

	// The SDK sends gauges and counters over the WebSocket.
	cli, err := ayarclient.Connect(context.Background(), ayarclient.Options{URL: e.ts.URL, Key: e.key, Logger: e.quiet,
		MetricsEvery: time.Hour, Dashboard: []ayarclient.Panel{{Title: "Players", Metric: "players", Type: "area"}}})
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()
	ayarclient.Bind[BotSettings](cli)
	waitReady(t, cli)
	cli.Gauge("mem_mb", 41.5)
	cli.Count("commands", 2)
	cli.Count("commands", 3)
	if err := cli.FlushMetrics(context.Background()); err != nil {
		t.Fatal(err)
	}

	var info struct {
		Series []struct {
			Name string
			Last float64
		}
		Panels []struct{ Title, Type string }
	}
	eventually(t, "series", func() bool {
		e.call("GET", "/ui/api/apps/music-bot/metrics", nil, &info)
		return len(info.Series) == 3
	})
	last := map[string]float64{}
	for _, s := range info.Series {
		last[s.Name] = s.Last
	}
	if last["commands"] != 5 || last["mem_mb"] != 41.5 || last["players"] != 59 {
		t.Fatalf("last values: %v", last)
	}
	if len(info.Panels) != 1 || info.Panels[0].Type != "area" {
		t.Fatalf("panels from SDK: %+v", info.Panels)
	}

	var q struct {
		Step    int64
		Buckets []struct {
			TS int64
			V  float64
		}
	}
	e.call("GET", "/ui/api/apps/music-bot/metrics/query?name=players&agg=max&range=15m&points=15", nil, &q)
	if q.Step != 60000 || len(q.Buckets) == 0 || len(q.Buckets) > 3 {
		t.Fatalf("query: step %d, %d buckets", q.Step, len(q.Buckets))
	}
	if q.Buckets[len(q.Buckets)-1].V != 59 {
		t.Fatalf("max of last bucket: %v", q.Buckets)
	}
	e.call("GET", "/ui/api/apps/music-bot/metrics/query?name=players&agg=last&range=15m&points=15", nil, &q)
	if q.Buckets[len(q.Buckets)-1].V != 59 {
		t.Fatalf("last: %v", q.Buckets)
	}
}

func TestNewFieldTypes(t *testing.T) {
	e := setup(t)
	schema := `{"sections":[{"id":"look","description":"How it looks","fields":[
		{"key":"accent","type":"color","default":"#3B82F6"},
		{"key":"site","type":"url"},
		{"key":"owner","type":"email"},
		{"key":"restart_at","type":"time","default":"04:00"},
		{"key":"launch","type":"date"},
		{"key":"modules","type":"multiselect","options":["music","mod","fun"],"default":["fun","music"]},
		{"key":"aliases","type":"map","item":"string"},
		{"key":"volume","type":"int","min":0,"max":100,"widget":"slider","unit":"%"},
		{"key":"mode","type":"enum","options":["simple","advanced"],"widget":"segmented"},
		{"key":"expert","type":"string","show_if":{"key":"mode","equals":"advanced"}}
	]}]}`
	req, _ := http.NewRequest("PUT", e.ts.URL+"/ui/api/apps/music-bot/schema", strings.NewReader(schema))
	req.Header.Set("X-CSRF-Token", e.csrf)
	resp, err := e.ui.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("schema: %d %s", resp.StatusCode, body)
	}
	var app struct{ Values map[string]json.RawMessage }
	e.call("GET", "/ui/api/apps/music-bot", nil, &app)
	if string(app.Values["accent"]) != `"#3b82f6"` || string(app.Values["modules"]) != `["music","fun"]` {
		t.Fatalf("defaults: %s %s", app.Values["accent"], app.Values["modules"])
	}
	bad := map[string]any{"accent": "blue", "site": "ftp://x", "owner": "nope", "restart_at": "25:00",
		"launch": "2026-02-30", "modules": []string{"music", "nope"}, "aliases": map[string]any{"a": 1}, "volume": 101}
	var verr struct{ Errors map[string]string }
	if code := e.call("PATCH", "/ui/api/apps/music-bot/values", map[string]any{"values": bad}, &verr); code != 422 || len(verr.Errors) != len(bad) {
		t.Fatalf("bad values: %d %v", code, verr.Errors)
	}
	good := map[string]any{"accent": "#abc", "site": "https://example.com/x", "owner": "a@b.co", "restart_at": "23:59",
		"launch": "2027-01-01", "modules": []string{"mod"}, "aliases": map[string]any{"p": "play"}, "volume": 100}
	if code := e.call("PATCH", "/ui/api/apps/music-bot/values", map[string]any{"values": good}, nil); code != 200 {
		t.Fatalf("good values: %d", code)
	}
	e.call("GET", "/ui/api/apps/music-bot", nil, &app)
	if string(app.Values["accent"]) != `"#aabbcc"` || string(app.Values["aliases"]) != `{"p":"play"}` {
		t.Fatalf("stored: %s %s", app.Values["accent"], app.Values["aliases"])
	}

	// Widgets that don't fit the type are refused.
	req, _ = http.NewRequest("PUT", e.ts.URL+"/ui/api/apps/music-bot/schema",
		strings.NewReader(`{"sections":[{"id":"g","fields":[{"key":"x","type":"string","widget":"slider"}]}]}`))
	req.Header.Set("X-CSRF-Token", e.csrf)
	resp, _ = e.ui.Do(req)
	resp.Body.Close()
	if resp.StatusCode != 400 {
		t.Fatalf("bad widget: %d", resp.StatusCode)
	}
}

func TestSkillServed(t *testing.T) {
	e := setup(t)
	resp, err := http.Get(e.ts.URL + "/skill.md")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || strings.Contains(string(b), "{{AYAR_URL}}") {
		t.Fatalf("skill: %d", resp.StatusCode)
	}
	resp, _ = http.Get(e.ts.URL + "/skill/..%2Fembed.go")
	resp.Body.Close()
	if resp.StatusCode != 404 {
		t.Fatalf("traversal: %d", resp.StatusCode)
	}
}
