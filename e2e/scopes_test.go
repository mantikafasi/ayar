package e2e

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"github.com/mantikafasi/ayar/ayarclient"
	"github.com/mantikafasi/ayar/internal/store"
	"github.com/mantikafasi/ayar/internal/web"
)

type HostSettings struct {
	Greeting string `ayar:"greeting" default:"hello" scoped:"true"`
	Volume   int    `ayar:"volume" default:"50" min:"0" max:"100" scoped:"true"`
	Token    string `ayar:"token" type:"secret" scoped:"true"`
	Region   string `ayar:"region" default:"eu"`
}

func (e *env) connectScoped(instance string) (*ayarclient.Client, *ayarclient.Settings[HostSettings]) {
	e.t.Helper()
	cli, err := ayarclient.Connect(context.Background(), ayarclient.Options{
		URL: e.ts.URL, Key: e.key, Instance: instance, Logger: e.quiet,
		MinBackoff: 20 * time.Millisecond, MaxBackoff: 200 * time.Millisecond,
		Scope: &ayarclient.Scope{Label: "Host"},
		Actions: []ayarclient.Action{
			{ID: "restart", Label: "Restart", Danger: true, Confirm: "Restart it?"},
			{ID: "say", Scoped: true, Fields: []ayarclient.ActionField{{Key: "text", Type: "string", Required: true}}},
			{ID: "ping", Target: "all", Timeout: "2s"},
			{ID: "wipe", Access: "manage"},
		},
	})
	if err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(func() { cli.Close() })
	return cli, ayarclient.Bind[HostSettings](cli)
}

func TestScopes(t *testing.T) {
	e := setup(t)
	cli, cfg := e.connectScoped("a")
	waitReady(t, cli)

	if err := cli.ReportScopes(context.Background(), []ayarclient.ScopeInfo{{ID: "web-1", Name: "Web 1"}, {ID: "db-1", Name: "Database"}}); err != nil {
		t.Fatal(err)
	}
	var scopes []struct {
		ID, Name  string
		Overrides int
	}
	eventually(t, "scopes listed", func() bool {
		e.call("GET", "/ui/api/apps/music-bot/scopes", nil, &scopes)
		return len(scopes) == 2
	})
	if scopes[0].Name != "Database" || scopes[1].ID != "web-1" {
		t.Fatalf("scopes: %+v", scopes)
	}

	changed := make(chan string, 10)
	cli.OnScopeChange(func(scope string, keys []string) { changed <- scope + ":" + strings.Join(keys, ",") })

	// Override from the dashboard.
	if code := e.call("PATCH", "/ui/api/apps/music-bot/scopes/web-1", map[string]any{"values": map[string]any{"greeting": "hi web", "token": "s3cret"}}, nil); code != 200 {
		t.Fatalf("override: %d", code)
	}
	eventually(t, "override applied", func() bool { return cfg.For("web-1").Greeting == "hi web" })
	if cfg.For("web-1").Token != "s3cret" || cfg.For("web-1").Volume != 50 || cfg.For("db-1").Greeting != "hello" || cfg.Get().Greeting != "hello" {
		t.Fatalf("resolved: %+v %+v %+v", cfg.For("web-1"), cfg.For("db-1"), cfg.Get())
	}
	// Global change reaches scopes without an override.
	e.call("PATCH", "/ui/api/apps/music-bot/values", map[string]any{"values": map[string]any{"greeting": "hey", "volume": 70}}, nil)
	eventually(t, "global applied", func() bool { return cfg.Get().Greeting == "hey" })
	if cfg.For("db-1").Greeting != "hey" || cfg.For("web-1").Greeting != "hi web" || cfg.For("web-1").Volume != 70 {
		t.Fatalf("after global change: %+v %+v", cfg.For("db-1"), cfg.For("web-1"))
	}
	// Non-scoped key can't be overridden; out-of-range value is refused.
	if code := e.call("PATCH", "/ui/api/apps/music-bot/scopes/web-1", map[string]any{"values": map[string]any{"region": "us"}}, nil); code != 422 {
		t.Fatalf("unscoped override: %d", code)
	}
	if code := e.call("PATCH", "/ui/api/apps/music-bot/scopes/web-1", map[string]any{"values": map[string]any{"volume": 500}}, nil); code != 422 {
		t.Fatalf("bad override: %d", code)
	}
	// Secrets are hidden from the browser.
	var one struct {
		Values     map[string]json.RawMessage
		SecretsSet []string `json:"secrets_set"`
	}
	e.call("GET", "/ui/api/apps/music-bot/scopes/web-1", nil, &one)
	if string(one.Values["token"]) != "null" || len(one.SecretsSet) != 1 {
		t.Fatalf("secret leaked: %+v", one)
	}

	// The app sets its own override, then removes one.
	if err := cli.SetFor(context.Background(), "db-1", map[string]any{"volume": 10}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "app override", func() bool { return cfg.For("db-1").Volume == 10 })
	if code := e.call("PATCH", "/ui/api/apps/music-bot/scopes/web-1", map[string]any{"values": map[string]any{"greeting": nil}}, nil); code != 200 {
		t.Fatal("remove override")
	}
	eventually(t, "override removed", func() bool { return cfg.For("web-1").Greeting == "hey" })

	// A second instance gets the overrides in its snapshot.
	cli2, cfg2 := e.connectScoped("b")
	waitReady(t, cli2)
	if cfg2.For("db-1").Volume != 10 || cfg2.For("web-1").Token != "s3cret" {
		t.Fatalf("snapshot overrides: %+v %+v", cfg2.For("db-1"), cfg2.For("web-1"))
	}
	// History records scope; revert an override change.
	var hist []struct {
		ID    int64
		Scope string
		Key   string
	}
	e.call("GET", "/ui/api/apps/music-bot/history", nil, &hist)
	var revertID int64
	for _, h := range hist {
		if h.Scope == "db-1" && h.Key == "volume" {
			revertID = h.ID
		}
	}
	if revertID == 0 {
		t.Fatalf("history: %+v", hist)
	}
	e.call("POST", "/ui/api/apps/music-bot/history/"+itoa(revertID)+"/revert", nil, nil)
	eventually(t, "revert removes the new override", func() bool { return cfg.For("db-1").Volume == 70 })

	// Deleting a scope drops its overrides.
	if code := e.call("DELETE", "/ui/api/apps/music-bot/scopes/web-1", nil, nil); code != 200 {
		t.Fatal("delete scope")
	}
	eventually(t, "scope deleted", func() bool { return cfg2.For("web-1").Token == "" })

	// HTTP API sees overrides too.
	var got struct {
		Scoped map[string]map[string]json.RawMessage
	}
	e.appCall(e.key, "PATCH", "/v1/settings", nil, nil)
	e.appCall(e.key, "POST", "/v1/settings", map[string]any{"scope": "edge", "values": map[string]any{"greeting": "edge!"}}, nil)
	e.appCall(e.key, "GET", "/v1/settings", nil, &got)
	if string(got.Scoped["edge"]["greeting"]) != `"edge!"` {
		t.Fatalf("http scoped: %+v", got.Scoped)
	}
	select {
	case <-changed:
	default:
		t.Fatal("OnScopeChange never fired")
	}
}

