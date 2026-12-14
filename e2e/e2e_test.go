// Package e2e runs the real server and the Go SDK against each other.
package e2e

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mantikafasi/ayar/ayarclient"
	"github.com/mantikafasi/ayar/internal/core"
	"github.com/mantikafasi/ayar/internal/store"
	"github.com/mantikafasi/ayar/internal/web"
)

type BotSettings struct {
	Prefix      string        `ayar:"prefix" label:"Command prefix" default:"!" max_len:"5"`
	Maintenance bool          `ayar:"maintenance" label:"Maintenance mode"`
	Volume      int           `ayar:"volume" min:"0" max:"150" default:"80"`
	Cooldown    time.Duration `ayar:"cooldown" default:"30s" min:"1s"`
	Automod     string        `ayar:"automod" options:"off,low,high" default:"low" section:"moderation"`
	BannedWords []string      `ayar:"banned_words" label:"Banned words" section:"moderation"`
	Token       string        `ayar:"webhook" type:"secret" section:"moderation"`
}

type env struct {
	t     *testing.T
	st    *store.Store
	svc   *core.Service
	ts    *httptest.Server
	ui    *http.Client
	csrf  string
	key   string
	dir   string
	quiet *slog.Logger
}

func setup(t *testing.T) *env { t.Helper(); return setupWith(t, nil) }

func setupWith(t *testing.T, tweak func(*web.Server, string)) *env {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "ayar.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	if testing.Verbose() {
		quiet = slog.Default()
	}
	svc := core.New(st)
	srv := &web.Server{Svc: svc, Log: quiet}
	ts := httptest.NewUnstartedServer(nil)
	if tweak != nil {
		tweak(srv, "http://"+ts.Listener.Addr().String())
	}
	ts.Config.Handler = srv.Handler()
	ts.Start()
	t.Cleanup(ts.Close)

	hash, _ := web.HashPassword("correct horse")
	if _, err := st.CreateUser("manti", hash, store.RoleAdmin); err != nil {
		t.Fatal(err)
	}
	jar, _ := cookiejar.New(nil)
	e := &env{t: t, st: st, svc: svc, ts: ts, ui: &http.Client{Jar: jar}, dir: dir, quiet: quiet}

	var login struct{ CSRF string }
	if code := e.call("POST", "/ui/api/login", map[string]string{"username": "manti", "password": "correct horse"}, &login); code != 200 {
		t.Fatalf("login: %d", code)
	}
	e.csrf = login.CSRF
	var created struct{ Key string }
	if code := e.call("POST", "/ui/api/apps", map[string]string{"slug": "music-bot", "name": "Music bot"}, &created); code != 201 {
		t.Fatalf("create app: %d", code)
	}
	if !strings.HasPrefix(created.Key, "ayk_music-bot_") {
		t.Fatalf("key format: %q", created.Key)
	}
	e.key = created.Key
	return e
}

// call makes a browser API call with the session cookie and CSRF header.
func (e *env) call(method, path string, body, out any) int {
	e.t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, e.ts.URL+path, rd)
	req.Header.Set("Content-Type", "application/json")
	if e.csrf != "" {
		req.Header.Set("X-CSRF-Token", e.csrf)
	}
	resp, err := e.ui.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	if out != nil {
		json.NewDecoder(resp.Body).Decode(out)
	}
	return resp.StatusCode
}

func (e *env) appCall(key, method, path string, body, out any) int {
	e.t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, e.ts.URL+path, rd)
	req.Header.Set("Authorization", "Bearer "+key)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	if out != nil {
		json.NewDecoder(resp.Body).Decode(out)
	}
	return resp.StatusCode
}

func (e *env) connect(instance, cache string) (*ayarclient.Client, *ayarclient.Settings[BotSettings]) {
	e.t.Helper()
	cli, err := ayarclient.Connect(context.Background(), ayarclient.Options{
		URL: e.ts.URL, Key: e.key, CacheFile: cache, Instance: instance, Logger: e.quiet,
		MinBackoff: 20 * time.Millisecond, MaxBackoff: 200 * time.Millisecond,
	})
	if err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(func() { cli.Close() })
	cfg := ayarclient.Bind[BotSettings](cli)
	return cli, cfg
}

func waitReady(t *testing.T, cli *ayarclient.Client) {
	t.Helper()
	select {
	case <-cli.Ready():
	case <-time.After(5 * time.Second):
		t.Fatal("client never became ready")
	}
}

