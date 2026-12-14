package ayarclient

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
)

// Settings is a live, typed view of an app's settings.
type Settings[T any] struct {
	cli    *Client
	fields []boundField
	byKey  map[string]*boundField
	cur    atomic.Pointer[T]

	mu       sync.Mutex
	onChange map[string][]func(old, new any)
	watchers []func(old, new T)
}

type boundField struct {
	key   string
	index []int
	typ   reflect.Type
	def   json.RawMessage
}

var durationType = reflect.TypeOf(time.Duration(0))
var rawType = reflect.TypeOf(json.RawMessage(nil))

// Bind describes T as the app's settings schema, sends it to the server and
// returns a live typed view. T must be a struct; each exported field is a
// setting. It panics if T can't be described, which is a programming error.
//
// Struct tags:
//
//	ayar:"key"            setting key (default: the field name in snake_case; "-" skips)
//	label, help           text shown in the dashboard
//	default:"..."         default value (lists: comma separated)
//	section:"id"          section id (default "general"); section_label sets its title
//	type:"..."            override the type guessed from the Go type: text, secret, json,
//	                      enum, duration, color, url, email, time, date (strings)
//	options:"a,b,c"       choices: a string becomes an enum, a []string a multiselect
//	min, max, step        number (or duration) limits
//	min_len, max_len, pattern, max_items
//	widget:"..."          slider, segmented, radio, textarea, tags, checkbox, checkboxes
//	placeholder, unit     input hint, and a unit shown after numbers ("ms", "%")
//	show_if:"key=value"   only show when another setting has this value
//	section_description   text under the section title
//	required, restart, readonly:"true"  (readonly: only the app changes it, with Set)
//	scoped:"true"         can be overridden per scope (needs Options.Scope); read with For
//
// A map[string]string (or int, float, bool) becomes a "map" setting.
func Bind[T any](cli *Client) *Settings[T] {
	sch, fields, err := describe(reflect.TypeOf((*T)(nil)).Elem())
	if err != nil {
		panic("ayarclient.Bind: " + err.Error())
	}
	s := &Settings[T]{cli: cli, fields: fields, byKey: map[string]*boundField{}, onChange: map[string][]func(old, new any){}}
	for i := range s.fields {
		s.byKey[s.fields[i].key] = &s.fields[i]
	}
	first := s.decode(cli.Values())
	s.cur.Store(&first)
	cli.subscribe(s.update)
	raw, _ := json.Marshal(sch)
	cli.startWith(raw)
	return s
}

// Get returns the latest values. It is safe to call from any goroutine.
// Treat slices in the result as read-only.
func (s *Settings[T]) Get() T { return *s.cur.Load() }

// OnChange calls fn after key changes, with the old and new values as the
// field's Go type (e.g. bool, string, []string, time.Duration).
func (s *Settings[T]) OnChange(key string, fn func(old, new any)) {
	if _, ok := s.byKey[key]; !ok {
		panic("ayarclient: OnChange: unknown key " + key)
	}
	s.mu.Lock()
	s.onChange[key] = append(s.onChange[key], fn)
	s.mu.Unlock()
}

// Watch calls fn after every applied revision that changed something.
func (s *Settings[T]) Watch(fn func(old, new T)) {
	s.mu.Lock()
	s.watchers = append(s.watchers, fn)
	s.mu.Unlock()
}

// Client returns the underlying client.
func (s *Settings[T]) Client() *Client { return s.cli }

func (s *Settings[T]) update(_ int64, changed map[string]json.RawMessage) {
	if len(changed) == 0 {
		return
	}
	prev := *s.cur.Load()
	next := s.decode(s.cli.Values())
	s.cur.Store(&next)

	s.mu.Lock()
	handlers := map[string][]func(old, new any){}
	for k := range changed {
		if hs := s.onChange[k]; len(hs) > 0 {
			handlers[k] = append([]func(old, new any){}, hs...)
		}
	}
	watchers := append([]func(old, new T){}, s.watchers...)
	s.mu.Unlock()

	pv, nv := reflect.ValueOf(prev), reflect.ValueOf(next)
	for k, hs := range handlers {
		f := s.byKey[k]
		o, n := pv.FieldByIndex(f.index).Interface(), nv.FieldByIndex(f.index).Interface()
		for _, h := range hs {
			h(o, n)
		}
	}
	for _, w := range watchers {
		w(prev, next)
	}
}

