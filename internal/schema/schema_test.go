package schema

import (
	"encoding/json"
	"strings"
	"testing"
)

const bot = `{
  "app": "music-bot",
  "name": "Music bot",
  "sections": [
    { "id": "general", "label": "General", "fields": [
      { "key": "prefix", "type": "string", "label": "Command prefix", "default": "!", "max_len": 5 },
      { "key": "maintenance", "type": "bool", "default": false },
      { "key": "volume", "type": "int", "min": 0, "max": 150, "default": 80 },
      { "key": "ratio", "type": "float", "min": 0, "max": 1 },
      { "key": "cooldown", "type": "duration", "min": "1s", "max": "1h", "default": "30s" }
    ]},
    { "id": "moderation", "fields": [
      { "key": "log_channel", "type": "string", "pattern": "^[0-9]{17,20}$" },
      { "key": "automod", "type": "enum", "options": ["off", "low", "high"], "default": "low" },
      { "key": "banned_words", "type": "list", "item": "string", "max_items": 2 },
      { "key": "token", "type": "secret" },
      { "key": "extra", "type": "json" }
    ]}
  ]
}`

func mustParse(t *testing.T, s string) *Schema {
	t.Helper()
	sc, err := Parse([]byte(s))
	if err != nil {
		t.Fatal(err)
	}
	return sc
}

func TestParseErrors(t *testing.T) {
	cases := map[string]string{
		"unknown type":  `{"sections":[{"id":"a","fields":[{"key":"x","type":"nope"}]}]}`,
		"duplicate key": `{"sections":[{"id":"a","fields":[{"key":"x","type":"int"},{"key":"x","type":"bool"}]}]}`,
		"bad default":   `{"sections":[{"id":"a","fields":[{"key":"x","type":"int","max":3,"default":5}]}]}`,
		"enum no opts":  `{"sections":[{"id":"a","fields":[{"key":"x","type":"enum"}]}]}`,
		"bad pattern":   `{"sections":[{"id":"a","fields":[{"key":"x","type":"string","pattern":"("}]}]}`,
		"bad key":       `{"sections":[{"id":"a","fields":[{"key":"Bad Key","type":"string"}]}]}`,
		"unknown prop":  `{"sections":[{"id":"a","fields":[{"key":"x","type":"string","colour":1}]}]}`,
		"no sections":   `{"sections":[]}`,
	}
	for name, s := range cases {
		if _, err := Parse([]byte(s)); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}
}

func TestDefaults(t *testing.T) {
	sc := mustParse(t, bot)
	d := sc.Defaults()
	want := map[string]string{
		"prefix": `"!"`, "maintenance": "false", "volume": "80", "ratio": "0", "cooldown": `"30s"`,
		"log_channel": `""`, "automod": `"low"`, "banned_words": "[]", "token": `""`, "extra": "null",
	}
	for k, w := range want {
		if string(d[k]) != w {
			t.Errorf("default %s = %s, want %s", k, d[k], w)
		}
	}
}

func TestValidate(t *testing.T) {
	sc := mustParse(t, bot)
	good := map[string]string{
		"prefix": `"?"`, "maintenance": "true", "volume": "150", "ratio": "0.5", "cooldown": `"5m"`,
		"log_channel": `"123456789012345678"`, "automod": `"high"`, "banned_words": `["a","b"]`,
		"token": `"xyz"`, "extra": `{"a": [1, 2]}`,
	}
	in := map[string]json.RawMessage{}
	for k, v := range good {
		in[k] = json.RawMessage(v)
	}
	out, err := sc.ValidateValues(in)
	if err != nil {
		t.Fatal(err)
	}
	if string(out["extra"]) != `{"a":[1,2]}` {
		t.Errorf("json not compacted: %s", out["extra"])
	}
	if string(out["cooldown"]) != `"5m0s"` {
		t.Errorf("duration not normalized: %s", out["cooldown"])
	}

	bad := map[string]string{
		"prefix":       `"toolong"`,
		"maintenance":  `"yes"`,
		"volume":       `151`,
		"ratio":        `"x"`,
		"cooldown":     `"2h"`,
		"log_channel":  `"abc"`,
		"automod":      `"max"`,
		"banned_words": `["a","b","c"]`,
		"extra":        `{bad`,
		"nope":         `1`,
	}
	for k, v := range bad {
		_, err := sc.ValidateValues(map[string]json.RawMessage{k: json.RawMessage(v)})
		fe, ok := err.(FieldErrors)
		if !ok || fe[k] == "" {
			t.Errorf("%s=%s: expected field error, got %v", k, v, err)
		}
	}
	if _, err := sc.ValidateValues(map[string]json.RawMessage{"volume": json.RawMessage("1.5")}); err == nil || !strings.Contains(err.Error(), "whole") {
		t.Errorf("int accepted a fraction: %v", err)
	}
	// null resets to the default
	out, err = sc.ValidateValues(map[string]json.RawMessage{"prefix": json.RawMessage("null")})
	if err != nil || string(out["prefix"]) != `"!"` {
		t.Errorf("null reset: %s %v", out["prefix"], err)
	}
}

func TestHashStable(t *testing.T) {
	a, b := mustParse(t, bot), mustParse(t, bot)
	if a.Hash() != b.Hash() {
		t.Fatal("hash differs for same schema")
	}
	c := mustParse(t, strings.Replace(bot, `"max_len": 5`, `"max_len": 6`, 1))
	if a.Hash() == c.Hash() {
		t.Fatal("hash same for different schema")
	}
}

func TestMigrate(t *testing.T) {
	sc := mustParse(t, `{"sections":[{"id":"a","fields":[
		{"key":"prefix","type":"string","max_len":1,"default":"!"},
		{"key":"volume","type":"int","default":10},
		{"key":"fresh","type":"bool","default":true}
	]}]}`)
	stored := map[string]json.RawMessage{
		"prefix": json.RawMessage(`"??"`), // too long now
		"volume": json.RawMessage(`55`),   // still fine
		"gone":   json.RawMessage(`"x"`),  // orphan
	}
	m := sc.Migrate(stored)
	if string(m.Set["prefix"]) != `"!"` || !strings.Contains(m.Notes["prefix"], "reset") {
		t.Errorf("prefix: %s %q", m.Set["prefix"], m.Notes["prefix"])
	}
	if _, ok := m.Set["volume"]; ok {
		t.Errorf("volume should be kept")
	}
	if string(m.Set["fresh"]) != "true" {
		t.Errorf("fresh: %s", m.Set["fresh"])
	}
	if _, ok := m.Set["gone"]; ok {
		t.Errorf("orphan should be left alone")
	}
}
