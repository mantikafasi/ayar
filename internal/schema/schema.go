// Package schema parses app schemas and validates setting values against them.
package schema

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// Field types.
const (
	TypeString   = "string"
	TypeText     = "text"
	TypeInt      = "int"
	TypeFloat    = "float"
	TypeBool     = "bool"
	TypeEnum     = "enum"
	TypeList     = "list"
	TypeDuration = "duration"
	TypeSecret   = "secret"
	TypeJSON     = "json"
	TypeColor    = "color"       // "#rrggbb"
	TypeURL      = "url"         // http(s) address
	TypeEmail    = "email"       // e-mail address
	TypeTime     = "time"        // "HH:MM" (24 h)
	TypeDate     = "date"        // "YYYY-MM-DD"
	TypeMulti    = "multiselect" // list of options
	TypeMap      = "map"         // object of string keys to item values
)

// Widgets change how a field is drawn, not what it stores.
var widgets = map[string]map[string]bool{
	"slider":     {TypeInt: true, TypeFloat: true},
	"segmented":  {TypeEnum: true},
	"radio":      {TypeEnum: true},
	"textarea":   {TypeString: true},
	"tags":       {TypeList: true},
	"checkbox":   {TypeBool: true},
	"checkboxes": {TypeMulti: true},
}

var knownTypes = map[string]bool{
	TypeString: true, TypeText: true, TypeInt: true, TypeFloat: true, TypeBool: true,
	TypeEnum: true, TypeList: true, TypeDuration: true, TypeSecret: true, TypeJSON: true,
	TypeColor: true, TypeURL: true, TypeEmail: true, TypeTime: true, TypeDate: true, TypeMulti: true, TypeMap: true,
}

var (
	colorRe  = regexp.MustCompile(`^#[0-9a-f]{6}$`)
	emailRe  = regexp.MustCompile(`^[^\s@]+@[^\s@]+\.[^\s@]+$`)
	timeRe   = regexp.MustCompile(`^([01][0-9]|2[0-3]):[0-5][0-9]$`)
	mapKeyRe = regexp.MustCompile(`^[^\x00-\x1f]{1,128}$`)
)

var listItemTypes = map[string]bool{TypeString: true, TypeInt: true, TypeFloat: true, TypeBool: true}

// SlugRe is the allowed form of an app slug and a field key.
var SlugRe = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,62}$`)

// Schema is an app's settings description.
type Schema struct {
	App       string     `json:"app,omitempty"`
	Name      string     `json:"name,omitempty"`
	Sections  []Section  `json:"sections"`
	Dashboard *Dashboard `json:"dashboard,omitempty"`
	Scope     *ScopeDef  `json:"scope,omitempty"`
	Actions   []Action   `json:"actions,omitempty"`

	fields  map[string]*Field
	actions map[string]*Action
}

// ScopeDef says what an app's settings can be overridden per: servers,
// hosts, tenants, regions, anything with an id. Fields marked scoped can then
// have a different value for each scope.
type ScopeDef struct {
	Label  string `json:"label"`            // one of them, e.g. "Server"
	Plural string `json:"plural,omitempty"` // e.g. "Servers"
	Help   string `json:"help,omitempty"`
}

// Action is a button on the app's page. Pressing it sends the app an
// action message; the app runs it and answers.
type Action struct {
	ID      string  `json:"id"`
	Label   string  `json:"label,omitempty"`
	Help    string  `json:"help,omitempty"`
	Confirm string  `json:"confirm,omitempty"` // ask this before running
	Danger  bool    `json:"danger,omitempty"`  // red button
	Scoped  bool    `json:"scoped,omitempty"`  // runs for one scope, picked when pressing it
	Target  string  `json:"target,omitempty"`  // "one" (default) or "all" instances
	Access  string  `json:"access,omitempty"`  // "edit" (default) or "manage"
	Timeout string  `json:"timeout,omitempty"` // how long to wait for the app, default "60s", at most "10m"
	Fields  []Field `json:"fields,omitempty"`  // inputs asked for when pressing it

	timeout time.Duration
	fields  map[string]*Field
}

// ScopeIDRe is the allowed form of a scope id.
var ScopeIDRe = regexp.MustCompile(`^[A-Za-z0-9_.:@-]{1,128}$`)

// Section groups fields on the page.
type Section struct {
	ID          string  `json:"id"`
	Label       string  `json:"label,omitempty"`
	Description string  `json:"description,omitempty"`
	Collapsed   bool    `json:"collapsed,omitempty"` // start folded on the page
	Scoped      bool    `json:"scoped,omitempty"`    // every field in it can be overridden per scope
	Fields      []Field `json:"fields"`
}

// Cond hides a field unless another field has a given value.
type Cond struct {
	Key    string          `json:"key"`
	Equals json.RawMessage `json:"equals"`
}

// Dashboard lists the charts on an app's Stats tab.
type Dashboard struct {
	Panels []Panel `json:"panels"`
}

// Panel is one chart or number on the Stats tab.
type Panel struct {
	Title   string   `json:"title,omitempty"`
	Metric  string   `json:"metric,omitempty"`
	Metrics []string `json:"metrics,omitempty"` // several series on one chart
	Type    string   `json:"type,omitempty"`    // line (default), area, bar, stat, gauge
	Agg     string   `json:"agg,omitempty"`     // avg (default), min, max, sum, count, last, rate
	Unit    string   `json:"unit,omitempty"`
	Min     *float64 `json:"min,omitempty"`
	Max     *float64 `json:"max,omitempty"`
	Width   int      `json:"width,omitempty"` // 1-3 grid columns (default 1; stat 1)
}

// MetricNameRe is the allowed form of a metric name.
var MetricNameRe = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_.:-]{0,63}$`)