func TestActions(t *testing.T) {
	e := setup(t)
	if code := e.call("POST", "/ui/api/apps/music-bot/actions/restart", map[string]any{}, nil); code != 409 {
		t.Fatalf("no schema/instance: %d", code)
	}
	cli, _ := e.connectScoped("a")
	cli.Handle("restart", func(ctx context.Context, r *ayarclient.ActionRequest) (string, error) {
		r.Printf("stopping\nstarting\n")
		return "restarted by " + r.By, nil
	})
	cli.Handle("say", func(ctx context.Context, r *ayarclient.ActionRequest) (string, error) {
		var in struct{ Text string }
		r.Decode(&in)
		if in.Text == "boom" {
			return "", context.DeadlineExceeded
		}
		return r.Scope + " said " + in.Text, nil
	})
	waitReady(t, cli)
	cli2, _ := e.connectScoped("b") // no handlers: answers that it has none
	waitReady(t, cli2)

	type run struct {
		ID      int64
		Status  string
		Message string
		Results []struct {
			Instance string
			OK       bool
			Output   string
		}
	}
	waitRun := func(id int64) run {
		var r run
		eventually(t, "run finished", func() bool {
			var runs []run
			e.call("GET", "/ui/api/apps/music-bot/runs", nil, &runs)
			for _, x := range runs {
				if x.ID == id && x.Status != "running" {
					r = x
					return true
				}
			}
			return false
		})
		return r
	}
	var r run
	if code := e.call("POST", "/ui/api/apps/music-bot/actions/restart", map[string]any{}, &r); code != 202 {
		t.Fatalf("run: %d", code)
	}
	r = waitRun(r.ID)
	if r.Status != "ok" || r.Message != "restarted by manti" || len(r.Results) != 1 || r.Results[0].Instance != "a" || !strings.Contains(r.Results[0].Output, "starting") {
		t.Fatalf("restart: %+v", r)
	}
	// Scoped action needs a scope and valid inputs.
	if code := e.call("POST", "/ui/api/apps/music-bot/actions/say", map[string]any{"params": map[string]any{"text": "x"}}, nil); code != 400 {
		t.Fatalf("missing scope: %d", code)
	}
	if code := e.call("POST", "/ui/api/apps/music-bot/actions/say", map[string]any{"scope": "web-1"}, nil); code != 422 {
		t.Fatalf("missing input: %d", code)
	}
	e.call("POST", "/ui/api/apps/music-bot/actions/say", map[string]any{"scope": "web-1", "params": map[string]any{"text": "hi"}}, &r)
	if r = waitRun(r.ID); r.Status != "ok" || r.Message != "web-1 said hi" {
		t.Fatalf("say: %+v", r)
	}
	e.call("POST", "/ui/api/apps/music-bot/actions/say", map[string]any{"scope": "web-1", "params": map[string]any{"text": "boom"}}, &r)
	if r = waitRun(r.ID); r.Status != "error" {
		t.Fatalf("failing handler: %+v", r)
	}
	// Target all: one instance has no handler, so the run is an error with two results.
	e.call("POST", "/ui/api/apps/music-bot/actions/ping", map[string]any{}, &r)
	if r = waitRun(r.ID); r.Status != "error" || len(r.Results) != 2 {
		t.Fatalf("ping all: %+v", r)
	}
	if code := e.call("POST", "/ui/api/apps/music-bot/actions/nope", map[string]any{}, nil); code != 404 {
		t.Fatalf("unknown action: %d", code)
	}
	// Edit users can run edit actions but not manage ones.
	var made struct{ ID int64 }
	e.call("POST", "/ui/api/users", map[string]any{"username": "ed", "password": "password1", "role": "user", "access": map[string]string{"music-bot": "edit"}}, &made)
	ed := e.as("ed", "password1")
	if code := ed.call("POST", "/ui/api/apps/music-bot/actions/wipe", map[string]any{}, nil); code != 403 {
		t.Fatalf("manage action as edit: %d", code)
	}
	if code := ed.call("POST", "/ui/api/apps/music-bot/actions/restart", map[string]any{}, &r); code != 202 {
		t.Fatalf("edit action as edit: %d", code)
	}
}

