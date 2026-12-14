// Package ayarclient is the Go SDK for the settings dashboard.
//
// An app describes its settings as a struct, binds it, and reads typed values
// that update live when someone changes them in the dashboard:
//
//	cli, err := ayarclient.Connect(ctx, ayarclient.Options{
//		URL:       "wss://settings.example.com/v1/ws",
//		Key:       os.Getenv("AYAR_KEY"),
//		CacheFile: "settings-cache.json",
//	})
//	cfg := ayarclient.Bind[BotSettings](cli)
//	log.Println(cfg.Get().Prefix)
//
// The client reconnects with backoff, catches up on what it missed using the
// last applied revision, and keeps the last values in CacheFile so the app can
// start while the dashboard is down.
package ayarclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"

	"github.com/mantikafasi/ayar/proto"
)

// Version is the SDK version sent in hello.
const Version = "go/0.1.0"

// State is the connection state.
type State int

const (
	StateConnecting State = iota // dialing or waiting to retry, never synced in this session
	StateOnline                  // connected and in sync
	StateOffline                 // lost the connection, retrying
)

func (s State) String() string {
	return [...]string{"connecting", "online", "offline"}[s]
}

// ErrOffline is returned by Set when the client is not connected.
var ErrOffline = errors.New("ayarclient: not connected to the settings server")

// SetError carries per-key validation errors from the server.
type SetError struct {
	Errors  map[string]string
	Message string
}

func (e *SetError) Error() string {
	if e.Message != "" {
		return "ayarclient: " + e.Message
	}
	var parts []string
	for k, v := range e.Errors {
		parts = append(parts, k+": "+v)
	}
	return "ayarclient: rejected: " + strings.Join(parts, "; ")
}

// Options configure a Client.
type Options struct {
	// URL of the server: wss://host/v1/ws, or just https://host.
	URL string
	// Key is the app's API key from the dashboard.
	Key string
	// CacheFile, if set, stores the last values so the app can start offline.
	// It holds secret values in plain text and is written with mode 0600.
	CacheFile string
	// Instance names this process, e.g. "shard-0". Defaults to hostname-pid.
	Instance string
	// Logger defaults to slog.Default().
	Logger *slog.Logger
	// MinBackoff and MaxBackoff bound the reconnect delay (default 1s and 30s).
	MinBackoff, MaxBackoff time.Duration
	// MetricsEvery is how often Gauge and Count samples are sent (default 5s).
	MetricsEvery time.Duration
	// Dashboard lays out the Stats tab; it is sent with the schema from Bind.
	Dashboard []Panel
	// Scope lets settings tagged scoped:"true" be overridden per scope (a
	// server, host, tenant...). See Settings.For and Client.ReportScopes.
	Scope *Scope
	// Actions are buttons on the app's page; register what each one does
	// with Client.Handle.
	Actions []Action
}

type listener func(rev int64, changed map[string]json.RawMessage)

// Client holds one WebSocket connection to the server.
type Client struct {
	opts Options
	url  string
	log  *slog.Logger

	mu        sync.RWMutex
	values    map[string]json.RawMessage
	scoped    map[string]map[string]json.RawMessage
	scopeLs   []func(scope string, changed []string)
	handlers  map[string]ActionFunc
	rev       int64
	state     State
	schema    json.RawMessage
	listeners []listener

	connMu  sync.Mutex
	wmu     sync.Mutex
	conn    *websocket.Conn
	pending map[string]chan *proto.Message
	seq     int

	startOnce sync.Once
	start     chan struct{}
	readyOnce sync.Once
	ready     chan struct{}
	stateCh   chan struct{}

	met metrics

	cancel context.CancelFunc
	done   chan struct{}
}

