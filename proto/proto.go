// Package proto holds the JSON messages of the ayar.v1 WebSocket protocol.
// It is shared by the server and the Go SDK.
package proto

import "encoding/json"

// Subprotocol is the WebSocket subprotocol name.
const Subprotocol = "ayar.v1"

// Message types.
const (
	THello     = "hello"         // app → server
	TReady     = "ready"         // server → app: hello accepted, catch-up (if any) already sent
	TSnapshot  = "snapshot"      // server → app: full set of values
	TChanges   = "changes"       // server → app: changed keys since From
	TAck       = "ack"           // app → server
	TSet       = "set"           // app → server: the app changes its own settings
	TSetResult = "set_result"    // server → app: answer to a set
	TError     = "error"         // server → app
	TMetrics   = "metrics"       // app → server: metric samples (no answer)
	TScopes    = "scopes"        // app → server: scopes the app knows about, with names (no answer)
	TAction    = "action"        // server → app: run an action
	TResult    = "action_result" // app → server: how an action went
)

// Error codes.
const (
	CodeKeyRevoked    = "key_revoked"
	CodeSchemaInvalid = "schema_invalid"
	CodeSchemaNeeded  = "schema_needed"
	CodeBadMessage    = "bad_message"
	CodeAppDeleted    = "app_deleted"
)

// Item is one changed key. With Scope set it is an override for that scope,
// and a null Value means the override was removed.
type Item struct {
	Scope string          `json:"scope,omitempty"`
	Key   string          `json:"key"`
	Value json.RawMessage `json:"value"`
}

// ScopeInfo names one scope (a server, host, tenant, region...).
type ScopeInfo struct {
	ID   string `json:"id"`
	Name string `json:"name,omitempty"`
}

// Point is one metric sample. TS is unix milliseconds; 0 means "now".
type Point struct {
	Name  string  `json:"name"`
	Value float64 `json:"value"`
	TS    int64   `json:"ts,omitempty"`
}

// Message is every protocol message; T says which fields are used.
type Message struct {
	T          string                     `json:"t"`
	Rev        int64                      `json:"rev,omitempty"`
	From       *int64                     `json:"from,omitempty"`
	LastRev    int64                      `json:"last_rev,omitempty"`
	Schema     json.RawMessage            `json:"schema,omitempty"`
	SchemaHash string                     `json:"schema_hash,omitempty"`
	SDK        string                     `json:"sdk,omitempty"`
	Instance   string                     `json:"instance,omitempty"`
	Values     map[string]json.RawMessage `json:"values,omitempty"`
	Items      []Item                     `json:"items,omitempty"`
	By         string                     `json:"by,omitempty"`
	Rejected   map[string]string          `json:"rejected,omitempty"`
	Errors     map[string]string          `json:"errors,omitempty"`
	ID         string                     `json:"id,omitempty"`
	Code       string                     `json:"code,omitempty"`
	Message    string                     `json:"message,omitempty"`
	Points     []Point                    `json:"points,omitempty"`

	// Scopes: overrides per scope in a snapshot, the scope of a set or an
	// action, and scope names an app reports.
	Scoped map[string]map[string]json.RawMessage `json:"scoped,omitempty"`
	Scope  string                                `json:"scope,omitempty"`
	Scopes []ScopeInfo                           `json:"scopes,omitempty"`

	// Actions.
	Action string                     `json:"action,omitempty"`
	Params map[string]json.RawMessage `json:"params,omitempty"`
	OK     *bool                      `json:"ok,omitempty"`
	Output string                     `json:"output,omitempty"`
}
