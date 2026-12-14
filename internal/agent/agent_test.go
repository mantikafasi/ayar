package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

const goodConfig = `{
  "url": "https://settings.example.com",
  "key": "ayk_web-1_abc",
  "schema": {"sections": [{"id": "main", "fields": [
    {"key": "server_name", "type": "string", "default": "example.com"},
    {"key": "max-body", "type": "int", "default": 10},
    {"key": "gzip", "type": "bool", "default": true},
    {"key": "allowed_ips", "type": "list"},
    {"key": "limits", "type": "map", "item": "int"},
    {"key": "smtp_password", "type": "secret"},
    {"key": "api_token", "type": "secret"}
  ]}]},
  "hooks": [
    {"name": "nginx", "keys": ["server_name", "max-body"], "run": ["/bin/true"]},
    {"name": "mail", "keys": ["smtp_password"], "secrets": ["smtp_password"], "run": ["/bin/true"], "timeout": "5s"}
  ],
  "actions": [
    {"id": "restart", "label": "Restart", "confirm": "Sure?", "danger": true, "run": ["/bin/echo", "restarted"]},
    {"id": "greet", "fields": [{"key": "who-to", "type": "string", "required": true}, {"key": "times", "type": "int", "default": 1}],
     "run": ["/usr/bin/printenv", "AYAR_PARAM_WHO_TO"], "timeout": 10}
  ],
  "metrics": {"mounts": ["/", "/var/lib"]}
}`

func mustParse(t *testing.T, s string) *Config {
	t.Helper()
	c, err := Parse([]byte(s))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestParseGood(t *testing.T) {
	c := mustParse(t, goodConfig)
	if got := time.Duration(c.Hooks[0].Timeout); got != DefaultHookTimeout {
		t.Errorf("default hook timeout %s", got)
	}
	if got := time.Duration(c.Actions[1].Timeout); got != 10*time.Second {
		t.Errorf("numeric timeout %s", got)
	}
	if time.Duration(c.Metrics.Every) != DefaultMetricsEvery || !c.Metrics.On() {
		t.Errorf("metrics defaults: %+v", c.Metrics)
	}
	// The schema sent to the server carries the actions (without commands)
	// and a default dashboard.
	var doc map[string]any
	json.Unmarshal(c.SchemaDoc(), &doc)
	if doc["dashboard"] == nil {
		t.Error("no dashboard in the schema document")
	}
	if strings.Contains(string(c.SchemaDoc()), "/bin/echo") || strings.Contains(string(c.SchemaDoc()), "\"run\"") {
		t.Errorf("commands leaked into the schema sent to the server: %s", c.SchemaDoc())
	}
	a, ok := c.ParsedSchema().Action("restart")
	if !ok || !a.Danger || a.Confirm != "Sure?" || a.TimeoutDuration() != 65*time.Second {
		t.Errorf("action in schema: %+v", a)
	}
	if !strings.Contains(string(c.SchemaDoc()), "disk_used_percent_var_lib") {
		t.Error("dashboard misses the /var/lib disk")
	}
}

func TestParseErrors(t *testing.T) {
	cases := []struct {
		name, cfg string
		want      []string
	}{
		{"syntax", "{\n  \"url\": \"x\",\n  oops\n}", []string{"line 3, column 3"}},
		{"unknown field", `{"url":"https://a","key":"k","schema":{"sections":[{"id":"s","fields":[]}]},"hoooks":[]}`, []string{`unknown field "hoooks"`}},
		{"bad schema", `{"url":"https://a","key":"k","schema":{"sections":[{"id":"s","fields":[{"key":"x","type":"nope"}]}]}}`, []string{`field "x": unknown type "nope"`}},
		{"no schema", `{"url":"https://a","key":"k"}`, []string{"schema: missing"}},
		{"schema actions", `{"url":"https://a","key":"k","schema":{"sections":[{"id":"s","fields":[]}],"actions":[]}}`, []string{"top-level \"actions\""}},
		{"many problems", `{"url":"ftp://a","key":"k","key_file":"rel","schema":{"sections":[{"id":"s","fields":[
			{"key":"a","type":"string"},{"key":"pw","type":"secret"},{"key":"changed","type":"string"},{"key":"x-y","type":"int"},{"key":"x_y","type":"int"}]}]},
			"hooks":[{"name":"h","keys":["a","zzz"],"run":["true"]},{"name":"h","run":["/bin/true"]},{"name":"s","keys":["a"],"secrets":["a"],"run":["/bin/true"],"timeout":"2h"}],
			"actions":[{"id":"Bad","run":[]},{"id":"ok","run":["/bin/true"],"timeout":"20m"}],
			"metrics":{"every":"1s","mounts":["var"]}}`,
			[]string{"url: scheme", "set only one", "key_file: must be an absolute path", `keys: "zzz" is not a setting`,
				"must be an absolute path (commands are not run through a shell", "duplicate hook name", "needs keys to watch",
				`"a" is not a secret setting`, "timeout must be between 1s and 1h0m0s", "id must start with a lowercase letter",
				"run: missing", "timeout must be between 1s and 9m0s", "metrics.every: at least 5s", `"var" must be an absolute path`,
				"AYAR_CHANGED, which the agent uses itself", `"x-y" and "x_y" both become the env var AYAR_X_Y`}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Parse([]byte(tc.cfg))
			if err == nil {
				t.Fatal("no error")
			}
			for _, w := range tc.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("error does not mention %q:\n%v", w, err)
				}
			}
		})
	}
}

