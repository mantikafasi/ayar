// Package agent is ayar-agent: a small host agent that connects a server to the
// settings dashboard. It shows a settings page for the host, runs local
// commands (hooks) when settings change, offers local commands as action
// buttons, and reports host metrics.
//
// Security rule: everything the agent can run is listed in its local config
// file. The dashboard only sends setting values and action ids; it can never
// add or change a command.
package agent

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/mantikafasi/ayar/internal/schema"
)

// DefaultConfigPath is where the agent looks for its config without -config.
const DefaultConfigPath = "/etc/ayar-agent/agent.json"

// Limits and defaults.
const (
	DefaultHookTimeout   = 60 * time.Second
	MaxHookTimeout       = time.Hour
	DefaultActionTimeout = 60 * time.Second
	// MaxActionTimeout leaves the server (which waits at most 10 minutes)
	// time to receive the result after the command is killed.
	MaxActionTimeout    = 9 * time.Minute
	DefaultMetricsEvery = 15 * time.Second
	MinMetricsEvery     = 5 * time.Second
	MaxOutput           = 16 << 10
)

// Duration reads "30s"-style strings or a number of seconds.
type Duration time.Duration

// UnmarshalJSON accepts "1m30s" or 90.
func (d *Duration) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err == nil {
		v, err := time.ParseDuration(s)
		if err != nil {
			return fmt.Errorf("bad duration %q (use something like \"30s\" or \"2m\")", s)
		}
		*d = Duration(v)
		return nil
	}
	var n float64
	if err := json.Unmarshal(b, &n); err != nil {
		return errors.New(`duration must be a string like "30s" or a number of seconds`)
	}
	*d = Duration(time.Duration(n * float64(time.Second)))
	return nil
}

// MarshalJSON writes the duration as a string.
func (d Duration) MarshalJSON() ([]byte, error) { return json.Marshal(time.Duration(d).String()) }

// Config is the agent's local config file.
type Config struct {
	URL       string          `json:"url"`
	Key       string          `json:"key,omitempty"`
	KeyFile   string          `json:"key_file,omitempty"`
	Instance  string          `json:"instance,omitempty"`
	CachePath string          `json:"cache_path,omitempty"`
	Schema    json.RawMessage `json:"schema"`
	Hooks     []Hook          `json:"hooks,omitempty"`
	Actions   []ActionDef     `json:"actions,omitempty"`
	Metrics   MetricsConfig   `json:"metrics"`

	// Filled in by Parse.
	parsed  *schema.Schema
	doc     []byte             // the schema document sent to the server
	envKey  map[string]string  // setting key → env var name
	secrets map[string]bool    // setting keys of type secret
	hookFor map[string][]*Hook // setting key → hooks that watch it
	action  map[string]*ActionDef
}

// Hook runs a command when some settings change.
type Hook struct {
	Name    string   `json:"name"`
	Keys    []string `json:"keys"`
	Run     []string `json:"run"`
	Timeout Duration `json:"timeout,omitempty"`
	Dir     string   `json:"dir,omitempty"`
	Secrets []string `json:"secrets,omitempty"`
	OnStart bool     `json:"on_start,omitempty"`
}

// ActionDef is a button on the host's page that runs a local command.
type ActionDef struct {
	ID      string            `json:"id"`
	Label   string            `json:"label,omitempty"`
	Help    string            `json:"help,omitempty"`
	Confirm string            `json:"confirm,omitempty"`
	Danger  bool              `json:"danger,omitempty"`
	Access  string            `json:"access,omitempty"` // "edit" (default) or "manage"
	Fields  []json.RawMessage `json:"fields,omitempty"` // same shape as setting fields
	Run     []string          `json:"run"`
	Timeout Duration          `json:"timeout,omitempty"`
	Dir     string            `json:"dir,omitempty"`
}

// MetricsConfig controls host metrics.
type MetricsConfig struct {
	Enabled *bool    `json:"enabled,omitempty"` // default true
	Every   Duration `json:"every,omitempty"`   // default 15s
	Mounts  []string `json:"mounts,omitempty"`  // default ["/"]
}

// On reports whether metrics are enabled.
func (m MetricsConfig) On() bool { return m.Enabled == nil || *m.Enabled }