func (s *Settings[T]) decode(vals map[string]json.RawMessage) T {
	var out T
	rv := reflect.ValueOf(&out).Elem()
	for _, f := range s.fields {
		raw, ok := vals[f.key]
		if !ok {
			raw = f.def
		}
		dst := rv.FieldByIndex(f.index)
		if err := decodeInto(dst, raw); err != nil {
			s.cli.log.Warn("bad setting value, using default", "key", f.key, "err", err)
			decodeInto(dst, f.def)
		}
	}
	return out
}

func decodeInto(dst reflect.Value, raw json.RawMessage) error {
	if len(raw) == 0 {
		return nil
	}
	if dst.Type() == durationType {
		var str string
		if err := json.Unmarshal(raw, &str); err != nil {
			return err
		}
		d, err := time.ParseDuration(str)
		if err != nil {
			return err
		}
		dst.SetInt(int64(d))
		return nil
	}
	p := reflect.New(dst.Type())
	if err := json.Unmarshal(raw, p.Interface()); err != nil {
		return err
	}
	dst.Set(p.Elem())
	return nil
}

type wireSchema struct {
	Sections []wireSection `json:"sections"`
}

type wireSection struct {
	ID          string           `json:"id"`
	Label       string           `json:"label,omitempty"`
	Description string           `json:"description,omitempty"`
	Fields      []map[string]any `json:"fields"`
}

func snake(s string) string {
	var b strings.Builder
	rs := []rune(s)
	for i, r := range rs {
		if unicode.IsUpper(r) {
			if i > 0 && (unicode.IsLower(rs[i-1]) || (i+1 < len(rs) && unicode.IsLower(rs[i+1]))) {
				b.WriteByte('_')
			}
			r = unicode.ToLower(r)
		}
		b.WriteRune(r)
	}
	return b.String()
}