func TestEnvName(t *testing.T) {
	for in, want := range map[string]string{"server_name": "AYAR_SERVER_NAME", "max-body": "AYAR_MAX_BODY", "a1": "AYAR_A1"} {
		if got := EnvName("AYAR_", in); got != want {
			t.Errorf("%s: %s, want %s", in, got, want)
		}
	}
}

func envMap(env []string) map[string]string {
	m := map[string]string{}
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		m[k] = v
	}
	return m
}

func TestHookEnv(t *testing.T) {
	t.Setenv("AYAR_KEY", "ayk_must_not_leak")
	t.Setenv("AYAR_SERVER_NAME", "stale")
	t.Setenv("NOT_PASSED", "1")
	t.Setenv("LANG", "C.UTF-8")
	c := mustParse(t, goodConfig)
	vals := c.currentValues(map[string]json.RawMessage{
		"server_name":   json.RawMessage(`"a.example.com"`),
		"allowed_ips":   json.RawMessage(`["10.0.0.1", "10.0.0.2"]`),
		"limits":        json.RawMessage(`{"x": 1}`),
		"smtp_password": json.RawMessage(`"hunter2"`),
		"api_token":     json.RawMessage(`"tok"`),
		"max-body":      json.RawMessage(`"not a number"`), // refused locally: default used
		"unknown":       json.RawMessage(`1`),
	}, nil)
	env := envMap(c.HookEnv(&c.Hooks[0], vals, []string{"server_name", "max-body"}, "change"))
	want := map[string]string{
		"AYAR_SERVER_NAME": "a.example.com", "AYAR_MAX_BODY": "10", "AYAR_GZIP": "true",
		"AYAR_ALLOWED_IPS": `["10.0.0.1","10.0.0.2"]`, "AYAR_LIMITS": `{"x":1}`,
		"AYAR_CHANGED": "max-body,server_name", "AYAR_TRIGGER": "change", "AYAR_HOOK": "nginx", "LANG": "C.UTF-8",
	}
	for k, v := range want {
		if env[k] != v {
			t.Errorf("%s = %q, want %q", k, env[k], v)
		}
	}
	for _, k := range []string{"AYAR_KEY", "NOT_PASSED", "AYAR_SMTP_PASSWORD", "AYAR_API_TOKEN", "AYAR_UNKNOWN"} {
		if _, ok := env[k]; ok {
			t.Errorf("%s should not be set", k)
		}
	}
	// The mail hook lists smtp_password, and only that secret.
	env = envMap(c.HookEnv(&c.Hooks[1], vals, nil, "start"))
	if env["AYAR_SMTP_PASSWORD"] != "hunter2" {
		t.Errorf("listed secret missing: %q", env["AYAR_SMTP_PASSWORD"])
	}
	if _, ok := env["AYAR_API_TOKEN"]; ok {
		t.Error("unlisted secret passed")
	}
	if env["AYAR_CHANGED"] != "" || env["AYAR_TRIGGER"] != "start" {
		t.Errorf("start env: %q %q", env["AYAR_CHANGED"], env["AYAR_TRIGGER"])
	}
}