var panelTypes = map[string]bool{"line": true, "area": true, "bar": true, "stat": true, "gauge": true}
var panelAggs = map[string]bool{"avg": true, "min": true, "max": true, "sum": true, "count": true, "last": true, "rate": true}

// Field is one setting.
type Field struct {
	Key      string          `json:"key"`
	Type     string          `json:"type"`
	Label    string          `json:"label,omitempty"`
	Help     string          `json:"help,omitempty"`
	Default  json.RawMessage `json:"default,omitempty"`
	Required bool            `json:"required,omitempty"`
	Restart  bool            `json:"restart,omitempty"`
	Validate string          `json:"validate,omitempty"` // "app" is reserved for app-side validation

	MinLen   *int            `json:"min_len,omitempty"`
	MaxLen   *int            `json:"max_len,omitempty"`
	Pattern  string          `json:"pattern,omitempty"`
	Min      json.RawMessage `json:"min,omitempty"` // number, or duration string for duration fields
	Max      json.RawMessage `json:"max,omitempty"`
	Step     *float64        `json:"step,omitempty"`
	Options  []string        `json:"options,omitempty"`
	Item     string          `json:"item,omitempty"`
	MaxItems *int            `json:"max_items,omitempty"`

	Widget      string `json:"widget,omitempty"`
	Placeholder string `json:"placeholder,omitempty"`
	Unit        string `json:"unit,omitempty"`     // shown after numbers, e.g. "ms" or "%"
	Readonly    bool   `json:"readonly,omitempty"` // shown, but only the app can change it
	ShowIf      *Cond  `json:"show_if,omitempty"`
	Scoped      bool   `json:"scoped,omitempty"` // can be overridden per scope

	re           *regexp.Regexp
	minN, maxN   *float64
	minD, maxD   *time.Duration
	defaultValue json.RawMessage
}

// Parse decodes and checks a schema document.
func Parse(data []byte) (*Schema, error) {
	var s Schema
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&s); err != nil {
		return nil, fmt.Errorf("schema: %w", err)
	}
	if err := s.init(); err != nil {
		return nil, err
	}
	return &s, nil
}