func title(id string) string {
	s := strings.ReplaceAll(id, "_", " ")
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

func scalarType(t reflect.Type) (string, bool) {
	switch t.Kind() {
	case reflect.String:
		return "string", true
	case reflect.Bool:
		return "bool", true
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return "int", true
	case reflect.Float32, reflect.Float64:
		return "float", true
	}
	return "", false
}

func describe(t reflect.Type) (*wireSchema, []boundField, error) {
	if t.Kind() != reflect.Struct {
		return nil, nil, fmt.Errorf("%s is not a struct", t)
	}
	sch := &wireSchema{}
	secIdx := map[string]int{}
	var fields []boundField
	for i := 0; i < t.NumField(); i++ {
		sf := t.Field(i)
		if !sf.IsExported() {
			continue
		}
		key := sf.Tag.Get("ayar")
		if key == "-" {
			continue
		}
		if key == "" {
			key = snake(sf.Name)
		}
		tag := func(n string) string { return sf.Tag.Get(n) }
		f := map[string]any{"key": key}
		typ := tag("type")
		var itemType string
		switch {
		case typ != "":
		case sf.Type == durationType:
			typ = "duration"
		case sf.Type.Kind() == reflect.Map && sf.Type.Key().Kind() == reflect.String:
			if it, ok := scalarType(sf.Type.Elem()); ok {
				typ, itemType = "map", it
			} else {
				typ = "json"
			}
		case sf.Type == rawType || sf.Type.Kind() == reflect.Map || sf.Type.Kind() == reflect.Interface:
			typ = "json"
		case sf.Type.Kind() == reflect.Slice && sf.Type.Elem().Kind() == reflect.String && tag("options") != "":
			typ = "multiselect"
		case sf.Type.Kind() == reflect.Slice:
			it, ok := scalarType(sf.Type.Elem())
			if !ok {
				return nil, nil, fmt.Errorf("field %s: list of %s not supported", sf.Name, sf.Type.Elem())
			}
			typ, itemType = "list", it
		case tag("options") != "":
			typ = "enum"
		default:
			st, ok := scalarType(sf.Type)
			if !ok {
				return nil, nil, fmt.Errorf("field %s: type %s not supported", sf.Name, sf.Type)
			}
			typ = st
		}
		f["type"] = typ
		if itemType != "" {
			f["item"] = itemType
		}
		label := tag("label")
		if label == "" {
			label = title(snake(sf.Name))
		}
		f["label"] = label
		if v := tag("help"); v != "" {
			f["help"] = v
		}
		if v := tag("options"); v != "" {
			opts := strings.Split(v, ",")
			for i := range opts {
				opts[i] = strings.TrimSpace(opts[i])
			}
			f["options"] = opts
		}
		for _, n := range []string{"min", "max"} {
			if v := tag(n); v != "" {
				if typ == "duration" {
					f[n] = v
				} else if x, err := strconv.ParseFloat(v, 64); err == nil {
					f[n] = x
				} else {
					return nil, nil, fmt.Errorf("field %s: %s=%q is not a number", sf.Name, n, v)
				}
			}
		}
		for _, n := range []string{"min_len", "max_len", "max_items"} {
			if v := tag(n); v != "" {
				x, err := strconv.Atoi(v)
				if err != nil {
					return nil, nil, fmt.Errorf("field %s: %s=%q is not a whole number", sf.Name, n, v)
				}
				f[n] = x
			}
		}
		if v := tag("step"); v != "" {
			x, _ := strconv.ParseFloat(v, 64)
			f["step"] = x
		}
		if v := tag("pattern"); v != "" {
			f["pattern"] = v
		}
		if tag("required") == "true" {
			f["required"] = true
		}
		if tag("restart") == "true" {
			f["restart"] = true
		}
		if tag("readonly") == "true" {
			f["readonly"] = true
		}
		if tag("scoped") == "true" {
			f["scoped"] = true
		}
		for _, n := range []string{"widget", "placeholder", "unit"} {
			if v := tag(n); v != "" {
				f[n] = v
			}
		}
		if v := tag("show_if"); v != "" {
			k, val, ok := strings.Cut(v, "=")
			if !ok {
				return nil, nil, fmt.Errorf("field %s: show_if must look like key=value", sf.Name)
			}
			var eq any = val
			if json.Valid([]byte(val)) {
				eq = json.RawMessage(val)
			}
			f["show_if"] = map[string]any{"key": strings.TrimSpace(k), "equals": eq}
		}
		var def json.RawMessage
		if v, ok := sf.Tag.Lookup("default"); ok {
			d, err := defaultJSON(typ, itemType, v)
			if err != nil {
				return nil, nil, fmt.Errorf("field %s: default: %w", sf.Name, err)
			}
			f["default"] = d
			def = d
		}
		sec := tag("section")
		if sec == "" {
			sec = "general"
		}
		idx, ok := secIdx[sec]
		if !ok {
			idx = len(sch.Sections)
			secIdx[sec] = idx
			sch.Sections = append(sch.Sections, wireSection{ID: sec, Label: title(sec)})
		}
		if v := tag("section_label"); v != "" {
			sch.Sections[idx].Label = v
		}
		if v := tag("section_description"); v != "" {
			sch.Sections[idx].Description = v
		}
		sch.Sections[idx].Fields = append(sch.Sections[idx].Fields, f)
		fields = append(fields, boundField{key: key, index: sf.Index, typ: sf.Type, def: def})
	}
	if len(fields) == 0 {
		return nil, nil, fmt.Errorf("%s has no settings fields", t)
	}
	return sch, fields, nil
}

func defaultJSON(typ, item, v string) (json.RawMessage, error) {
	switch typ {
	case "bool":
		b, err := strconv.ParseBool(v)
		if err != nil {
			return nil, err
		}
		return json.Marshal(b)
	case "int", "float":
		x, err := strconv.ParseFloat(v, 64)
		if err != nil {
			return nil, err
		}
		return json.Marshal(x)
	case "json":
		if !json.Valid([]byte(v)) {
			return nil, errors.New("not valid JSON")
		}
		return json.RawMessage(v), nil
	case "map":
		if !json.Valid([]byte(v)) {
			return nil, errors.New(`map default must be JSON like {"a":"b"}`)
		}
		return json.RawMessage(v), nil
	case "multiselect":
		return defaultJSON("list", "string", v)
	case "list":
		items := []json.RawMessage{}
		if strings.TrimSpace(v) != "" {
			for _, p := range strings.Split(v, ",") {
				d, err := defaultJSON(item, "", strings.TrimSpace(p))
				if err != nil {
					return nil, err
				}
				items = append(items, d)
			}
		}
		return json.Marshal(items)
	default: // string, text, secret, enum, duration
		return json.Marshal(v)
	}
}
