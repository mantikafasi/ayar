// Package core ties storage, schema validation and live delivery together.
// Every write to an app's settings goes through Service so that revisions are
// stored and sent to connected apps in the same order.
package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"sync"
	"time"

	"github.com/mantikafasi/ayar/internal/schema"
	"github.com/mantikafasi/ayar/internal/store"
	"github.com/mantikafasi/ayar/proto"
)

// ErrNoSchema is returned when an app has no schema yet.
var ErrNoSchema = errors.New("this app has no schema yet")

// Peer is one connected app instance.
type Peer interface {
	// Send queues a message without blocking. It returns false if the peer is
	// closed or too slow, in which case it closes itself.
	Send(msg *proto.Message) bool
	// Close disconnects the peer with a WebSocket close code and reason.
	Close(code int, reason string)
	Info() PeerInfo
}

// PeerInfo describes a connected instance.
type PeerInfo struct {
	Instance    string    `json:"instance"`
	SDK         string    `json:"sdk"`
	ConnectedAt time.Time `json:"connected_at"`
	AckedRev    int64     `json:"acked_rev"`
}

// Event goes to browser sessions over SSE.
type Event struct {
	Type string `json:"type"`
	App  string `json:"app,omitempty"`
	Data any    `json:"data,omitempty"`
}

// Service is the core of the server.
type Service struct {
	Store *store.Store

	mu       sync.Mutex
	appLocks map[string]*sync.Mutex
	peers    map[string]map[Peer]struct{}
	schemas  map[string]*schema.Schema
	subs     map[chan Event]struct{}
	lastMet  map[string]time.Time
	runs     map[int64]*pendingRun
}

// New makes a Service.
func New(st *store.Store) *Service {
	return &Service{
		Store:    st,
		appLocks: map[string]*sync.Mutex{},
		peers:    map[string]map[Peer]struct{}{},
		schemas:  map[string]*schema.Schema{},
		subs:     map[chan Event]struct{}{},
		lastMet:  map[string]time.Time{},
	}
}

func (s *Service) lock(slug string) func() {
	s.mu.Lock()
	l, ok := s.appLocks[slug]
	if !ok {
		l = &sync.Mutex{}
		s.appLocks[slug] = l
	}
	s.mu.Unlock()
	l.Lock()
	return l.Unlock
}

// Schema returns an app's current schema, or nil if it has none.
func (s *Service) Schema(slug string) (*schema.Schema, error) {
	s.mu.Lock()
	sc, ok := s.schemas[slug]
	s.mu.Unlock()
	if ok {
		return sc, nil
	}
	body, err := s.Store.Schema(slug)
	if err != nil || body == nil {
		return nil, err
	}
	sc, err = schema.Parse(body)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.schemas[slug] = sc
	s.mu.Unlock()
	return sc, nil
}

// Values returns the current values for the app's schema keys (orphans left
// out) and the revision. Secrets are included in plain text: callers that
// serve a browser must use UIValues.
func (s *Service) Values(slug string) (map[string]json.RawMessage, int64, error) {
	sc, err := s.Schema(slug)
	if err != nil {
		return nil, 0, err
	}
	vals, rev, err := s.Store.Values(slug)
	if err != nil {
		return nil, 0, err
	}
	if sc == nil {
		return vals, rev, nil
	}
	out := map[string]json.RawMessage{}
	for _, k := range sc.Keys() {
		if v, ok := vals[k]; ok {
			out[k] = v
		} else {
			f, _ := sc.Field(k)
			out[k] = f.DefaultValue()
		}
	}
	return out, rev, nil
}

// UIValues is Values with secrets removed. secretsSet lists secret keys
// that have a non-empty value.
func (s *Service) UIValues(slug string) (vals map[string]json.RawMessage, secretsSet []string, rev int64, err error) {
	vals, rev, err = s.Values(slug)
	if err != nil {
		return nil, nil, 0, err
	}
	sc, _ := s.Schema(slug)
	secretsSet = []string{}
	if sc != nil {
		for k, v := range vals {
			if f, ok := sc.Field(k); ok && f.Type == schema.TypeSecret {
				if string(v) != `""` {
					secretsSet = append(secretsSet, k)
				}
				vals[k] = json.RawMessage("null")
			}
		}
	}
	sort.Strings(secretsSet)
	return vals, secretsSet, rev, nil
}

// Save validates and stores new values, then sends them to every connected
// instance. It returns the new revision (unchanged if nothing changed).
// Validation errors are a schema.FieldErrors.
func (s *Service) Save(ctx context.Context, slug, actor string, in map[string]json.RawMessage) (int64, error) {
	return s.save(ctx, slug, actor, "", in, false)
}