func (s *Schema) init() error {
	if s.App != "" && !SlugRe.MatchString(s.App) {
		return fmt.Errorf("schema: app %q must be lowercase letters, digits, - or _", s.App)
	}
	if len(s.Sections) == 0 {
		return errors.New("schema: needs at least one section")
	}
	s.fields = map[string]*Field{}
	sectionIDs := map[string]bool{}
	for si := range s.Sections {
		sec := &s.Sections[si]
		if sec.ID == "" {
			sec.ID = fmt.Sprintf("section%d", si+1)
		}
		if sectionIDs[sec.ID] {
			return fmt.Errorf("schema: duplicate section id %q", sec.ID)
		}
		sectionIDs[sec.ID] = true
		for fi := range sec.Fields {
			f := &sec.Fields[fi]
			if sec.Scoped {
				f.Scoped = true
			}
			if f.Scoped && s.Scope == nil {
				return fmt.Errorf("schema: field %q is scoped but the schema has no scope", f.Key)
			}
			if err := f.init(); err != nil {
				return fmt.Errorf("schema: field %q: %w", f.Key, err)
			}
			if _, dup := s.fields[f.Key]; dup {
				return fmt.Errorf("schema: duplicate key %q", f.Key)
			}
			s.fields[f.Key] = f
		}
	}
	for _, f := range s.fields {
		if f.ShowIf == nil {
			continue
		}
		dep, ok := s.fields[f.ShowIf.Key]
		if !ok || dep == f {
			return fmt.Errorf("schema: field %q: show_if names unknown key %q", f.Key, f.ShowIf.Key)
		}
		if len(f.ShowIf.Equals) == 0 {
			return fmt.Errorf("schema: field %q: show_if needs equals", f.Key)
		}
		if _, err := dep.check(f.ShowIf.Equals, true); err != nil {
			return fmt.Errorf("schema: field %q: show_if value: %w", f.Key, err)
		}
	}
	if s.Scope != nil {
		if strings.TrimSpace(s.Scope.Label) == "" {
			return errors.New("schema: scope needs a label, like \"Server\"")
		}
		if s.Scope.Plural == "" {
			s.Scope.Plural = s.Scope.Label + "s"
		}
	}
	s.actions = map[string]*Action{}
	for i := range s.Actions {
		a := &s.Actions[i]
		if err := a.init(s); err != nil {
			return fmt.Errorf("schema: action %q: %w", a.ID, err)
		}
		if s.actions[a.ID] != nil {
			return fmt.Errorf("schema: duplicate action %q", a.ID)
		}
		s.actions[a.ID] = a
	}
	if s.Dashboard != nil {
		for i := range s.Dashboard.Panels {
			p := &s.Dashboard.Panels[i]
			if p.Metric != "" {
				p.Metrics = append([]string{p.Metric}, p.Metrics...)
				p.Metric = ""
			}
			if len(p.Metrics) == 0 {
				return fmt.Errorf("schema: panel %d needs a metric", i+1)
			}
			for _, m := range p.Metrics {
				if !MetricNameRe.MatchString(m) {
					return fmt.Errorf("schema: panel %d: bad metric name %q", i+1, m)
				}
			}
			if p.Type == "" {
				p.Type = "line"
			}
			if !panelTypes[p.Type] {
				return fmt.Errorf("schema: panel %d: type must be line, area, bar, stat or gauge", i+1)
			}
			if p.Agg == "" {
				p.Agg = "avg"
			}
			if !panelAggs[p.Agg] {
				return fmt.Errorf("schema: panel %d: agg must be avg, min, max, sum, count, last or rate", i+1)
			}
			if p.Width < 0 || p.Width > 3 {
				return fmt.Errorf("schema: panel %d: width must be 1, 2 or 3", i+1)
			}
			if p.Title == "" {
				p.Title = strings.Join(p.Metrics, ", ")
			}
		}
	}
	return nil
}

// Action limits.
const (
	DefaultActionTimeout = 60 * time.Second
	MaxActionTimeout     = 10 * time.Minute
)

func (a *Action) init(s *Schema) error {
	if !SlugRe.MatchString(a.ID) {
		return errors.New("id must be lowercase letters, digits, - or _")
	}
	if a.Label == "" {
		a.Label = a.ID
	}
	switch a.Target {
	case "":
		a.Target = "one"
	case "one", "all":
	default:
		return errors.New(`target must be "one" or "all"`)
	}
	switch a.Access {
	case "":
		a.Access = "edit"
	case "edit", "manage":
	default:
		return errors.New(`access must be "edit" or "manage"`)
	}
	if a.Scoped && s.Scope == nil {
		return errors.New("is scoped but the schema has no scope")
	}
	a.timeout = DefaultActionTimeout
	if a.Timeout != "" {
		d, err := time.ParseDuration(a.Timeout)
		if err != nil || d <= 0 {
			return errors.New(`timeout must be a duration like "30s"`)
		}
		if d > MaxActionTimeout {
			return fmt.Errorf("timeout must be at most %s", MaxActionTimeout)
		}
		a.timeout = d
	}
	a.fields = map[string]*Field{}
	for i := range a.Fields {
		f := &a.Fields[i]
		if f.Scoped || f.ShowIf != nil || f.Readonly {
			return fmt.Errorf("field %q: action inputs can't be scoped, readonly or use show_if", f.Key)
		}
		if err := f.init(); err != nil {
			return fmt.Errorf("field %q: %w", f.Key, err)
		}
		if a.fields[f.Key] != nil {
			return fmt.Errorf("duplicate field %q", f.Key)
		}
		a.fields[f.Key] = f
	}
	return nil
}

