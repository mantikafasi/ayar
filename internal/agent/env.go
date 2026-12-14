package agent

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"os"
	"sort"
	"strings"
)

// passEnv lists the variables of the agent's own environment that commands
// get. Nothing else is passed on, so the API key (AYAR_KEY) and anything else
// in the service's environment never reach a command.
var passEnv = []string{"PATH", "HOME", "USER", "LOGNAME", "LANG", "LANGUAGE", "LC_ALL", "LC_CTYPE", "LC_MESSAGES", "TZ", "TMPDIR"}

// DefaultPath is PATH for commands when the agent has none.
const DefaultPath = "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"

func baseEnv() []string {
	var out []string
	for _, k := range passEnv {
		if v, ok := os.LookupEnv(k); ok {
			out = append(out, k+"="+v)
		} else if k == "PATH" {
			out = append(out, "PATH="+DefaultPath)
		}
	}
	return out
}

// EnvValue formats a setting value for the environment: strings as they
// are, null as empty, numbers and bools as written, lists and objects as
// compact JSON.
func EnvValue(raw json.RawMessage) string {
	t := bytes.TrimSpace(raw)
	if len(t) == 0 || bytes.Equal(t, []byte("null")) {
		return ""
	}
	if t[0] == '"' {
		var s string
		if json.Unmarshal(t, &s) == nil {
			return s
		}
	}
	var buf bytes.Buffer
	if json.Compact(&buf, t) == nil {
		return buf.String()
	}
	return string(t)
}

// currentValues merges the server's values over the schema defaults and
// checks each one against the local schema. A value the local schema refuses
// is replaced by its default (the server checks values too, so this only
// happens if the server and agent disagree about the schema).
func (c *Config) currentValues(vals map[string]json.RawMessage, log *slog.Logger) map[string]json.RawMessage {
	out := c.parsed.Defaults()
	for k, raw := range vals {
		f, ok := c.parsed.Field(k)
		if !ok {
			continue // not in the local schema: ignored
		}
		v, err := f.Check(raw)
		if err != nil {
			if log != nil {
				log.Warn("ignoring a value the local schema refuses; using its default", "key", k, "err", err)
			}
			continue
		}
		out[k] = v
	}
	return out
}

// settingsEnv returns AYAR_<KEY>=value for every setting. Secret settings are
// included only when listed in secrets.
func (c *Config) settingsEnv(vals map[string]json.RawMessage, secrets []string) []string {
	allowed := map[string]bool{}
	for _, k := range secrets {
		allowed[k] = true
	}
	var out []string
	for _, k := range c.parsed.Keys() {
		if c.secrets[k] && !allowed[k] {
			continue
		}
		out = append(out, c.envKey[k]+"="+EnvValue(vals[k]))
	}
	return out
}

// HookEnv builds the full environment for one hook run.
func (c *Config) HookEnv(h *Hook, vals map[string]json.RawMessage, changed []string, trigger string) []string {
	env := baseEnv()
	env = append(env, c.settingsEnv(vals, h.Secrets)...)
	ch := append([]string(nil), changed...)
	sort.Strings(ch)
	env = append(env, "AYAR_CHANGED="+strings.Join(ch, ","), "AYAR_TRIGGER="+trigger, "AYAR_HOOK="+h.Name)
	return env
}

// ActionEnv builds the environment for one action run: the non-secret
// settings, AYAR_PARAM_<NAME> for each input, AYAR_ACTION and AYAR_BY.
func (c *Config) ActionEnv(a *ActionDef, vals, params map[string]json.RawMessage, by string) []string {
	env := baseEnv()
	env = append(env, c.settingsEnv(vals, nil)...)
	keys := make([]string, 0, len(params))
	for k := range params {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		env = append(env, EnvName("AYAR_PARAM_", k)+"="+EnvValue(params[k]))
	}
	env = append(env, "AYAR_ACTION="+a.ID, "AYAR_BY="+by)
	return env
}