// Connect makes a client and starts connecting in the background. The first
// connection is made once Bind (or Start) supplies the schema; until then, and
// whenever the server is unreachable, values come from CacheFile.
func Connect(ctx context.Context, opts Options) (*Client, error) {
	if opts.Key == "" {
		return nil, errors.New("ayarclient: Key is required")
	}
	u, err := wsURL(opts.URL)
	if err != nil {
		return nil, err
	}
	if opts.Instance == "" {
		h, _ := os.Hostname()
		opts.Instance = fmt.Sprintf("%s-%d", h, os.Getpid())
	}
	if opts.MinBackoff <= 0 {
		opts.MinBackoff = time.Second
	}
	if opts.MaxBackoff <= 0 {
		opts.MaxBackoff = 30 * time.Second
	}
	if opts.MetricsEvery <= 0 {
		opts.MetricsEvery = 5 * time.Second
	}
	log := opts.Logger
	if log == nil {
		log = slog.Default()
	}
	c := &Client{opts: opts, url: u, log: log.With("component", "ayarclient"),
		values: map[string]json.RawMessage{}, scoped: map[string]map[string]json.RawMessage{}, handlers: map[string]ActionFunc{},
		pending: map[string]chan *proto.Message{},
		start:   make(chan struct{}), ready: make(chan struct{}), stateCh: make(chan struct{}), done: make(chan struct{}),
		met: metrics{gauges: map[string]float64{}, counts: map[string]float64{}}}
	if opts.CacheFile != "" {
		if err := c.loadCache(); err != nil && !errors.Is(err, os.ErrNotExist) {
			c.log.Warn("ignoring settings cache", "err", err)
		}
	}
	ctx, c.cancel = context.WithCancel(ctx)
	go c.run(ctx)
	go c.metricsLoop(ctx)
	return c, nil
}

func wsURL(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "", fmt.Errorf("ayarclient: bad URL %q", raw)
	}
	switch u.Scheme {
	case "http":
		u.Scheme = "ws"
	case "https":
		u.Scheme = "wss"
	case "ws", "wss":
	default:
		return "", errors.New("ayarclient: URL scheme must be ws, wss, http or https")
	}
	if u.Path == "" || u.Path == "/" {
		u.Path = "/v1/ws"
	}
	return u.String(), nil
}

// Start begins connecting without a schema (the server keeps whatever schema
// it has). Bind starts the client itself, with the schema of its struct.
func (c *Client) Start() { c.startWith(nil) }

// StartWithSchema begins connecting and sends schema, a ready-made schema
// document (the JSON that PUT /v1/schema takes), in every hello. Use it when
// the settings are not described by a Go struct.
func (c *Client) StartWithSchema(schema json.RawMessage) { c.startWith(schema) }