// Action returns the action with this id.
func (s *Schema) Action(id string) (*Action, bool) {
	a, ok := s.actions[id]
	return a, ok
}

// TimeoutDuration is how long to wait for the app to answer.
func (a *Action) TimeoutDuration() time.Duration { return a.timeout }

// CheckParams validates action inputs; missing ones get their defaults.
func (a *Action) CheckParams(in map[string]json.RawMessage) (map[string]json.RawMessage, error) {
	out := map[string]json.RawMessage{}
	errs := FieldErrors{}
	for k := range in {
		if a.fields[k] == nil {
			errs[k] = "unknown input"
		}
	}
	for i := range a.Fields {
		f := &a.Fields[i]
		raw, ok := in[f.Key]
		if !ok || len(bytes.TrimSpace(raw)) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
			if f.Required {
				errs[f.Key] = "is required"
				continue
			}
			out[f.Key] = f.defaultValue
			continue
		}
		v, err := f.check(raw, false)
		if err != nil {
			errs[f.Key] = err.Error()
			continue
		}
		out[f.Key] = v
	}
	if len(errs) > 0 {
		return nil, errs
	}
	return out, nil
}

// ScopedKeys lists the keys that can be overridden per scope.
func (s *Schema) ScopedKeys() []string {
	var keys []string
	for _, k := range s.Keys() {
		if s.fields[k].Scoped {
			keys = append(keys, k)
		}
	}
	return keys
}

// ValidateOverrides checks override values for one scope. A null value means
// "remove the override" and is returned as nil.
func (s *Schema) ValidateOverrides(in map[string]json.RawMessage) (map[string]json.RawMessage, error) {
	out := map[string]json.RawMessage{}
	errs := FieldErrors{}
	for k, raw := range in {
		f, ok := s.fields[k]
		if !ok {
			errs[k] = "unknown setting"
			continue
		}
		if !f.Scoped {
			errs[k] = "can't be set per " + strings.ToLower(s.scopeLabel())
			continue
		}
		t := bytes.TrimSpace(raw)
		if len(t) == 0 || bytes.Equal(t, []byte("null")) {
			out[k] = nil
			continue
		}
		v, err := f.check(raw, false)
		if err != nil {
			errs[k] = err.Error()
			continue
		}
		out[k] = v
	}
	if len(errs) > 0 {
		return nil, errs
	}
	return out, nil
}

func (s *Schema) scopeLabel() string {
	if s.Scope == nil {
		return "scope"
	}
	return s.Scope.Label
}

func parseNum(raw json.RawMessage) (*float64, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var n float64
	if err := json.Unmarshal(raw, &n); err != nil {
		return nil, fmt.Errorf("not a number: %s", raw)
	}
	return &n, nil
}

func parseDur(raw json.RawMessage) (*time.Duration, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return nil, fmt.Errorf("duration limit must be a string like \"30s\": %s", raw)
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return nil, err
	}
	return &d, nil
}

