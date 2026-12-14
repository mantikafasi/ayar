package ayarclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"

	"github.com/mantikafasi/ayar/proto"
)

// Scope says what settings can be overridden per: a server, host, tenant,
// region, anything with an id. Fields tagged scoped:"true" can then have a
// different value for each scope, set in the dashboard or with SetFor.
type Scope struct {
	Label  string `json:"label"`            // one of them, e.g. "Server" or "Host"
	Plural string `json:"plural,omitempty"` // e.g. "Servers"
	Help   string `json:"help,omitempty"`
}

// ScopeInfo names one scope for ReportScopes.
type ScopeInfo = proto.ScopeInfo

// ValueFor returns a key's raw value for a scope: its override if it has
// one, otherwise the global value.
func (c *Client) ValueFor(scope, key string) json.RawMessage {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if v, ok := c.scoped[scope][key]; ok {
		return v
	}
	return c.values[key]
}

// ValuesFor returns every value as seen by one scope.
func (c *Client) ValuesFor(scope string) map[string]json.RawMessage {
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := make(map[string]json.RawMessage, len(c.values))
	for k, v := range c.values {
		out[k] = v
	}
	for k, v := range c.scoped[scope] {
		out[k] = v
	}
	return out
}

// Overrides returns the raw overrides of one scope (only the keys it overrides).
func (c *Client) Overrides(scope string) map[string]json.RawMessage {
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := map[string]json.RawMessage{}
	for k, v := range c.scoped[scope] {
		out[k] = v
	}
	return out
}

// ScopesWithOverrides lists the scopes that override anything.
func (c *Client) ScopesWithOverrides() []string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := make([]string, 0, len(c.scoped))
	for s := range c.scoped {
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}

// OnScopeChange calls fn when what a scope sees changes: its overrides, or a
// global value it doesn't override. keys lists what changed.
func (c *Client) OnScopeChange(fn func(scope string, keys []string)) {
	c.mu.Lock()
	c.scopeLs = append(c.scopeLs, fn)
	c.mu.Unlock()
}

// ReportScopes tells the dashboard which scopes exist and their names (for
// example the servers a bot is in), so they can be picked there. It is safe
// to call again whenever the list changes; known scopes are updated.
func (c *Client) ReportScopes(ctx context.Context, scopes []ScopeInfo) error {
	c.connMu.Lock()
	conn := c.conn
	c.connMu.Unlock()
	if conn == nil {
		return ErrOffline
	}
	for len(scopes) > 0 {
		n := min(len(scopes), 500)
		if err := c.write(ctx, conn, &proto.Message{T: proto.TScopes, Scopes: scopes[:n]}); err != nil {
			return ErrOffline
		}
		scopes = scopes[n:]
	}
	return nil
}

// For returns the settings as one scope sees them: overrides where it has
// them, global values elsewhere.
func (s *Settings[T]) For(scope string) T {
	return s.decode(s.cli.ValuesFor(scope))
}

// Action is a button on the app's page. The dashboard sends it to the app
// when pressed; register what it does with Client.Handle.
type Action struct {
	ID      string        `json:"id"`
	Label   string        `json:"label,omitempty"`
	Help    string        `json:"help,omitempty"`
	Confirm string        `json:"confirm,omitempty"` // question asked before running
	Danger  bool          `json:"danger,omitempty"`
	Scoped  bool          `json:"scoped,omitempty"`  // run for one scope, picked when pressed
	Target  string        `json:"target,omitempty"`  // "one" (default) or "all" instances
	Access  string        `json:"access,omitempty"`  // "edit" (default) or "manage"
	Timeout string        `json:"timeout,omitempty"` // default "60s"
	Fields  []ActionField `json:"fields,omitempty"`  // inputs asked for when pressed
}

// ActionField is one input of an action. Type is any setting type
// ("string", "int", "bool", "enum", "text"...).
type ActionField struct {
	Key         string   `json:"key"`
	Type        string   `json:"type"`
	Label       string   `json:"label,omitempty"`
	Help        string   `json:"help,omitempty"`
	Default     any      `json:"default,omitempty"`
	Required    bool     `json:"required,omitempty"`
	Options     []string `json:"options,omitempty"`
	Min         *float64 `json:"min,omitempty"`
	Max         *float64 `json:"max,omitempty"`
	Placeholder string   `json:"placeholder,omitempty"`
	Widget      string   `json:"widget,omitempty"`
}

// ActionRequest is one press of an action button.
type ActionRequest struct {
	Action string
	Scope  string                     // set for scoped actions
	Params map[string]json.RawMessage // inputs, checked against the action's fields
	By     string

	output []byte
}

// Decode fills v (a pointer to a struct or map) from Params, using json tags.
func (r *ActionRequest) Decode(v any) error {
	b, _ := json.Marshal(r.Params)
	return json.Unmarshal(b, v)
}

// Param returns one input as a string, number or bool, or nil.
func (r *ActionRequest) Param(key string) any {
	var v any
	json.Unmarshal(r.Params[key], &v)
	return v
}

// Print adds text to the output shown under the run in the dashboard.
func (r *ActionRequest) Print(a ...any) { r.output = fmt.Append(r.output, a...) }

// Printf adds formatted text to the output.
func (r *ActionRequest) Printf(format string, a ...any) {
	r.output = fmt.Appendf(r.output, format, a...)
}

// ActionFunc runs an action. The returned message is shown in the
// dashboard; an error marks the run as failed.
type ActionFunc func(ctx context.Context, req *ActionRequest) (string, error)

// Handle registers what an action does. Actions without a handler answer
// with an error: "this instance has no handler for <action>".
func (c *Client) Handle(action string, fn ActionFunc) {
	c.mu.Lock()
	c.handlers[action] = fn
	c.mu.Unlock()
}

func (c *Client) runAction(ctx context.Context, m proto.Message) {
	c.mu.RLock()
	fn := c.handlers[m.Action]
	c.mu.RUnlock()
	req := &ActionRequest{Action: m.Action, Scope: m.Scope, Params: m.Params, By: m.By}
	ok := false
	var msg string
	var err error
	if fn == nil {
		err = errors.New("this instance has no handler for " + m.Action)
	} else {
		func() {
			defer func() {
				if p := recover(); p != nil {
					err = fmt.Errorf("panic: %v", p)
				}
			}()
			msg, err = fn(ctx, req)
		}()
	}
	if err != nil {
		msg = err.Error()
	} else {
		ok = true
	}
	c.connMu.Lock()
	cn := c.conn
	c.connMu.Unlock()
	if cn == nil {
		c.log.Warn("action finished while offline; result lost", "action", m.Action)
		return
	}
	c.write(ctx, cn, &proto.Message{T: proto.TResult, ID: m.ID, OK: &ok, Message: msg, Output: string(req.output)})
}