// ParsedSchema returns the parsed settings schema (with actions and dashboard).
func (c *Config) ParsedSchema() *schema.Schema { return c.parsed }

// SchemaDoc returns the schema document the agent sends to the server.
func (c *Config) SchemaDoc() []byte { return c.doc }

// reserved env names the agent sets itself.
var reservedEnv = map[string]bool{"AYAR_CHANGED": true, "AYAR_TRIGGER": true, "AYAR_HOOK": true, "AYAR_ACTION": true, "AYAR_BY": true}

// EnvName turns a setting key or input name into an env var name:
// uppercased, anything but letters and digits becomes "_".
func EnvName(prefix, key string) string {
	var b strings.Builder
	b.WriteString(prefix)
	for _, r := range key {
		switch {
		case r >= 'a' && r <= 'z':
			b.WriteRune(r - 'a' + 'A')
		case r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	return b.String()
}

// Parse decodes and checks a config. Every problem found is returned, joined,
// so one run of `ayar-agent check` shows them all.
func Parse(data []byte) (*Config, error) {
	var c Config
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		return nil, jsonError(data, err)
	}
	if dec.More() {
		return nil, errors.New("config: extra data after the JSON object")
	}
	var errs []error
	add := func(format string, a ...any) { errs = append(errs, fmt.Errorf(format, a...)) }

	if c.URL == "" {
		add("url: missing (the dashboard address, e.g. https://settings.example.com)")
	} else if u, err := url.Parse(c.URL); err != nil || u.Host == "" {
		add("url: %q is not a valid address", c.URL)
	} else if u.Scheme != "http" && u.Scheme != "https" && u.Scheme != "ws" && u.Scheme != "wss" {
		add("url: scheme must be https, http, wss or ws")
	}
	if c.Key != "" && c.KeyFile != "" {
		add("key and key_file: set only one of them")
	}
	if c.KeyFile != "" && !filepath.IsAbs(c.KeyFile) {
		add("key_file: must be an absolute path")
	}
	if c.CachePath != "" && !filepath.IsAbs(c.CachePath) {
		add("cache_path: must be an absolute path")
	}
	if len(c.Instance) > 64 {
		add("instance: at most 64 characters")
	}

	if c.Metrics.Every == 0 {
		c.Metrics.Every = Duration(DefaultMetricsEvery)
	} else if time.Duration(c.Metrics.Every) < MinMetricsEvery {
		add("metrics.every: at least %s", MinMetricsEvery)
	}
	if len(c.Metrics.Mounts) == 0 {
		c.Metrics.Mounts = []string{"/"}
	}
	mountNames := map[string]string{}
	for i, m := range c.Metrics.Mounts {
		if !filepath.IsAbs(m) {
			add("metrics.mounts[%d]: %q must be an absolute path", i, m)
			continue
		}
		n := DiskMetricName(m)
		if prev, dup := mountNames[n]; dup {
			add("metrics.mounts[%d]: %q and %q both make the metric %s", i, prev, m, n)
		}
		mountNames[n] = m
		if !schema.MetricNameRe.MatchString(n) {
			add("metrics.mounts[%d]: %q makes the metric name %q, which is too long", i, m, n)
		}
	}

	// Actions are checked before the schema so the schema document can carry them.
	c.action = map[string]*ActionDef{}
	for i := range c.Actions {
		a := &c.Actions[i]
		where := fmt.Sprintf("actions[%d]", i)
		if a.ID != "" {
			where += fmt.Sprintf(" %q", a.ID)
		}
		if !schema.SlugRe.MatchString(a.ID) {
			add("%s: id must start with a lowercase letter and use only a-z, 0-9, - or _", where)
		} else if c.action[a.ID] != nil {
			add("%s: duplicate action id", where)
		} else {
			c.action[a.ID] = a
		}
		if a.Timeout == 0 {
			a.Timeout = Duration(DefaultActionTimeout)
		} else if a.Timeout < 0 || time.Duration(a.Timeout) > MaxActionTimeout {
			add("%s: timeout must be between 1s and %s", where, MaxActionTimeout)
		}
		if err := checkRun(a.Run, a.Dir); err != nil {
			add("%s: %v", where, err)
		}
		seen := map[string]string{}
		for j, raw := range a.Fields {
			var f struct {
				Key string `json:"key"`
			}
			json.Unmarshal(raw, &f)
			env := EnvName("AYAR_PARAM_", f.Key)
			if prev, dup := seen[env]; dup && prev != f.Key {
				add("%s: fields[%d]: inputs %q and %q both become %s", where, j, prev, f.Key, env)
			}
			seen[env] = f.Key
		}
	}

	doc, err := c.buildSchemaDoc()
	if err != nil {
		add("%v", err)
	} else if sc, err := schema.Parse(doc); err != nil {
		add("%v", err)
	} else {
		c.parsed, c.doc = sc, doc
	}

	c.envKey = map[string]string{}
	c.secrets = map[string]bool{}
	if c.parsed != nil {
		byEnv := map[string]string{}
		for _, k := range c.parsed.Keys() {
			f, _ := c.parsed.Field(k)
			env := EnvName("AYAR_", k)
			if prev, dup := byEnv[env]; dup {
				add("schema: settings %q and %q both become the env var %s; rename one", prev, k, env)
			}
			if reservedEnv[env] || strings.HasPrefix(env, "AYAR_PARAM_") {
				add("schema: setting %q would become %s, which the agent uses itself; rename it", k, env)
			}
			byEnv[env] = k
			c.envKey[k] = env
			if f.Type == schema.TypeSecret {
				c.secrets[k] = true
			}
		}
	}

	c.hookFor = map[string][]*Hook{}
	names := map[string]bool{}
	for i := range c.Hooks {
		h := &c.Hooks[i]
		where := fmt.Sprintf("hooks[%d]", i)
		if h.Name != "" {
			where += fmt.Sprintf(" %q", h.Name)
		}
		if strings.TrimSpace(h.Name) == "" {
			add("%s: name is missing", where)
		} else if names[h.Name] {
			add("%s: duplicate hook name", where)
		}
		names[h.Name] = true
		if len(h.Keys) == 0 && !h.OnStart {
			add("%s: needs keys to watch (or on_start: true)", where)
		}
		if h.Timeout == 0 {
			h.Timeout = Duration(DefaultHookTimeout)
		} else if h.Timeout < 0 || time.Duration(h.Timeout) > MaxHookTimeout {
			add("%s: timeout must be between 1s and %s", where, MaxHookTimeout)
		}
		if err := checkRun(h.Run, h.Dir); err != nil {
			add("%s: %v", where, err)
		}
		if c.parsed == nil {
			continue
		}
		for _, k := range h.Keys {
			if _, ok := c.parsed.Field(k); !ok {
				add("%s: keys: %q is not a setting in the schema", where, k)
				continue
			}
			c.hookFor[k] = append(c.hookFor[k], h)
		}
		for _, k := range h.Secrets {
			if _, ok := c.parsed.Field(k); !ok {
				add("%s: secrets: %q is not a setting in the schema", where, k)
			} else if !c.secrets[k] {
				add("%s: secrets: %q is not a secret setting (non-secret settings are always passed)", where, k)
			}
		}
	}

	if len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	return &c, nil
}

// checkRun checks a command line. Commands are run directly, never by a
// shell, so run[0] must be an absolute path to a program.
func checkRun(run []string, dir string) error {
	if len(run) == 0 {
		return errors.New(`run: missing (a command as a list, like ["/usr/bin/systemctl", "reload", "nginx"])`)
	}
	if !filepath.IsAbs(run[0]) {
		return fmt.Errorf("run: the program %q must be an absolute path (commands are not run through a shell or PATH)", run[0])
	}
	for i, a := range run {
		if strings.IndexByte(a, 0) >= 0 {
			return fmt.Errorf("run[%d]: contains a NUL byte", i)
		}
	}
	if dir != "" && !filepath.IsAbs(dir) {
		return fmt.Errorf("dir: %q must be an absolute path", dir)
	}
	return nil
}

func (c *Config) buildSchemaDoc() ([]byte, error) {
	if len(bytes.TrimSpace(c.Schema)) == 0 || bytes.Equal(bytes.TrimSpace(c.Schema), []byte("null")) {
		return nil, errors.New(`schema: missing (it lists the settings shown for this host: {"sections": [...]})`)
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(c.Schema, &m); err != nil {
		return nil, fmt.Errorf("schema: must be an object with sections: %v", err)
	}
	if _, ok := m["actions"]; ok {
		return nil, errors.New(`schema: put actions in the top-level "actions" list of the agent config, where each has its command`)
	}
	if _, ok := m["scope"]; ok {
		return nil, errors.New("schema: scope is not supported by ayar-agent")
	}
	if len(c.action) > 0 {
		var acts []map[string]any
		for i := range c.Actions {
			a := &c.Actions[i]
			if c.action[a.ID] != a {
				continue // bad or duplicate id, already reported
			}
			wait := time.Duration(a.Timeout) + 5*time.Second
			if wait > schema.MaxActionTimeout {
				wait = schema.MaxActionTimeout
			}
			act := map[string]any{"id": a.ID, "timeout": wait.String()}
			if a.Label != "" {
				act["label"] = a.Label
			}
			if a.Help != "" {
				act["help"] = a.Help
			}
			if a.Confirm != "" {
				act["confirm"] = a.Confirm
			}
			if a.Danger {
				act["danger"] = true
			}
			if a.Access != "" {
				act["access"] = a.Access
			}
			if len(a.Fields) > 0 {
				act["fields"] = a.Fields
			}
			acts = append(acts, act)
		}
		b, _ := json.Marshal(acts)
		m["actions"] = b
	}
	if _, ok := m["dashboard"]; !ok && c.Metrics.On() {
		b, _ := json.Marshal(map[string]any{"panels": DefaultPanels(c.Metrics.Mounts)})
		m["dashboard"] = b
	}
	return json.Marshal(m)
}

// jsonError turns a decode error into one with a line and column.
func jsonError(data []byte, err error) error {
	var off int64 = -1
	var se *json.SyntaxError
	var te *json.UnmarshalTypeError
	switch {
	case errors.As(err, &se):
		off = se.Offset
	case errors.As(err, &te):
		off = te.Offset
		err = fmt.Errorf("%s: expected %s, got %s", te.Field, te.Type, te.Value)
	}
	if off < 0 {
		return fmt.Errorf("config: %v", strings.TrimPrefix(err.Error(), "json: "))
	}
	line, col := 1, 1
	for _, b := range data[:max(0, min(int(off)-1, len(data)))] {
		if b == '\n' {
			line++
			col = 1
		} else {
			col++
		}
	}
	return fmt.Errorf("config: line %d, column %d: %v", line, col, strings.TrimPrefix(err.Error(), "json: "))
}

// Summary describes the config in one line, for `check` and the start log.
func (c *Config) Summary() string {
	n := 0
	if c.parsed != nil {
		n = len(c.parsed.Keys())
	}
	s := fmt.Sprintf("%d settings, %d hooks, %d actions", n, len(c.Hooks), len(c.Actions))
	if c.Metrics.On() {
		s += fmt.Sprintf(", metrics every %s (disks: %s)", time.Duration(c.Metrics.Every), strings.Join(c.Metrics.Mounts, ", "))
	} else {
		s += ", metrics off"
	}
	return s
}

// Warnings lists things that work but are probably wrong: programs that don't
// exist yet, or that other users could change.
func (c *Config) Warnings() []string {
	var out []string
	check := func(where string, run []string) {
		st, err := os.Stat(run[0])
		if err != nil {
			out = append(out, fmt.Sprintf("%s: %s: %v", where, run[0], errors.Unwrap(err)))
			return
		}
		if st.IsDir() || st.Mode()&0o111 == 0 {
			out = append(out, fmt.Sprintf("%s: %s is not an executable file", where, run[0]))
		}
		if st.Mode()&0o022 != 0 {
			out = append(out, fmt.Sprintf("%s: %s can be changed by other users (mode %04o); anyone who can write it can run code as the agent", where, run[0], st.Mode().Perm()))
		}
	}
	for _, h := range c.Hooks {
		if len(h.Run) > 0 {
			check("hook "+strconv.Quote(h.Name), h.Run)
		}
	}
	for _, a := range c.Actions {
		if len(a.Run) > 0 {
			check("action "+strconv.Quote(a.ID), a.Run)
		}
	}
	sort.Strings(out)
	return out
}