func (f *Field) init() error {
	if !SlugRe.MatchString(f.Key) {
		return errors.New("key must be lowercase letters, digits, - or _")
	}
	if !knownTypes[f.Type] {
		return fmt.Errorf("unknown type %q", f.Type)
	}
	if f.Validate != "" && f.Validate != "app" {
		return fmt.Errorf("validate must be \"app\" or empty")
	}
	var err error
	switch f.Type {
	case TypeDuration:
		if f.minD, err = parseDur(f.Min); err != nil {
			return fmt.Errorf("min: %w", err)
		}
		if f.maxD, err = parseDur(f.Max); err != nil {
			return fmt.Errorf("max: %w", err)
		}
	default:
		if f.minN, err = parseNum(f.Min); err != nil {
			return fmt.Errorf("min: %w", err)
		}
		if f.maxN, err = parseNum(f.Max); err != nil {
			return fmt.Errorf("max: %w", err)
		}
	}
	if f.Pattern != "" {
		if f.re, err = regexp.Compile(f.Pattern); err != nil {
			return fmt.Errorf("pattern: %w", err)
		}
	}
	if (f.Type == TypeEnum || f.Type == TypeMulti) && len(f.Options) == 0 {
		return fmt.Errorf("%s needs options", f.Type)
	}
	if f.Type == TypeMap && f.Item == "" {
		f.Item = TypeString
	}
	if f.Type == TypeMap && !listItemTypes[f.Item] {
		return fmt.Errorf("map item type %q not supported", f.Item)
	}
	if f.Widget != "" {
		ok := widgets[f.Widget]
		if ok == nil {
			return fmt.Errorf("unknown widget %q", f.Widget)
		}
		if !ok[f.Type] {
			return fmt.Errorf("widget %q does not fit type %s", f.Widget, f.Type)
		}
		if f.Widget == "slider" && (f.minN == nil || f.maxN == nil) {
			return errors.New("slider needs min and max")
		}
	}
	if f.Type == TypeList {
		if f.Item == "" {
			f.Item = TypeString
		}
		if !listItemTypes[f.Item] {
			return fmt.Errorf("list item type %q not supported", f.Item)
		}
	}
	if len(f.Default) > 0 && !bytes.Equal(bytes.TrimSpace(f.Default), []byte("null")) {
		v, err := f.check(f.Default, true)
		if err != nil {
			return fmt.Errorf("default: %w", err)
		}
		f.defaultValue = v
	} else {
		f.Default = nil
		f.defaultValue = f.zero()
	}
	return nil
}

func (f *Field) zero() json.RawMessage {
	switch f.Type {
	case TypeInt, TypeFloat:
		if f.minN != nil && *f.minN > 0 {
			b, _ := json.Marshal(*f.minN)
			return b
		}
		return json.RawMessage("0")
	case TypeBool:
		return json.RawMessage("false")
	case TypeList, TypeMulti:
		return json.RawMessage("[]")
	case TypeMap:
		return json.RawMessage("{}")
	case TypeColor:
		return json.RawMessage(`"#000000"`)
	case TypeEnum:
		b, _ := json.Marshal(f.Options[0])
		return b
	case TypeDuration:
		if f.minD != nil {
			b, _ := json.Marshal(f.minD.String())
			return b
		}
		return json.RawMessage(`"0s"`)
	case TypeJSON:
		return json.RawMessage("null")
	default:
		return json.RawMessage(`""`)
	}
}

// Field returns the field for key.
func (s *Schema) Field(key string) (*Field, bool) {
	f, ok := s.fields[key]
	return f, ok
}

// Keys lists all field keys in page order.
func (s *Schema) Keys() []string {
	var keys []string
	for _, sec := range s.Sections {
		for _, f := range sec.Fields {
			keys = append(keys, f.Key)
		}
	}
	return keys
}

// Defaults returns the default value of every field.
func (s *Schema) Defaults() map[string]json.RawMessage {
	out := map[string]json.RawMessage{}
	for k, f := range s.fields {
		out[k] = f.defaultValue
	}
	return out
}

// DefaultValue is the field's default, or the zero value of its type.
func (f *Field) DefaultValue() json.RawMessage { return f.defaultValue }

// Canonical returns compact JSON for the schema, used for storage and hashing.
func (s *Schema) Canonical() []byte {
	b, _ := json.Marshal(s)
	return b
}

// Hash is a stable hash of the schema's canonical JSON.
func (s *Schema) Hash() string {
	sum := sha256.Sum256(s.Canonical())
	return hex.EncodeToString(sum[:])[:16]
}

// FieldErrors maps keys to a message.
type FieldErrors map[string]string

func (e FieldErrors) Error() string {
	var parts []string
	for k, v := range e {
		parts = append(parts, k+": "+v)
	}
	return "invalid settings: " + strings.Join(parts, "; ")
}

// ValidateValues checks a set of new values and returns them normalized.
func (s *Schema) ValidateValues(in map[string]json.RawMessage) (map[string]json.RawMessage, error) {
	out := map[string]json.RawMessage{}
	errs := FieldErrors{}
	for k, raw := range in {
		f, ok := s.fields[k]
		if !ok {
			errs[k] = "unknown setting"
			continue
		}
		v, err := f.Check(raw)
		if err != nil {
			errs[k] = err.Error()
			continue
		}
		out[k] = v
	}
	if len(errs) > 0 {
		return nil, errs
	}
	return out, nil
}