func TestActionEnv(t *testing.T) {
	c := mustParse(t, goodConfig)
	def, _ := c.ParsedSchema().Action("greet")
	if _, err := def.CheckParams(map[string]json.RawMessage{"rm -rf": json.RawMessage(`"x"`)}); err == nil {
		t.Error("unknown and missing inputs accepted")
	}
	params, err := def.CheckParams(map[string]json.RawMessage{"who-to": json.RawMessage(`"Sam"`)})
	if err != nil {
		t.Fatal(err)
	}
	env := envMap(c.ActionEnv(&c.Actions[1], c.currentValues(nil, nil), params, "manti"))
	if env["AYAR_PARAM_WHO_TO"] != "Sam" || env["AYAR_PARAM_TIMES"] != "1" || env["AYAR_ACTION"] != "greet" || env["AYAR_BY"] != "manti" {
		t.Errorf("action env: %v", env)
	}
	if _, ok := env["AYAR_SMTP_PASSWORD"]; ok {
		t.Error("secret passed to an action")
	}
	r := RunCommand(context.Background(), c.Actions[1].Run, "", c.ActionEnv(&c.Actions[1], nil, params, "manti"), time.Second)
	if !r.OK() || strings.TrimSpace(string(r.Output)) != "Sam" {
		t.Errorf("printenv: %s %q", r.Summary(), r.Output)
	}
}

func TestEnvValue(t *testing.T) {
	for in, want := range map[string]string{`"a b"`: "a b", `null`: "", ``: "", `12.5`: "12.5", `false`: "false", `[ 1, 2 ]`: "[1,2]", `{"a": "b"}`: `{"a":"b"}`} {
		if got := EnvValue(json.RawMessage(in)); got != want {
			t.Errorf("%s: %q, want %q", in, got, want)
		}
	}
}

func TestRunCommand(t *testing.T) {
	ctx := context.Background()
	r := RunCommand(ctx, []string{"/bin/echo", "hi", "$HOME;", "`x`"}, "", nil, 5*time.Second)
	if !r.OK() || string(r.Output) != "hi $HOME; `x`\n" {
		t.Errorf("echo (no shell expansion expected): %s %q", r.Summary(), r.Output)
	}
	r = RunCommand(ctx, []string{"/bin/false"}, "", nil, 5*time.Second)
	if r.OK() || r.ExitCode != 1 || !strings.HasPrefix(r.Summary(), "exit 1") {
		t.Errorf("false: %+v %s", r, r.Summary())
	}
	start := time.Now()
	r = RunCommand(ctx, []string{"/bin/sleep", "10"}, "", nil, 200*time.Millisecond)
	if r.OK() || !r.TimedOut || time.Since(start) > 3*time.Second {
		t.Errorf("sleep: %s after %s", r.Summary(), time.Since(start))
	}
	r = RunCommand(ctx, []string{"/nonexistent/prog"}, "", nil, time.Second)
	if r.OK() || r.TimedOut {
		t.Errorf("missing program: %s", r.Summary())
	}
	dir := t.TempDir()
	r = RunCommand(ctx, []string{"/bin/pwd"}, dir, nil, time.Second)
	if strings.TrimSpace(string(r.Output)) != dir {
		t.Errorf("dir: %q", r.Output)
	}
}

func TestOutputCap(t *testing.T) {
	big := filepath.Join(t.TempDir(), "big")
	os.WriteFile(big, []byte(strings.Repeat("x", 100<<10)), 0o644)
	r := RunCommand(context.Background(), []string{"/bin/cat", big}, "", nil, 5*time.Second)
	if !r.OK() || len(r.Output) != MaxOutput || !r.Truncated || !strings.Contains(r.OutputText(), "output cut") {
		t.Errorf("cap: ok=%v len=%d truncated=%v", r.OK(), len(r.Output), r.Truncated)
	}
}