func eventually(t *testing.T, what string, f func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if f() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func (e *env) save(values map[string]any) int {
	var res map[string]any
	return e.call("PATCH", "/ui/api/apps/music-bot/values", map[string]any{"values": values}, &res)
}

func TestLiveChanges(t *testing.T) {
	e := setup(t)
	cache := filepath.Join(e.dir, "cache.json")
	cli, cfg := e.connect("shard-0", cache)
	waitReady(t, cli)

	// The SDK sent its schema; the server applied defaults.
	if got := cfg.Get(); got.Prefix != "!" || got.Volume != 80 || got.Cooldown != 30*time.Second || got.Automod != "low" {
		t.Fatalf("defaults: %+v", got)
	}
	var app struct {
		Schema struct {
			Sections []struct{ ID string }
		}
		Values    map[string]json.RawMessage
		Instances []struct{ Instance string }
	}
	e.call("GET", "/ui/api/apps/music-bot", nil, &app)
	if len(app.Schema.Sections) != 2 || app.Schema.Sections[1].ID != "moderation" {
		t.Fatalf("schema not stored: %+v", app.Schema)
	}
	if len(app.Instances) != 1 || app.Instances[0].Instance != "shard-0" {
		t.Fatalf("instances: %+v", app.Instances)
	}

	maint := make(chan [2]any, 1)
	cfg.OnChange("maintenance", func(old, new any) { maint <- [2]any{old, new} })

	if code := e.save(map[string]any{"prefix": "?", "maintenance": true, "banned_words": []string{"spam"}}); code != 200 {
		t.Fatalf("save: %d", code)
	}
	select {
	case ch := <-maint:
		if ch[0] != false || ch[1] != true {
			t.Fatalf("OnChange got %v", ch)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("OnChange not called")
	}
	if got := cfg.Get(); got.Prefix != "?" || !got.Maintenance || len(got.BannedWords) != 1 {
		t.Fatalf("after save: %+v", got)
	}

	// Cache file has the new values.
	b, _ := os.ReadFile(cache)
	if !strings.Contains(string(b), `"?"`) {
		t.Fatalf("cache not written: %s", b)
	}
	if fi, _ := os.Stat(cache); fi.Mode().Perm() != 0o600 {
		t.Fatalf("cache mode %v", fi.Mode().Perm())
	}

	// Validation errors come back per field and nothing changes.
	var bad struct{ Errors map[string]string }
	if code := e.call("PATCH", "/ui/api/apps/music-bot/values", map[string]any{"values": map[string]any{"prefix": "waytoolong", "volume": 500}}, &bad); code != 422 {
		t.Fatalf("expected 422, got %d", code)
	}
	if bad.Errors["prefix"] == "" || bad.Errors["volume"] == "" {
		t.Fatalf("errors: %+v", bad.Errors)
	}

	// The app changes its own setting.
	if err := cli.Set(context.Background(), "prefix", "$"); err != nil {
		t.Fatal(err)
	}
	eventually(t, "own set to arrive", func() bool { return cfg.Get().Prefix == "$" })
	err := cli.Set(context.Background(), "volume", 999)
	if se, ok := err.(*ayarclient.SetError); !ok || se.Errors["volume"] == "" {
		t.Fatalf("expected SetError, got %v", err)
	}

	// History shows who changed what, and revert works.
	var hist []struct {
		ID    int64
		Key   string
		Actor string
		New   json.RawMessage
	}
	e.call("GET", "/ui/api/apps/music-bot/history", nil, &hist)
	if len(hist) == 0 || hist[0].Key != "prefix" || hist[0].Actor != "app:shard-0" {
		t.Fatalf("history: %+v", hist)
	}
	if code := e.call("POST", "/ui/api/apps/music-bot/history/"+itoa(hist[0].ID)+"/revert", nil, nil); code != 200 {
		t.Fatalf("revert: %d", code)
	}
	eventually(t, "revert to arrive", func() bool { return cfg.Get().Prefix == "?" })

	// Secrets never go back to the browser, but the app gets them.
	e.save(map[string]any{"webhook": "https://hooks.example/abc"})
	eventually(t, "secret to arrive", func() bool { return cfg.Get().Token == "https://hooks.example/abc" })
	var app2 struct {
		Values     map[string]json.RawMessage
		SecretsSet []string `json:"secrets_set"`
	}
	e.call("GET", "/ui/api/apps/music-bot", nil, &app2)
	if string(app2.Values["webhook"]) != "null" || len(app2.SecretsSet) != 1 {
		t.Fatalf("secret leaked to UI: %s %v", app2.Values["webhook"], app2.SecretsSet)
	}
	e.call("GET", "/ui/api/apps/music-bot/history", nil, &hist)
	if strings.Contains(string(hist[0].New), "hooks.example") {
		t.Fatalf("secret leaked in history: %s", hist[0].New)
	}
}

func itoa(n int64) string { return strings.TrimSpace(string(must(json.Marshal(n)))) }

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

func TestTwoInstancesBothGetChanges(t *testing.T) {
	e := setup(t)
	a, cfgA := e.connect("shard-0", "")
	b, cfgB := e.connect("shard-1", "")
	waitReady(t, a)
	waitReady(t, b)
	eventually(t, "two instances online", func() bool { return e.svc.Online("music-bot") == 2 })
	e.save(map[string]any{"volume": 42})
	eventually(t, "both instances updated", func() bool { return cfgA.Get().Volume == 42 && cfgB.Get().Volume == 42 })
}

func TestReconnectResync(t *testing.T) {
	e := setup(t)
	cli, cfg := e.connect("shard-0", filepath.Join(e.dir, "cache.json"))
	waitReady(t, cli)
	revBefore := cli.Rev()

	// Drop the connection (non-fatal) and change things while the app is away.
	e.svc.Kick("music-bot", "test_drop", "dropping for test")
	eventually(t, "client offline", func() bool { return cli.State() != ayarclient.StateOnline })
	e.save(map[string]any{"prefix": "%"})
	e.save(map[string]any{"maintenance": true})

	eventually(t, "client catches up", func() bool {
		g := cfg.Get()
		return cli.State() == ayarclient.StateOnline && g.Prefix == "%" && g.Maintenance
	})
	_, serverRev, _ := e.st.Values("music-bot")
	if cli.Rev() != serverRev || serverRev != revBefore+2 {
		t.Fatalf("rev: client %d server %d before %d", cli.Rev(), serverRev, revBefore)
	}
}

func TestSnapshotAfterPruneAndOfflineStart(t *testing.T) {
	e := setup(t)
	cache := filepath.Join(e.dir, "cache.json")
	cli, _ := e.connect("shard-0", cache)
	waitReady(t, cli)
	e.save(map[string]any{"prefix": "&"})
	eventually(t, "cache has &", func() bool { return cachedPrefix(cache) == "&" })
	cli.Close()

	// While the app is down: a change, then the history log is pruned away.
	e.save(map[string]any{"prefix": "+"})
	if _, err := e.st.Prune(time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}

	// Offline start: the server URL points nowhere, values come from the cache.
	off, err := ayarclient.Connect(context.Background(), ayarclient.Options{URL: "http://127.0.0.1:1", Key: e.key, CacheFile: cache, Logger: e.quiet})
	if err != nil {
		t.Fatal(err)
	}
	offCfg := ayarclient.Bind[BotSettings](off)
	if offCfg.Get().Prefix != "&" {
		t.Fatalf("offline start: prefix %q", offCfg.Get().Prefix)
	}
	off.Close()

	// Back online: the log can't cover the gap, so a full snapshot is sent.
	cli2, cfg2 := e.connect("shard-0", cache)
	waitReady(t, cli2)
	if cfg2.Get().Prefix != "+" {
		t.Fatalf("after snapshot: %q", cfg2.Get().Prefix)
	}
}

func TestKeyRotationAndHTTPAPI(t *testing.T) {
	e := setup(t)
	cli, _ := e.connect("shard-0", "")
	waitReady(t, cli)

	// Plain HTTP API.
	var got struct {
		Rev    int64
		Values map[string]json.RawMessage
	}
	if code := e.appCall(e.key, "GET", "/v1/settings", nil, &got); code != 200 || string(got.Values["prefix"]) != `"!"` {
		t.Fatalf("GET /v1/settings: %d %+v", code, got)
	}
	if code := e.appCall(e.key, "POST", "/v1/settings", map[string]any{"values": map[string]any{"prefix": ">"}}, nil); code != 200 {
		t.Fatalf("POST /v1/settings: %d", code)
	}
	if code := e.appCall("ayk_music-bot_wrong", "GET", "/v1/settings", nil, nil); code != 401 {
		t.Fatalf("bad key: %d", code)
	}

	// Rotation: old key stops working and open connections close.
	var rot struct{ Key string }
	e.call("POST", "/ui/api/apps/music-bot/key", nil, &rot)
	if rot.Key == "" || rot.Key == e.key {
		t.Fatal("no new key")
	}
	eventually(t, "old connection closed", func() bool { return e.svc.Online("music-bot") == 0 })
	if code := e.appCall(e.key, "GET", "/v1/settings", nil, nil); code != 401 {
		t.Fatalf("old key still works: %d", code)
	}
	if code := e.appCall(rot.Key, "GET", "/v1/settings", nil, nil); code != 200 {
		t.Fatalf("new key: %d", code)
	}
}

func TestBrowserAuth(t *testing.T) {
	e := setup(t)
	// Writes without the CSRF header are refused.
	csrf := e.csrf
	e.csrf = ""
	if code := e.call("POST", "/ui/api/apps", map[string]string{"slug": "x"}, nil); code != 403 {
		t.Fatalf("no csrf: %d", code)
	}
	e.csrf = csrf
	// Not signed in.
	resp, _ := http.Get(e.ts.URL + "/ui/api/apps")
	if resp.StatusCode != 401 {
		t.Fatalf("anonymous: %d", resp.StatusCode)
	}
	// Wrong password, then rate limit after 10 tries from one IP.
	anon := &http.Client{}
	last := 0
	for i := 0; i < 12; i++ {
		r, _ := anon.Post(e.ts.URL+"/ui/api/login", "application/json", strings.NewReader(`{"username":"manti","password":"nope"}`))
		last = r.StatusCode
		r.Body.Close()
	}
	if last != 429 {
		t.Fatalf("expected rate limit, last status %d", last)
	}
	// Logout ends the session.
	e.call("POST", "/ui/api/logout", nil, nil)
	if code := e.call("GET", "/ui/api/me", nil, nil); code != 401 {
		t.Fatalf("after logout: %d", code)
	}
}

func TestSSEEvents(t *testing.T) {
	e := setup(t)
	req, _ := http.NewRequest("GET", e.ts.URL+"/ui/events", nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	resp, err := e.ui.Do(req.WithContext(ctx))
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("events: %v %v", err, resp)
	}
	defer resp.Body.Close()
	lines := make(chan string, 32)
	go func() {
		sc := bufio.NewScanner(resp.Body)
		for sc.Scan() {
			if l, ok := strings.CutPrefix(sc.Text(), "data: "); ok {
				lines <- l
			}
		}
	}()
	cli, _ := e.connect("shard-0", "")
	waitReady(t, cli)
	e.save(map[string]any{"prefix": "~"})
	seen := map[string]bool{}
	timeout := time.After(3 * time.Second)
	for !(seen["presence"] && seen["change"] && seen["schema"]) {
		select {
		case l := <-lines:
			var ev core.Event
			json.Unmarshal([]byte(l), &ev)
			seen[ev.Type] = true
		case <-timeout:
			t.Fatalf("events seen: %v", seen)
		}
	}
}

func TestSchemaMigrationFromApp(t *testing.T) {
	e := setup(t)
	e.save(map[string]any{}) // no schema yet → conflict
	// Upload a schema in the dashboard first (the non-Go path).
	body := `{"sections":[{"id":"general","fields":[{"key":"prefix","type":"string","default":"!!"},{"key":"old_thing","type":"int"}]}]}`
	req, _ := http.NewRequest("PUT", e.ts.URL+"/ui/api/apps/music-bot/schema", strings.NewReader(body))
	req.Header.Set("X-CSRF-Token", e.csrf)
	resp, err := e.ui.Do(req)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("upload schema: %v %d", err, resp.StatusCode)
	}
	e.save(map[string]any{"prefix": "toolongnow"})
	// Now the Go app connects with its struct schema (prefix max_len 5).
	cli, cfg := e.connect("shard-0", "")
	waitReady(t, cli)
	if cfg.Get().Prefix != "!" {
		t.Fatalf("prefix should be reset to the new default, got %q", cfg.Get().Prefix)
	}
	var hist []struct{ Key, Note string }
	e.call("GET", "/ui/api/apps/music-bot/history", nil, &hist)
	found := false
	for _, h := range hist {
		if h.Key == "prefix" && strings.Contains(h.Note, "reset to default") {
			found = true
		}
	}
	if !found {
		t.Fatalf("no migration note in history: %+v", hist)
	}
	// The removed key is kept as an orphan in storage but not sent to the app.
	vals, _, _ := e.st.Values("music-bot")
	if _, ok := vals["old_thing"]; !ok {
		t.Fatal("orphan deleted")
	}
	if cli.Value("old_thing") != nil {
		t.Fatal("orphan sent to app")
	}
}

func cachedPrefix(path string) string {
	b, _ := os.ReadFile(path)
	var cf struct{ Values map[string]json.RawMessage }
	json.Unmarshal(b, &cf)
	var p string
	json.Unmarshal(cf.Values["prefix"], &p)
	return p
}