// SaveApp is Save for changes the app itself makes; it may change read-only fields.
func (s *Service) SaveApp(ctx context.Context, slug, actor string, in map[string]json.RawMessage) (int64, error) {
	return s.save(ctx, slug, actor, "", in, true)
}

// SaveScope stores overrides for one scope. A null value removes that
// override so the global value applies again.
func (s *Service) SaveScope(ctx context.Context, slug, actor, scope string, in map[string]json.RawMessage, fromApp bool) (int64, error) {
	if !schema.ScopeIDRe.MatchString(scope) {
		return 0, inputErr("scope id must be 1-128 letters, digits or _ . : @ -")
	}
	return s.save(ctx, slug, actor, scope, in, fromApp)
}

func (s *Service) save(ctx context.Context, slug, actor, scope string, in map[string]json.RawMessage, fromApp bool) (int64, error) {
	unlock := s.lock(slug)
	defer unlock()
	sc, err := s.Schema(slug)
	if err != nil {
		return 0, err
	}
	if sc == nil {
		return 0, ErrNoSchema
	}
	if scope != "" && sc.Scope == nil {
		return 0, InputError("this app's schema has no scope, so nothing can be set per scope")
	}
	if !fromApp {
		ro := schema.FieldErrors{}
		for k := range in {
			if f, ok := sc.Field(k); ok && f.Readonly {
				ro[k] = "only the app can change this"
			}
		}
		if len(ro) > 0 {
			return 0, ro
		}
	}
	var vals map[string]json.RawMessage
	if scope == "" {
		vals, err = sc.ValidateValues(in)
	} else {
		vals, err = sc.ValidateOverrides(in)
	}
	if err != nil {
		return 0, err
	}
	edits := make([]store.Edit, 0, len(vals))
	for k, v := range vals {
		f, _ := sc.Field(k)
		edits = append(edits, store.Edit{Scope: scope, Key: k, Value: v, Delete: v == nil, Secret: f.Type == schema.TypeSecret})
	}
	if scope != "" {
		if err := s.Store.UpsertScope(slug, scope, "", actor, false); err != nil {
			return 0, err
		}
	}
	rev, changes, err := s.Store.Apply(ctx, slug, actor, edits, "", nil)
	if err != nil {
		return 0, err
	}
	s.publish(slug, sc, rev, changes, actor)
	if scope != "" {
		s.emit(Event{Type: "scopes", App: slug})
	}
	return rev, nil
}

// SetSchema stores a new schema for an app if it differs from the current one,
// migrates stored values and sends any resulting changes. It returns whether
// the schema changed.
func (s *Service) SetSchema(ctx context.Context, slug, actor string, raw []byte) (bool, error) {
	sc, err := schema.Parse(raw)
	if err != nil {
		return false, err
	}
	if sc.App != "" && sc.App != slug {
		return false, fmt.Errorf("schema: app is %q but this key belongs to %q", sc.App, slug)
	}
	sc.App = slug
	hash := sc.Hash()

	unlock := s.lock(slug)
	defer unlock()
	cur, err := s.Schema(slug)
	if err != nil {
		return false, err
	}
	if cur != nil && cur.Hash() == hash {
		return false, nil
	}
	stored, _, err := s.Store.Values(slug)
	if err != nil {
		return false, err
	}
	ovr, err := s.Store.Overrides(slug)
	if err != nil {
		return false, err
	}
	m := sc.Migrate(stored)
	var edits []store.Edit
	var secretKeys []string
	for k, v := range m.Set {
		f, _ := sc.Field(k)
		edits = append(edits, store.Edit{Key: k, Value: v, Note: m.Notes[k], Secret: f.Type == schema.TypeSecret})
	}
	for _, k := range sc.Keys() {
		if f, _ := sc.Field(k); f.Type == schema.TypeSecret {
			secretKeys = append(secretKeys, k)
		}
	}
	for scope, vals := range ovr {
		for k, old := range vals {
			f, ok := sc.Field(k)
			switch {
			case !ok:
				edits = append(edits, store.Edit{Scope: scope, Key: k, Delete: true, Note: "setting removed from the schema, override dropped"})
			case !f.Scoped:
				edits = append(edits, store.Edit{Scope: scope, Key: k, Delete: true, Note: "setting can no longer be overridden, override dropped"})
			default:
				v, err := f.Check(old)
				if err != nil {
					edits = append(edits, store.Edit{Scope: scope, Key: k, Delete: true, Secret: f.Type == schema.TypeSecret, Note: "override no longer valid (" + err.Error() + "), dropped"})
				} else if !bytes.Equal(v, old) {
					edits = append(edits, store.Edit{Scope: scope, Key: k, Value: v, Secret: f.Type == schema.TypeSecret, Note: "value normalized for new schema"})
				}
			}
		}
	}
	rev, changes, err := s.Store.Apply(ctx, slug, actor, edits, hash, sc.Canonical())
	if err != nil {
		return false, err
	}
	if _, err := s.Store.EncryptStored(slug, secretKeys); err != nil {
		return false, err
	}
	s.mu.Lock()
	s.schemas[slug] = sc
	s.mu.Unlock()
	s.publish(slug, sc, rev, changes, actor)
	s.emit(Event{Type: "schema", App: slug})
	return true, nil
}