func TestCoalesce(t *testing.T) {
	var mu sync.Mutex
	var runs [][]string
	var triggers []string
	release := make(chan struct{})
	started := make(chan struct{}, 10)
	c := newCoalescer(func(changed []string, trigger string) {
		mu.Lock()
		runs = append(runs, changed)
		triggers = append(triggers, trigger)
		mu.Unlock()
		started <- struct{}{}
		<-release
	})
	c.Trigger([]string{"a"}, "change")
	<-started // first run is going
	c.Trigger([]string{"b"}, "change")
	c.Trigger([]string{"c", "b"}, "change")
	c.Trigger([]string{"a"}, "change")
	close(release)
	c.Wait()
	if len(runs) != 2 {
		t.Fatalf("runs = %v, want 2", runs)
	}
	if !slices.Equal(runs[0], []string{"a"}) || !slices.Equal(runs[1], []string{"a", "b", "c"}) {
		t.Errorf("runs = %v", runs)
	}
	// Idle again: a new trigger starts a new run right away.
	c.Trigger([]string{"z"}, "start")
	c.Wait()
	if len(runs) != 3 || triggers[2] != "start" {
		t.Errorf("after idle: %v %v", runs, triggers)
	}
}

func TestCoalesceRealCommandsNeverOverlap(t *testing.T) {
	var mu sync.Mutex
	active, maxActive, n := 0, 0, 0
	c := newCoalescer(func(changed []string, trigger string) {
		mu.Lock()
		active++
		n++
		maxActive = max(maxActive, active)
		mu.Unlock()
		RunCommand(context.Background(), []string{"/bin/sleep", "0.1"}, "", nil, 5*time.Second)
		mu.Lock()
		active--
		mu.Unlock()
	})
	for i := 0; i < 20; i++ {
		c.Trigger([]string{"k"}, "change")
		time.Sleep(10 * time.Millisecond)
	}
	c.Wait()
	if maxActive != 1 || n < 2 || n > 4 {
		t.Errorf("max concurrent %d, runs %d", maxActive, n)
	}
}

func TestLoadPermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix permissions")
	}
	t.Setenv("AYAR_KEY", "")
	dir := t.TempDir()
	os.Chmod(dir, 0o755)
	p := filepath.Join(dir, "agent.json")
	os.WriteFile(p, []byte(goodConfig), 0o600)
	l, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if l.APIKey != "ayk_web-1_abc" {
		t.Errorf("key %q", l.APIKey)
	}
	t.Setenv("AYAR_KEY", "ayk_from_env")
	if l, _ := Load(p); l.APIKey != "ayk_from_env" {
		t.Errorf("env key %q", l.APIKey)
	}
	os.Chmod(p, 0o666)
	if _, err := Load(p); err == nil || !strings.Contains(err.Error(), "writable by group or others") {
		t.Errorf("world-writable config: %v", err)
	}
	os.Chmod(p, 0o620)
	if _, err := Load(p); err == nil {
		t.Error("group-writable config accepted")
	}
	os.Chmod(p, 0o644)
	os.Chmod(dir, 0o777)
	if _, err := Load(p); err == nil || !strings.Contains(err.Error(), "folder") {
		t.Errorf("world-writable folder: %v", err)
	}
	os.Chmod(dir, 0o755)

	// key_file
	t.Setenv("AYAR_KEY", "")
	kf := filepath.Join(dir, "key")
	os.WriteFile(kf, []byte("ayk_file\n"), 0o600)
	cfg := strings.Replace(goodConfig, `"key": "ayk_web-1_abc"`, `"key_file": "`+kf+`"`, 1)
	os.WriteFile(p, []byte(cfg), 0o600)
	if l, err := Load(p); err != nil || l.APIKey != "ayk_file" {
		t.Errorf("key_file: %v %+v", err, l)
	}
}

func TestExampleConfigParses(t *testing.T) {
	b, err := os.ReadFile("../../cmd/ayar-agent/agent.example.json")
	if err != nil {
		t.Fatal(err)
	}
	c := mustParse(t, string(b))
	if len(c.Hooks) == 0 || len(c.Actions) == 0 {
		t.Error("example has no hooks or actions")
	}
}

func TestDiffAndIntersect(t *testing.T) {
	a := map[string]json.RawMessage{"x": json.RawMessage(`1`), "y": json.RawMessage(`2`), "gone": json.RawMessage(`3`)}
	b := map[string]json.RawMessage{"x": json.RawMessage(`1`), "y": json.RawMessage(`5`), "new": json.RawMessage(`0`)}
	d := diffKeys(a, b)
	slices.Sort(d)
	if !slices.Equal(d, []string{"gone", "new", "y"}) {
		t.Errorf("diff %v", d)
	}
	if got := intersect([]string{"a", "y", "z"}, d); !slices.Equal(got, []string{"y"}) {
		t.Errorf("intersect %v", got)
	}
}