// OnChange calls fn after each applied revision that changed global values,
// with the changed keys in sorted order. It runs on the client's goroutine,
// so it should return quickly. Register it before starting the client.
func (c *Client) OnChange(fn func(rev int64, keys []string)) {
	c.subscribe(func(rev int64, changed map[string]json.RawMessage) {
		if len(changed) == 0 {
			return
		}
		keys := make([]string, 0, len(changed))
		for k := range changed {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		fn(rev, keys)
	})
}

func (c *Client) startWith(schema json.RawMessage) {
	c.startOnce.Do(func() {
		c.mu.Lock()
		c.schema = withExtras(schema, c.opts)
		c.mu.Unlock()
		close(c.start)
	})
}

// Close disconnects and stops reconnecting.
func (c *Client) Close() error {
	c.cancel()
	<-c.done
	return nil
}

// State returns the connection state.
func (c *Client) State() State {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.state
}

// StateChanged returns a channel that is closed the next time State changes.
func (c *Client) StateChanged() <-chan struct{} {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.stateCh
}

// Ready is closed after the first successful sync with the server.
func (c *Client) Ready() <-chan struct{} { return c.ready }

// Rev is the last revision applied.
func (c *Client) Rev() int64 {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.rev
}

// Value returns the raw JSON value of a key, or nil.
func (c *Client) Value(key string) json.RawMessage {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.values[key]
}

// Values returns a copy of all raw values.
func (c *Client) Values() map[string]json.RawMessage {
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := make(map[string]json.RawMessage, len(c.values))
	for k, v := range c.values {
		out[k] = v
	}
	return out
}

func (c *Client) subscribe(l listener) {
	c.mu.Lock()
	c.listeners = append(c.listeners, l)
	c.mu.Unlock()
}

func (c *Client) setState(s State) {
	c.mu.Lock()
	if c.state == s {
		c.mu.Unlock()
		return
	}
	c.state = s
	close(c.stateCh)
	c.stateCh = make(chan struct{})
	c.mu.Unlock()
	c.log.Info("settings connection", "state", s.String())
}

// Set changes one of the app's own settings through the server. The change
// comes back to every instance (this one too) as a normal update.
func (c *Client) Set(ctx context.Context, key string, value any) error {
	return c.SetMany(ctx, map[string]any{key: value})
}

// SetMany changes several settings in one revision.
func (c *Client) SetMany(ctx context.Context, values map[string]any) error {
	return c.set(ctx, "", values)
}

// SetFor sets overrides for one scope. A nil value removes that override,
// so the global value applies again.
func (c *Client) SetFor(ctx context.Context, scope string, values map[string]any) error {
	if scope == "" {
		return errors.New("ayarclient: SetFor needs a scope")
	}
	return c.set(ctx, scope, values)
}

func (c *Client) set(ctx context.Context, scope string, values map[string]any) error {
	raw := map[string]json.RawMessage{}
	for k, v := range values {
		if d, ok := v.(time.Duration); ok {
			v = d.String()
		}
		b, err := json.Marshal(v)
		if err != nil {
			return fmt.Errorf("ayarclient: %s: %w", k, err)
		}
		raw[k] = b
	}
	c.connMu.Lock()
	conn := c.conn
	if conn == nil || c.State() != StateOnline {
		c.connMu.Unlock()
		return ErrOffline
	}
	c.seq++
	id := strconv.Itoa(c.seq)
	ch := make(chan *proto.Message, 1)
	c.pending[id] = ch
	c.connMu.Unlock()
	defer func() {
		c.connMu.Lock()
		delete(c.pending, id)
		c.connMu.Unlock()
	}()
	if err := c.write(ctx, conn, &proto.Message{T: proto.TSet, ID: id, Values: raw, Scope: scope}); err != nil {
		return ErrOffline
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case res, ok := <-ch:
		if !ok {
			return ErrOffline
		}
		if len(res.Errors) > 0 || res.Message != "" {
			return &SetError{Errors: res.Errors, Message: res.Message}
		}
		return nil
	}
}

type fatalError struct{ error }

var errResync = errors.New("revision gap, resyncing")

func (c *Client) run(ctx context.Context) {
	defer close(c.done)
	select {
	case <-ctx.Done():
		return
	case <-c.start:
	}
	backoff := c.opts.MinBackoff
	for {
		synced, err := c.session(ctx)
		if ctx.Err() != nil {
			return
		}
		if isClosed(c.ready) {
			c.setState(StateOffline)
		}
		if synced {
			backoff = c.opts.MinBackoff
		}
		if errors.Is(err, errResync) {
			continue // reconnect right away
		}
		var fe fatalError
		if errors.As(err, &fe) {
			backoff = c.opts.MaxBackoff
		}
		wait := backoff + time.Duration(rand.Int64N(int64(backoff)/2+1))
		c.log.Warn("settings server unreachable, retrying", "err", err, "in", wait.Round(time.Millisecond))
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		backoff *= 2
		if backoff > c.opts.MaxBackoff {
			backoff = c.opts.MaxBackoff
		}
	}
}

func isClosed(ch chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

// session runs one connection. synced reports whether it reached ready.
func (c *Client) session(ctx context.Context) (synced bool, err error) {
	dctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	conn, resp, err := websocket.Dial(dctx, c.url, &websocket.DialOptions{
		Subprotocols: []string{proto.Subprotocol},
		HTTPHeader:   http.Header{"Authorization": {"Bearer " + c.opts.Key}},
	})
	cancel()
	if err != nil {
		if resp != nil && resp.StatusCode == http.StatusUnauthorized {
			return false, fatalError{errors.New("API key rejected")}
		}
		return false, err
	}
	conn.SetReadLimit(4 << 20)
	defer conn.CloseNow()

	c.mu.RLock()
	hello := &proto.Message{T: proto.THello, LastRev: c.rev, Schema: c.schema, SDK: Version, Instance: c.opts.Instance}
	c.mu.RUnlock()
	if err := c.write(ctx, conn, hello); err != nil {
		return false, err
	}
	c.connMu.Lock()
	c.conn = conn
	c.connMu.Unlock()
	defer func() {
		c.connMu.Lock()
		c.conn = nil
		for id, ch := range c.pending {
			close(ch)
			delete(c.pending, id)
		}
		c.connMu.Unlock()
	}()

	for {
		var m proto.Message
		if err := wsjson.Read(ctx, conn, &m); err != nil {
			return synced, err
		}
		switch m.T {
		case proto.TSnapshot:
			c.apply(ctx, conn, m.Rev, m.Values, m.Scoped, nil, true)
		case proto.TChanges:
			cur := c.Rev()
			if m.Rev <= cur {
				continue // already applied
			}
			if m.From != nil && *m.From != cur {
				return synced, errResync
			}
			vals := make(map[string]json.RawMessage, len(m.Items))
			var scoped []proto.Item
			for _, it := range m.Items {
				if it.Scope != "" {
					scoped = append(scoped, it)
					continue
				}
				vals[it.Key] = it.Value
			}
			c.apply(ctx, conn, m.Rev, vals, nil, scoped, false)
		case proto.TReady:
			synced = true
			c.setState(StateOnline)
			c.readyOnce.Do(func() { close(c.ready) })
		case proto.TSetResult:
			c.connMu.Lock()
			ch := c.pending[m.ID]
			c.connMu.Unlock()
			if ch != nil {
				select {
				case ch <- &m:
				default:
				}
			}
		case proto.TAction:
			go c.runAction(ctx, m)
		case proto.TError:
			c.log.Error("settings server error", "code", m.Code, "msg", m.Message)
			switch m.Code {
			case proto.CodeKeyRevoked, proto.CodeSchemaInvalid, "app_deleted":
				return synced, fatalError{fmt.Errorf("%s: %s", m.Code, m.Message)}
			}
		}
	}
}

func (c *Client) apply(ctx context.Context, conn *websocket.Conn, rev int64, vals map[string]json.RawMessage, snapScoped map[string]map[string]json.RawMessage, items []proto.Item, full bool) {
	c.mu.Lock()
	scopeChanged := c.applyScoped(snapScoped, items, full)
	old := c.values
	next := make(map[string]json.RawMessage, len(old)+len(vals))
	if !full {
		for k, v := range old {
			next[k] = v
		}
	}
	changed := map[string]json.RawMessage{}
	for k, v := range vals {
		next[k] = v
		if string(old[k]) != string(v) {
			changed[k] = v
		}
	}
	c.values = next
	c.rev = rev
	ls := append([]listener(nil), c.listeners...)
	sls := append([]func(string, []string){}, c.scopeLs...)
	scopedCopy := c.scopedCopyLocked()
	c.mu.Unlock()

	if c.opts.CacheFile != "" {
		if err := c.saveCache(next, scopedCopy, rev); err != nil {
			c.log.Warn("could not write settings cache", "err", err)
		}
	}
	for _, l := range ls {
		l(rev, changed)
	}
	// A global change also changes every scope that doesn't override it.
	if len(changed) > 0 {
		for scope := range scopedCopy {
			var keys []string
			for k := range changed {
				if _, over := scopedCopy[scope][k]; !over {
					keys = append(keys, k)
				}
			}
			if len(keys) > 0 {
				scopeChanged[scope] = append(scopeChanged[scope], keys...)
			}
		}
	}
	for scope, keys := range scopeChanged {
		for _, l := range sls {
			l(scope, keys)
		}
	}
	c.write(ctx, conn, &proto.Message{T: proto.TAck, Rev: rev})
}

// applyScoped updates overrides; c.mu must be held. It returns the keys
// that changed per scope.
func (c *Client) applyScoped(snap map[string]map[string]json.RawMessage, items []proto.Item, full bool) map[string][]string {
	changed := map[string][]string{}
	if full {
		old := c.scoped
		c.scoped = map[string]map[string]json.RawMessage{}
		for scope, vals := range snap {
			c.scoped[scope] = map[string]json.RawMessage{}
			for k, v := range vals {
				c.scoped[scope][k] = v
				if string(old[scope][k]) != string(v) {
					changed[scope] = append(changed[scope], k)
				}
			}
		}
		for scope, vals := range old {
			for k := range vals {
				if _, ok := c.scoped[scope][k]; !ok {
					changed[scope] = append(changed[scope], k)
				}
			}
		}
		return changed
	}
	for _, it := range items {
		if string(it.Value) == "null" || len(it.Value) == 0 {
			if _, ok := c.scoped[it.Scope][it.Key]; ok {
				delete(c.scoped[it.Scope], it.Key)
				if len(c.scoped[it.Scope]) == 0 {
					delete(c.scoped, it.Scope)
				}
				changed[it.Scope] = append(changed[it.Scope], it.Key)
			}
			continue
		}
		if c.scoped[it.Scope] == nil {
			c.scoped[it.Scope] = map[string]json.RawMessage{}
		}
		if string(c.scoped[it.Scope][it.Key]) != string(it.Value) {
			c.scoped[it.Scope][it.Key] = it.Value
			changed[it.Scope] = append(changed[it.Scope], it.Key)
		}
	}
	return changed
}

func (c *Client) scopedCopyLocked() map[string]map[string]json.RawMessage {
	out := make(map[string]map[string]json.RawMessage, len(c.scoped))
	for scope, vals := range c.scoped {
		m := make(map[string]json.RawMessage, len(vals))
		for k, v := range vals {
			m[k] = v
		}
		out[scope] = m
	}
	return out
}

// write sends one message; writes from several goroutines are serialized.
func (c *Client) write(ctx context.Context, conn *websocket.Conn, m *proto.Message) error {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	wctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return wsjson.Write(wctx, conn, m)
}

type cacheFile struct {
	Rev    int64                                 `json:"rev"`
	Values map[string]json.RawMessage            `json:"values"`
	Scoped map[string]map[string]json.RawMessage `json:"scoped,omitempty"`
}

func (c *Client) loadCache() error {
	b, err := os.ReadFile(c.opts.CacheFile)
	if err != nil {
		return err
	}
	var cf cacheFile
	if err := json.Unmarshal(b, &cf); err != nil {
		return err
	}
	if cf.Values == nil {
		cf.Values = map[string]json.RawMessage{}
	}
	if cf.Scoped == nil {
		cf.Scoped = map[string]map[string]json.RawMessage{}
	}
	c.values, c.scoped, c.rev = cf.Values, cf.Scoped, cf.Rev
	return nil
}

func (c *Client) saveCache(vals map[string]json.RawMessage, scoped map[string]map[string]json.RawMessage, rev int64) error {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(cacheFile{Rev: rev, Values: vals, Scoped: scoped}); err != nil {
		return err
	}
	b := buf.Bytes()
	dir := filepath.Dir(c.opts.CacheFile)
	tmp, err := os.CreateTemp(dir, ".ayar-cache-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), c.opts.CacheFile)
}