func TestActionTimeoutAndDisconnect(t *testing.T) {
	e := setup(t)
	cli, _ := e.connectScoped("a")
	block := make(chan struct{})
	cli.Handle("ping", func(ctx context.Context, r *ayarclient.ActionRequest) (string, error) { <-block; return "late", nil })
	waitReady(t, cli)
	var r struct {
		ID      int64
		Status  string
		Message string
	}
	e.call("POST", "/ui/api/apps/music-bot/actions/ping", map[string]any{}, &r)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		var runs []struct {
			ID     int64
			Status string
		}
		e.call("GET", "/ui/api/apps/music-bot/runs", nil, &runs)
		if len(runs) > 0 && runs[0].Status == "timeout" {
			close(block)
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	close(block)
	t.Fatal("run never timed out")
}

func TestSecretsEncryptedAtRest(t *testing.T) {
	key, _ := store.ParseKey(store.NewKey())
	box, _ := store.NewBox(key)
	e := setupWith(t, func(s *web.Server, _ string) { s.Svc.Store.SetBox(box) })
	cli, cfg := e.connectScoped("a")
	waitReady(t, cli)
	e.call("PATCH", "/ui/api/apps/music-bot/values", map[string]any{"values": map[string]any{"token": "topsecret", "greeting": "plain-greeting"}}, nil)
	e.call("PATCH", "/ui/api/apps/music-bot/scopes/x", map[string]any{"values": map[string]any{"token": "scopedsecret"}}, nil)
	eventually(t, "secret delivered", func() bool { return cfg.Get().Token == "topsecret" && cfg.For("x").Token == "scopedsecret" })

	db, err := sql.Open("sqlite", "file:"+e.dir+"/ayar.db?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var dump strings.Builder
	for _, q := range []string{`SELECT value FROM settings`, `SELECT COALESCE(old_value,'')||new_value FROM changes`} {
		rows, err := db.Query(q)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var v string
			rows.Scan(&v)
			dump.WriteString(v + "\n")
		}
		rows.Close()
	}
	if strings.Contains(dump.String(), "topsecret") || strings.Contains(dump.String(), "scopedsecret") {
		t.Fatal("secret stored in plain text")
	}
	if !strings.Contains(dump.String(), "plain-greeting") {
		t.Fatal("non-secret should stay readable")
	}
	// History still works (masked) and a reconnecting client still gets the secret.
	cli2, cfg2 := e.connectScoped("b")
	waitReady(t, cli2)
	if cfg2.Get().Token != "topsecret" {
		t.Fatalf("decrypt on read: %q", cfg2.Get().Token)
	}
}
