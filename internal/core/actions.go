package core

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/mantikafasi/ayar/internal/schema"
	"github.com/mantikafasi/ayar/internal/store"
	"github.com/mantikafasi/ayar/proto"
)

// ErrNoInstance is returned when an action is pressed while the app is offline.
var ErrNoInstance = errors.New("no instance of this app is connected, so nothing can run the action")

// ErrUnknownAction is returned for an action the schema doesn't have.
var ErrUnknownAction = errors.New("this app has no such action")

const (
	maxActionMessage = 1000
	maxActionOutput  = 16 << 10
)

type pendingRun struct {
	mu      sync.Mutex
	slug    string
	run     *store.Run
	waiting map[Peer]string // peer → instance name
	timer   *time.Timer
	done    bool
}

// RunAction sends an action to the app and returns the run, still running.
// Its outcome arrives as "action" events and is stored.
func (s *Service) RunAction(slug, actor, id, scope string, params map[string]json.RawMessage) (*store.Run, error) {
	sc, err := s.Schema(slug)
	if err != nil {
		return nil, err
	}
	if sc == nil {
		return nil, ErrNoSchema
	}
	a, ok := sc.Action(id)
	if !ok {
		return nil, ErrUnknownAction
	}
	if a.Scoped {
		if !schema.ScopeIDRe.MatchString(scope) {
			return nil, inputErr("pick which %s to run it for", sc.Scope.Label)
		}
	} else {
		scope = ""
	}
	vals, err := a.CheckParams(params)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	var targets []Peer
	for p := range s.peers[slug] {
		targets = append(targets, p)
	}
	s.mu.Unlock()
	if len(targets) == 0 {
		return nil, ErrNoInstance
	}
	if a.Target == "one" {
		// The longest-connected instance: stable while instances come and go.
		best := targets[0]
		for _, p := range targets[1:] {
			if p.Info().ConnectedAt.Before(best.Info().ConnectedAt) {
				best = p
			}
		}
		targets = []Peer{best}
	}
	run := &store.Run{Action: a.ID, Label: a.Label, Scope: scope, Params: vals, Actor: actor, Status: "running", Results: []store.RunResult{}}
	if err := s.Store.CreateRun(slug, run); err != nil {
		return nil, err
	}
	pr := &pendingRun{slug: slug, run: run, waiting: map[Peer]string{}}
	for _, p := range targets {
		pr.waiting[p] = p.Info().Instance
	}
	s.mu.Lock()
	if s.runs == nil {
		s.runs = map[int64]*pendingRun{}
	}
	s.runs[run.ID] = pr
	s.mu.Unlock()
	pr.mu.Lock()
	pr.timer = time.AfterFunc(a.TimeoutDuration(), func() { s.finishRun(pr, "timeout") })
	pr.mu.Unlock()
	started := pr.snapshot() // answers may change pr.run as soon as we send
	msg := &proto.Message{T: proto.TAction, ID: strconv.FormatInt(run.ID, 10), Action: a.ID, Params: vals, Scope: scope, By: actor}
	for _, p := range targets {
		if !p.Send(msg) {
			s.actionResult(slug, p, &proto.Message{ID: msg.ID, OK: new(bool), Message: "the instance disconnected"})
		}
	}
	s.emit(Event{Type: "action", App: slug, Data: started})
	return started, nil
}

// snapshot copies the run so it can be encoded while answers still arrive.
func (pr *pendingRun) snapshot() *store.Run {
	pr.mu.Lock()
	defer pr.mu.Unlock()
	c := *pr.run
	c.Results = append([]store.RunResult{}, pr.run.Results...)
	return &c
}

// ActionResult records an instance's answer to an action.
func (s *Service) ActionResult(slug string, p Peer, m *proto.Message) error {
	return s.actionResult(slug, p, m)
}

func (s *Service) actionResult(slug string, p Peer, m *proto.Message) error {
	id, err := strconv.ParseInt(m.ID, 10, 64)
	if err != nil {
		return fmt.Errorf("action_result: id %q is not one we sent", m.ID)
	}
	s.mu.Lock()
	pr := s.runs[id]
	s.mu.Unlock()
	if pr == nil || pr.slug != slug {
		return nil // late answer to a finished run: ignore
	}
	pr.mu.Lock()
	inst, ok := pr.waiting[p]
	if !ok || pr.done {
		pr.mu.Unlock()
		return nil
	}
	delete(pr.waiting, p)
	r := store.RunResult{Instance: inst, OK: m.OK != nil && *m.OK, Message: clip(m.Message, maxActionMessage), Output: clip(m.Output, maxActionOutput), At: time.Now().Unix()}
	pr.run.Results = append(pr.run.Results, r)
	left := len(pr.waiting)
	pr.mu.Unlock()
	if left == 0 {
		s.finishRun(pr, "")
	} else {
		s.emit(Event{Type: "action", App: slug, Data: pr.snapshot()})
	}
	return nil
}

// dropPeerRuns ends a disconnected instance's part in running actions.
func (s *Service) dropPeerRuns(slug string, p Peer) {
	s.mu.Lock()
	var prs []*pendingRun
	for _, pr := range s.runs {
		if pr.slug == slug {
			prs = append(prs, pr)
		}
	}
	s.mu.Unlock()
	for _, pr := range prs {
		pr.mu.Lock()
		_, ok := pr.waiting[p]
		pr.mu.Unlock()
		if ok {
			s.actionResult(slug, p, &proto.Message{ID: strconv.FormatInt(pr.run.ID, 10), OK: new(bool), Message: "the instance disconnected before answering"})
		}
	}
}

func (s *Service) finishRun(pr *pendingRun, why string) {
	pr.mu.Lock()
	if pr.done {
		pr.mu.Unlock()
		return
	}
	pr.done = true
	if pr.timer != nil {
		pr.timer.Stop()
	}
	r := pr.run
	switch {
	case why == "timeout":
		r.Status = "timeout"
		var names []string
		for _, n := range pr.waiting {
			names = append(names, n)
		}
		r.Message = fmt.Sprintf("no answer from %d instance(s) in time", len(names))
	default:
		r.Status = "ok"
		for _, res := range r.Results {
			if !res.OK {
				r.Status = "error"
			}
		}
		if len(r.Results) == 1 {
			r.Message = r.Results[0].Message
		}
	}
	r.FinishedAt = time.Now().Unix()
	pr.mu.Unlock()
	s.mu.Lock()
	delete(s.runs, r.ID)
	s.mu.Unlock()
	s.Store.FinishRun(r)
	s.emit(Event{Type: "action", App: pr.slug, Data: pr.snapshot()})
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	s = s[:n]
	for !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s + "…"
}