// Revert sets a key back to the value it had before a change.
func (s *Service) Revert(ctx context.Context, slug, actor string, changeID int64) (int64, error) {
	c, err := s.Store.ChangeByID(slug, changeID)
	if err != nil {
		return 0, err
	}
	old := c.Old
	if old == nil {
		old = json.RawMessage("null") // the key was new: back to its default (or no override)
	}
	if c.Scope != "" {
		return s.SaveScope(ctx, slug, actor, c.Scope, map[string]json.RawMessage{c.Key: old}, false)
	}
	return s.Save(ctx, slug, actor, map[string]json.RawMessage{c.Key: old})
}

// publish must be called with the app lock held.
func (s *Service) publish(slug string, sc *schema.Schema, rev int64, changes []store.Change, actor string) {
	if len(changes) == 0 {
		return
	}
	items := make([]proto.Item, 0, len(changes))
	uiItems := make([]proto.Item, 0, len(changes))
	for _, c := range changes {
		items = append(items, proto.Item{Scope: c.Scope, Key: c.Key, Value: c.New})
		v := c.New
		if f, ok := sc.Field(c.Key); ok && f.Type == schema.TypeSecret {
			v = json.RawMessage("null")
		}
		uiItems = append(uiItems, proto.Item{Scope: c.Scope, Key: c.Key, Value: v})
	}
	from := rev - 1
	msg := &proto.Message{T: proto.TChanges, Rev: rev, From: &from, Items: items, By: actor}
	s.mu.Lock()
	peers := make([]Peer, 0, len(s.peers[slug]))
	for p := range s.peers[slug] {
		peers = append(peers, p)
	}
	s.mu.Unlock()
	for _, p := range peers {
		p.Send(msg)
	}
	s.emit(Event{Type: "change", App: slug, Data: map[string]any{"rev": rev, "items": uiItems, "by": actor}})
}

// Overrides returns the per-scope overrides of keys that are scoped in the
// current schema. Secrets are in plain text.
func (s *Service) Overrides(slug string) (map[string]map[string]json.RawMessage, error) {
	sc, err := s.Schema(slug)
	if err != nil {
		return nil, err
	}
	ovr, err := s.Store.Overrides(slug)
	if err != nil {
		return nil, err
	}
	out := map[string]map[string]json.RawMessage{}
	if sc == nil || sc.Scope == nil {
		return out, nil
	}
	for scope, vals := range ovr {
		for k, v := range vals {
			if f, ok := sc.Field(k); ok && f.Scoped {
				if out[scope] == nil {
					out[scope] = map[string]json.RawMessage{}
				}
				out[scope][k] = v
			}
		}
	}
	return out, nil
}

// Attach registers a connected instance and queues what it missed since
// lastRev: nothing, a changes batch, or a full snapshot. A ready message
// follows in every case.
func (s *Service) Attach(slug string, p Peer, lastRev int64) error {
	unlock := s.lock(slug)
	defer unlock()
	vals, rev, err := s.Values(slug)
	if err != nil {
		return err
	}
	sc, _ := s.Schema(slug)
	snapshot := func() error {
		ovr, err := s.Overrides(slug)
		if err != nil {
			return err
		}
		p.Send(&proto.Message{T: proto.TSnapshot, Rev: rev, Values: vals, Scoped: ovr})
		return nil
	}
	switch {
	case lastRev == rev:
	case lastRev <= 0 || lastRev > rev:
		if err := snapshot(); err != nil {
			return err
		}
	default:
		changes, ok, err := s.Store.ChangesSince(slug, lastRev)
		if err != nil {
			return err
		}
		if !ok {
			if err := snapshot(); err != nil {
				return err
			}
			break
		}
		// Merge into one batch, last value per scope and key, current schema keys only.
		seen := map[[2]string]int{}
		var items []proto.Item
		for _, c := range changes {
			if c.Scope == "" {
				if _, ok := vals[c.Key]; !ok {
					continue
				}
			} else if sc == nil {
				continue
			} else if f, ok := sc.Field(c.Key); !ok || !f.Scoped {
				continue
			}
			id := [2]string{c.Scope, c.Key}
			if i, ok := seen[id]; ok {
				items[i].Value = c.New
				continue
			}
			seen[id] = len(items)
			items = append(items, proto.Item{Scope: c.Scope, Key: c.Key, Value: c.New})
		}
		from := lastRev
		p.Send(&proto.Message{T: proto.TChanges, Rev: rev, From: &from, Items: items, By: "resync"})
	}
	p.Send(&proto.Message{T: proto.TReady, Rev: rev})
	s.mu.Lock()
	if s.peers[slug] == nil {
		s.peers[slug] = map[Peer]struct{}{}
	}
	s.peers[slug][p] = struct{}{}
	n := len(s.peers[slug])
	s.mu.Unlock()
	s.emit(Event{Type: "presence", App: slug, Data: map[string]any{"instances": n}})
	return nil
}