// Check validates one value and returns its canonical JSON. JSON null resets
// the field to its default.
func (f *Field) Check(raw json.RawMessage) (json.RawMessage, error) {
	if len(bytes.TrimSpace(raw)) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		if f.Type == TypeJSON {
			return json.RawMessage("null"), nil
		}
		return f.defaultValue, nil
	}
	return f.check(raw, false)
}

func (f *Field) check(raw json.RawMessage, isDefault bool) (json.RawMessage, error) {
	switch f.Type {
	case TypeString, TypeText, TypeSecret:
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return nil, errors.New("must be text")
		}
		if f.Required && s == "" && !isDefault {
			return nil, errors.New("is required")
		}
		n := len([]rune(s))
		if f.MinLen != nil && n < *f.MinLen && !(s == "" && !f.Required) {
			return nil, fmt.Errorf("must be at least %d characters", *f.MinLen)
		}
		if f.MaxLen != nil && n > *f.MaxLen {
			return nil, fmt.Errorf("must be at most %d characters", *f.MaxLen)
		}
		if f.re != nil && s != "" && !f.re.MatchString(s) {
			return nil, fmt.Errorf("must match %s", f.Pattern)
		}
		return marshal(s)
	case TypeInt, TypeFloat:
		var n float64
		if err := json.Unmarshal(raw, &n); err != nil {
			return nil, errors.New("must be a number")
		}
		if f.Type == TypeInt && n != math.Trunc(n) {
			return nil, errors.New("must be a whole number")
		}
		if f.minN != nil && n < *f.minN {
			return nil, fmt.Errorf("must be at least %v", *f.minN)
		}
		if f.maxN != nil && n > *f.maxN {
			return nil, fmt.Errorf("must be at most %v", *f.maxN)
		}
		if f.Type == TypeInt {
			return marshal(int64(n))
		}
		return marshal(n)
	case TypeBool:
		var b bool
		if err := json.Unmarshal(raw, &b); err != nil {
			return nil, errors.New("must be true or false")
		}
		return marshal(b)
	case TypeEnum:
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return nil, errors.New("must be text")
		}
		for _, o := range f.Options {
			if o == s {
				return marshal(s)
			}
		}
		return nil, fmt.Errorf("must be one of %s", strings.Join(f.Options, ", "))
	case TypeDuration:
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return nil, errors.New(`must be a duration like "30s" or "5m"`)
		}
		d, err := time.ParseDuration(s)
		if err != nil {
			return nil, errors.New(`must be a duration like "30s" or "5m"`)
		}
		if f.minD != nil && d < *f.minD {
			return nil, fmt.Errorf("must be at least %s", f.minD)
		}
		if f.maxD != nil && d > *f.maxD {
			return nil, fmt.Errorf("must be at most %s", f.maxD)
		}
		return marshal(d.String())
	case TypeList:
		var items []json.RawMessage
		if err := json.Unmarshal(raw, &items); err != nil {
			return nil, errors.New("must be a list")
		}
		if f.MaxItems != nil && len(items) > *f.MaxItems {
			return nil, fmt.Errorf("must have at most %d items", *f.MaxItems)
		}
		if items == nil {
			items = []json.RawMessage{}
		}
		item := Field{Key: f.Key, Type: f.Item, MinLen: f.MinLen, MaxLen: f.MaxLen, re: f.re, Pattern: f.Pattern, minN: f.minN, maxN: f.maxN}
		for i, it := range items {
			v, err := item.check(it, isDefault)
			if err != nil {
				return nil, fmt.Errorf("item %d %s", i+1, err)
			}
			items[i] = v
		}
		return marshal(items)
	case TypeColor, TypeURL, TypeEmail, TypeTime, TypeDate:
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return nil, errors.New("must be text")
		}
		s = strings.TrimSpace(s)
		if s == "" {
			if f.Required && !isDefault {
				return nil, errors.New("is required")
			}
			if f.Type == TypeColor {
				return nil, errors.New(`must be a color like "#3b82f6"`)
			}
			return marshal(s)
		}
		switch f.Type {
		case TypeColor:
			s = strings.ToLower(s)
			if len(s) == 4 && s[0] == '#' { // #abc → #aabbcc
				s = "#" + string([]byte{s[1], s[1], s[2], s[2], s[3], s[3]})
			}
			if !colorRe.MatchString(s) {
				return nil, errors.New(`must be a color like "#3b82f6"`)
			}
		case TypeURL:
			u, err := url.Parse(s)
			if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
				return nil, errors.New("must be an http:// or https:// address")
			}
		case TypeEmail:
			if len(s) > 254 || !emailRe.MatchString(s) {
				return nil, errors.New("must be an e-mail address")
			}
		case TypeTime:
			if !timeRe.MatchString(s) {
				return nil, errors.New(`must be a time like "09:30"`)
			}
		case TypeDate:
			if _, err := time.Parse("2006-01-02", s); err != nil {
				return nil, errors.New(`must be a date like "2026-12-31"`)
			}
		}
		if f.re != nil && !f.re.MatchString(s) {
			return nil, fmt.Errorf("must match %s", f.Pattern)
		}
		return marshal(s)
	case TypeMulti:
		var items []string
		if err := json.Unmarshal(raw, &items); err != nil {
			return nil, errors.New("must be a list of options")
		}
		seen := map[string]bool{}
		out := []string{}
		for _, it := range items {
			if seen[it] {
				continue
			}
			found := false
			for _, o := range f.Options {
				found = found || o == it
			}
			if !found {
				return nil, fmt.Errorf("%q is not one of %s", it, strings.Join(f.Options, ", "))
			}
			seen[it] = true
		}
		for _, o := range f.Options { // keep option order
			if seen[o] {
				out = append(out, o)
			}
		}
		if f.Required && len(out) == 0 && !isDefault {
			return nil, errors.New("pick at least one")
		}
		if f.MaxItems != nil && len(out) > *f.MaxItems {
			return nil, fmt.Errorf("pick at most %d", *f.MaxItems)
		}
		return marshal(out)
	case TypeMap:
		var m map[string]json.RawMessage
		if err := json.Unmarshal(raw, &m); err != nil || m == nil {
			return nil, errors.New("must be an object of names to values")
		}
		if f.MaxItems != nil && len(m) > *f.MaxItems {
			return nil, fmt.Errorf("must have at most %d entries", *f.MaxItems)
		}
		item := Field{Key: f.Key, Type: f.Item, MinLen: f.MinLen, MaxLen: f.MaxLen, re: f.re, Pattern: f.Pattern, minN: f.minN, maxN: f.maxN}
		for k, v := range m {
			if !mapKeyRe.MatchString(k) {
				return nil, fmt.Errorf("name %q is empty, too long or has control characters", k)
			}
			nv, err := item.check(v, isDefault)
			if err != nil {
				return nil, fmt.Errorf("%q %s", k, err)
			}
			m[k] = nv
		}
		return marshal(m)
	case TypeJSON:
		if !json.Valid(raw) {
			return nil, errors.New("must be valid JSON")
		}
		var buf bytes.Buffer
		if err := json.Compact(&buf, raw); err != nil {
			return nil, err
		}
		return buf.Bytes(), nil
	}
	return nil, fmt.Errorf("unknown type %q", f.Type)
}

// Migration says what happens to stored values when a schema changes.
type Migration struct {
	Set   map[string]json.RawMessage // new or reset values to store
	Notes map[string]string          // why a key was set
}

// Migrate compares stored values with the new schema. New keys get their
// defaults; stored values that no longer fit are reset to the default. Keys the
// schema no longer has are left alone (kept as hidden orphans).
func (s *Schema) Migrate(stored map[string]json.RawMessage) Migration {
	m := Migration{Set: map[string]json.RawMessage{}, Notes: map[string]string{}}
	for _, k := range s.Keys() {
		f := s.fields[k]
		old, ok := stored[k]
		if !ok {
			m.Set[k] = f.defaultValue
			m.Notes[k] = "new setting, default applied"
			continue
		}
		v, err := f.Check(old)
		if err != nil {
			m.Set[k] = f.defaultValue
			m.Notes[k] = "stored value no longer valid (" + err.Error() + "), reset to default"
			continue
		}
		if !bytes.Equal(v, old) {
			m.Set[k] = v
			m.Notes[k] = "value normalized for new schema"
		}
	}
	return m
}

// marshal encodes without HTML escaping so stored values stay readable.
func marshal(v any) (json.RawMessage, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}