// Detach removes a disconnected instance.
func (s *Service) Detach(slug string, p Peer) {
	s.mu.Lock()
	_, was := s.peers[slug][p]
	delete(s.peers[slug], p)
	n := len(s.peers[slug])
	s.mu.Unlock()
	if was {
		s.dropPeerRuns(slug, p)
		s.emit(Event{Type: "presence", App: slug, Data: map[string]any{"instances": n}})
	}
}

// Peers lists an app's connected instances.
func (s *Service) Peers(slug string) []PeerInfo {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []PeerInfo{}
	for p := range s.peers[slug] {
		out = append(out, p.Info())
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Instance < out[j].Instance })
	return out
}

// Online returns how many instances of an app are connected.
func (s *Service) Online(slug string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.peers[slug])
}

// Kick disconnects every instance of an app, for example after its key changed.
func (s *Service) Kick(slug, code, reason string) {
	s.mu.Lock()
	peers := make([]Peer, 0, len(s.peers[slug]))
	for p := range s.peers[slug] {
		peers = append(peers, p)
	}
	s.mu.Unlock()
	for _, p := range peers {
		p.Send(&proto.Message{T: proto.TError, Code: code, Message: reason})
		p.Close(4001, reason)
	}
}

// Forget drops cached state for a deleted app.
func (s *Service) Forget(slug string) {
	s.mu.Lock()
	delete(s.schemas, slug)
	s.mu.Unlock()
}

// Subscribe returns a channel of UI events and a cancel function.
func (s *Service) Subscribe() (<-chan Event, func()) {
	ch := make(chan Event, 64)
	s.mu.Lock()
	s.subs[ch] = struct{}{}
	s.mu.Unlock()
	return ch, func() {
		s.mu.Lock()
		if _, ok := s.subs[ch]; ok {
			delete(s.subs, ch)
			close(ch)
		}
		s.mu.Unlock()
	}
}

// Emit sends an event to browser sessions.
func (s *Service) Emit(e Event) { s.emit(e) }

func (s *Service) emit(e Event) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for ch := range s.subs {
		select {
		case ch <- e:
		default: // slow browser tab: drop, it refetches on reconnect
		}
	}
}

// Metric limits.
const (
	MaxPointsPerBatch = 1000
	maxFutureSkew     = 5 * time.Minute
)

// AddMetrics checks and stores metric samples from an app. Samples with no
// time get the current time.
func (s *Service) AddMetrics(slug string, pts []proto.Point) error {
	if len(pts) > MaxPointsPerBatch {
		return fmt.Errorf("at most %d points per batch", MaxPointsPerBatch)
	}
	now := time.Now()
	out := make([]store.Point, 0, len(pts))
	for i, p := range pts {
		if !schema.MetricNameRe.MatchString(p.Name) {
			return fmt.Errorf("point %d: bad metric name %q (letters, digits, _ . : -, up to 64)", i+1, p.Name)
		}
		if math.IsNaN(p.Value) || math.IsInf(p.Value, 0) {
			return fmt.Errorf("point %d: value must be a finite number", i+1)
		}
		ts := p.TS
		if ts == 0 {
			ts = now.UnixMilli()
		}
		if ts > now.Add(maxFutureSkew).UnixMilli() {
			return fmt.Errorf("point %d: time is in the future", i+1)
		}
		out = append(out, store.Point{Name: p.Name, Value: p.Value, TS: ts})
	}
	if err := s.Store.AddMetrics(slug, out); err != nil {
		return err
	}
	s.mu.Lock()
	emit := now.Sub(s.lastMet[slug]) > 2*time.Second
	if emit {
		s.lastMet[slug] = now
	}
	s.mu.Unlock()
	if emit {
		s.emit(Event{Type: "metrics", App: slug})
	}
	return nil
}
