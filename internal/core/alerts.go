package core

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/mantikafasi/ayar/internal/notify"
	"github.com/mantikafasi/ayar/internal/schema"
	"github.com/mantikafasi/ayar/internal/store"
)

// Alert rule kinds and limits.
const (
	AlertMetric  = "metric"
	AlertOffline = "offline"

	DefaultAlertEvery   = 30 * time.Second
	defaultOfflineSecs  = 120
	defaultMetricSecs   = 300
	maxAlertForSecs     = 7 * 24 * 3600
	maxRulesPerApp      = 100
	maxChannelsPerRule  = 20
	maxAlertNameLen     = 100
	minMetricWindowSecs = 60
)

var alertAggs = map[string]bool{"avg": true, "max": true, "min": true, "sum": true, "last": true}
var alertOps = map[string]bool{">": true, ">=": true, "<": true, "<=": true, "==": true}

// alertState is the evaluator's memory: since when each app has had no
// connected instance. It lives beside the Service (keyed by it) so the
// Service struct needs no alert fields.
type alertState struct {
	evalMu sync.Mutex // one evaluation or rule edit at a time

	mu      sync.Mutex
	start   time.Time
	offline map[string]time.Time
	seen    map[string]bool // has had an instance since the server started
}

var alertStates sync.Map // *Service → *alertState

func (s *Service) alerts() *alertState {
	if v, ok := alertStates.Load(s); ok {
		return v.(*alertState)
	}
	v, _ := alertStates.LoadOrStore(s, &alertState{start: time.Now(), offline: map[string]time.Time{}, seen: map[string]bool{}})
	return v.(*alertState)
}

// observe records an app's instance count at a moment.
func (st *alertState) observe(slug string, n int, at time.Time) {
	st.mu.Lock()
	defer st.mu.Unlock()
	if n > 0 {
		delete(st.offline, slug)
		st.seen[slug] = true
		return
	}
	if _, ok := st.offline[slug]; ok {
		return
	}
	if st.seen[slug] {
		st.offline[slug] = at
	} else {
		st.offline[slug] = st.start // never connected since start: count from start
	}
}

func (st *alertState) offlineSince(slug string) (time.Time, bool) {
	st.mu.Lock()
	defer st.mu.Unlock()
	t, ok := st.offline[slug]
	return t, ok
}

// CreateChannel checks and stores a notification channel.
func (s *Service) CreateChannel(name, kind, url string) (*store.Channel, error) {
	name = strings.TrimSpace(name)
	if err := checkChannelName(name); err != nil {
		return nil, err
	}
	if !notify.ValidKind(kind) {
		return nil, InputError("kind must be discord, slack or webhook")
	}
	url = strings.TrimSpace(url)
	if err := notify.CheckURL(url); err != nil {
		return nil, InputError(err.Error())
	}
	return s.Store.CreateChannel(name, kind, url)
}

// UpdateChannel renames a channel or changes its URL.
func (s *Service) UpdateChannel(id int64, name, url *string) (*store.Channel, error) {
	if name != nil {
		n := strings.TrimSpace(*name)
		if err := checkChannelName(n); err != nil {
			return nil, err
		}
		name = &n
	}
	if url != nil {
		u := strings.TrimSpace(*url)
		if err := notify.CheckURL(u); err != nil {
			return nil, InputError(err.Error())
		}
		url = &u
	}
	return s.Store.UpdateChannel(id, name, url)
}

// DeleteChannel removes a channel and takes it off every rule.
func (s *Service) DeleteChannel(id int64) error {
	st := s.alerts()
	st.evalMu.Lock()
	defer st.evalMu.Unlock()
	return s.Store.DeleteChannel(id)
}

// TestChannel sends a test message to a channel.
func (s *Service) TestChannel(ctx context.Context, id int64) error {
	c, err := s.Store.GetChannel(id)
	if err != nil {
		return err
	}
	return notify.Send(ctx, c.Kind, c.URL, notify.Message{
		App: "", Rule: c.Name, State: "test", Text: "[TEST] ayar: test message for channel " + c.Name, At: time.Now(),
	})
}

func checkChannelName(n string) error {
	if n == "" || utf8.RuneCountInString(n) > maxAlertNameLen {
		return inputErr("name must be 1-%d characters", maxAlertNameLen)
	}
	return nil
}

// RuleInput is a rule as sent by the dashboard. Nil fields are left as they
// are (on create: defaults).
type RuleInput struct {
	Name      *string  `json:"name"`
	Kind      *string  `json:"kind"`
	Metric    *string  `json:"metric"`
	Agg       *string  `json:"agg"`
	Op        *string  `json:"op"`
	Threshold *float64 `json:"threshold"`
	ForSecs   *int64   `json:"for_secs"`
	Channels  *[]int64 `json:"channels"`
	Enabled   *bool    `json:"enabled"`
}

func (in RuleInput) apply(r *store.Rule) {
	if in.Name != nil {
		r.Name = strings.TrimSpace(*in.Name)
	}
	if in.Kind != nil {
		r.Kind = *in.Kind
	}
	if in.Metric != nil {
		r.Metric = strings.TrimSpace(*in.Metric)
	}
	if in.Agg != nil {
		r.Agg = *in.Agg
	}
	if in.Op != nil {
		r.Op = *in.Op
	}
	if in.Threshold != nil {
		r.Threshold = *in.Threshold
	}
	if in.ForSecs != nil {
		r.ForSecs = *in.ForSecs
	}
	if in.Channels != nil {
		r.Channels = *in.Channels
	}
	if in.Enabled != nil {
		r.Enabled = *in.Enabled
	}
}

func (s *Service) checkRule(r *store.Rule) error {
	if r.Name == "" || utf8.RuneCountInString(r.Name) > maxAlertNameLen {
		return inputErr("name must be 1-%d characters", maxAlertNameLen)
	}
	switch r.Kind {
	case AlertMetric:
		if !schema.MetricNameRe.MatchString(r.Metric) {
			return InputError("metric must be a metric name (letters, digits, _ . : -, up to 64)")
		}
		if r.Agg == "" {
			r.Agg = "avg"
		}
		if !alertAggs[r.Agg] {
			return InputError("agg must be avg, max, min, sum or last")
		}
		if r.Op == "" {
			r.Op = ">"
		}
		if !alertOps[r.Op] {
			return InputError("op must be >, >=, <, <= or ==")
		}
		if math.IsNaN(r.Threshold) || math.IsInf(r.Threshold, 0) {
			return InputError("threshold must be a finite number")
		}
	case AlertOffline:
		r.Metric, r.Threshold = "", 0
		if r.Agg == "" {
			r.Agg = "avg"
		}
		if r.Op == "" {
			r.Op = ">"
		}
	default:
		return InputError(`kind must be "metric" or "offline"`)
	}
	if r.ForSecs < 0 || r.ForSecs > maxAlertForSecs {
		return inputErr("for_secs must be between 0 and %d (7 days)", maxAlertForSecs)
	}
	seen := map[int64]bool{}
	chs := []int64{}
	for _, id := range r.Channels {
		if seen[id] {
			continue
		}
		seen[id] = true
		if _, err := s.Store.GetChannel(id); err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return inputErr("there is no notification channel %d", id)
			}
			return err
		}
		chs = append(chs, id)
	}
	if len(chs) > maxChannelsPerRule {
		return inputErr("at most %d channels per rule", maxChannelsPerRule)
	}
	r.Channels = chs
	return nil
}

// CreateRule checks and stores a new alert rule for an app.
func (s *Service) CreateRule(slug, actor string, in RuleInput) (*store.Rule, error) {
	if _, err := s.Store.GetApp(slug); err != nil {
		return nil, err
	}
	r := &store.Rule{App: slug, Enabled: true, CreatedBy: actor, Channels: []int64{}}
	in.apply(r)
	if in.ForSecs == nil {
		r.ForSecs = defaultMetricSecs
		if r.Kind == AlertOffline {
			r.ForSecs = defaultOfflineSecs
		}
	}
	if err := s.checkRule(r); err != nil {
		return nil, err
	}
	st := s.alerts()
	st.evalMu.Lock()
	defer st.evalMu.Unlock()
	if n, err := s.Store.CountRules(slug); err != nil {
		return nil, err
	} else if n >= maxRulesPerApp {
		return nil, inputErr("an app can have at most %d alert rules", maxRulesPerApp)
	}
	if err := s.Store.CreateRule(r); err != nil {
		return nil, err
	}
	s.emit(Event{Type: "alerts", App: slug, Data: r})
	return r, nil
}

// UpdateRule changes a rule; any edit resets its state to ok.
func (s *Service) UpdateRule(slug string, id int64, in RuleInput) (*store.Rule, error) {
	st := s.alerts()
	st.evalMu.Lock()
	defer st.evalMu.Unlock()
	r, err := s.Store.GetRule(slug, id)
	if err != nil {
		return nil, err
	}
	in.apply(r)
	if err := s.checkRule(r); err != nil {
		return nil, err
	}
	if err := s.Store.UpdateRule(r); err != nil {
		return nil, err
	}
	s.emit(Event{Type: "alerts", App: slug, Data: r})
	return r, nil
}

// DeleteRule removes a rule and its events.
func (s *Service) DeleteRule(slug string, id int64) error {
	st := s.alerts()
	st.evalMu.Lock()
	defer st.evalMu.Unlock()
	if err := s.Store.DeleteRule(slug, id); err != nil {
		return err
	}
	s.emit(Event{Type: "alerts", App: slug, Data: map[string]any{"id": id, "deleted": true}})
	return nil
}

// RunAlerts evaluates every rule each interval until ctx ends.
func (s *Service) RunAlerts(ctx context.Context, every time.Duration) {
	if every <= 0 {
		every = DefaultAlertEvery
	}
	st := s.alerts()
	if n, err := s.Store.EncryptChannels(); err != nil {
		slog.Warn("could not encrypt channel URLs", "err", err)
	} else if n > 0 {
		slog.Info("encrypted channel URLs that were stored in plain text", "channels", n)
	}
	ch, cancel := s.Subscribe()
	defer cancel()
	go func() { // exact presence times; EvalAlerts also checks on each pass
		for e := range ch {
			if e.Type != "presence" {
				continue
			}
			if m, ok := e.Data.(map[string]any); ok {
				if n, ok := m["instances"].(int); ok {
					st.observe(e.App, n, time.Now())
				}
			}
		}
	}()
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if err := s.EvalAlerts(ctx); err != nil && ctx.Err() == nil {
				slog.Warn("alert evaluation failed", "err", err)
			}
		}
	}
}

type alertTransition struct {
	rule  *store.Rule
	event *store.AlertEvent
	msg   notify.Message
}

// EvalAlerts runs one evaluation of every rule, stores state changes and
// sends their notifications. It returns once the sends are done.
func (s *Service) EvalAlerts(ctx context.Context) error {
	st := s.alerts()
	st.evalMu.Lock()
	trs, err := s.evalRules(st, time.Now())
	st.evalMu.Unlock()
	s.deliver(ctx, trs)
	return err
}

func (s *Service) evalRules(st *alertState, now time.Time) ([]alertTransition, error) {
	rules, err := s.Store.AllRules()
	if err != nil {
		return nil, err
	}
	online := map[string]int{}
	for _, r := range rules {
		if _, ok := online[r.App]; !ok {
			n := s.Online(r.App)
			online[r.App] = n
			st.observe(r.App, n, now)
		}
	}
	var trs []alertTransition
	var firstErr error
	ts := now.Unix()
	for _, r := range rules {
		if !r.Enabled {
			if r.State != store.AlertOK {
				if err := s.Store.SetRuleEval(r.ID, store.AlertOK, ts, nil, r.LastEval); err == nil {
					r.State, r.StateSince, r.LastValue = store.AlertOK, ts, nil
					s.emit(Event{Type: "alerts", App: r.App, Data: r})
				}
			}
			continue
		}
		var value *float64
		firing := false
		switch r.Kind {
		case AlertMetric:
			win := max(r.ForSecs, minMetricWindowSecs)
			v, err := s.Store.AggregateMetric(r.App, r.Metric, r.Agg, now.UnixMilli()-win*1000, now.UnixMilli())
			if err != nil {
				if firstErr == nil {
					firstErr = err
				}
				continue
			}
			value = v
			firing = v != nil && compare(*v, r.Op, r.Threshold)
		case AlertOffline:
			secs := 0.0
			if since, off := st.offlineSince(r.App); off {
				secs = math.Floor(now.Sub(since).Seconds())
				firing = secs >= float64(r.ForSecs)
			}
			value = &secs
		default:
			continue
		}
		state := store.AlertOK
		if firing {
			state = store.AlertFiring
		}
		since := r.StateSince
		changed := state != r.State
		if changed {
			since = ts
		}
		if err := s.Store.SetRuleEval(r.ID, state, since, value, ts); err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		r.State, r.StateSince, r.LastValue, r.LastEval = state, since, value, ts
		if !changed {
			continue
		}
		text := alertText(r, value, online[r.App])
		ev := &store.AlertEvent{RuleID: r.ID, RuleName: r.Name, App: r.App, State: state, Value: value, Message: text, At: ts}
		if err := s.Store.AddAlertEvent(ev); err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		threshold := r.Threshold
		if r.Kind == AlertOffline {
			threshold = float64(r.ForSecs)
		}
		trs = append(trs, alertTransition{rule: r, event: ev, msg: notify.Message{
			App: r.App, Rule: r.Name, State: state, Value: value, Threshold: threshold, Text: text, At: now,
		}})
		s.emit(Event{Type: "alerts", App: r.App, Data: r})
	}
	return trs, firstErr
}

// deliver sends every transition to its rule's channels at once and records
// whether all sends worked.
func (s *Service) deliver(ctx context.Context, trs []alertTransition) {
	if len(trs) == 0 {
		return
	}
	type result struct {
		tr   int
		name string
		err  error
	}
	results := make(chan result, 64)
	var wg sync.WaitGroup
	counts := make([]int, len(trs))
	for i, tr := range trs {
		for _, id := range tr.rule.Channels {
			c, err := s.Store.GetChannel(id)
			if errors.Is(err, store.ErrNotFound) {
				continue // deleted meanwhile
			}
			counts[i]++
			if err != nil {
				wg.Add(1)
				go func() { defer wg.Done(); results <- result{i, strconv.FormatInt(id, 10), err} }()
				continue
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				results <- result{i, c.Name, notify.Send(ctx, c.Kind, c.URL, tr.msg)}
			}()
		}
	}
	go func() { wg.Wait(); close(results) }()
	fails := make([][]string, len(trs))
	for res := range results {
		if res.err != nil {
			fails[res.tr] = append(fails[res.tr], res.name+": "+res.err.Error())
		}
	}
	for i, tr := range trs {
		sent := "ok"
		switch {
		case counts[i] == 0:
			sent = "no channels"
		case len(fails[i]) > 0:
			sent = "failed: " + strings.Join(fails[i], "; ")
			if len(sent) > 1000 {
				sent = sent[:1000]
			}
		}
		if err := s.Store.SetAlertEventSent(tr.event.ID, sent); err == nil {
			s.emit(Event{Type: "alerts", App: tr.rule.App})
		}
	}
}

func compare(v float64, op string, t float64) bool {
	switch op {
	case ">":
		return v > t
	case ">=":
		return v >= t
	case "<":
		return v < t
	case "<=":
		return v <= t
	case "==":
		return v == t
	}
	return false
}

// fmtNum writes a number with at most two decimals and no trailing zeros.
func fmtNum(v float64) string {
	s := strconv.FormatFloat(v, 'f', 2, 64)
	s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
	if s == "-0" {
		s = "0"
	}
	return s
}

// fmtSecs writes a duration the short way: 90s, 5m, 2h, 1h30m.
func fmtSecs(secs int64) string {
	switch {
	case secs == 0:
		return "0s"
	case secs%3600 == 0:
		return fmt.Sprintf("%dh", secs/3600)
	case secs%60 == 0 && secs > 3600:
		return fmt.Sprintf("%dh%dm", secs/3600, secs%3600/60)
	case secs%60 == 0:
		return fmt.Sprintf("%dm", secs/60)
	}
	return fmt.Sprintf("%ds", secs)
}

// alertText is the short plain message sent for a state change.
func alertText(r *store.Rule, value *float64, instances int) string {
	head := "[RESOLVED] "
	if r.State == store.AlertFiring {
		head = "[FIRING] "
	}
	head += r.App + ": " + r.Name + " — "
	if r.Kind == AlertOffline {
		if r.State == store.AlertFiring {
			if r.ForSecs > 0 {
				return head + "no instances connected for " + fmtSecs(r.ForSecs)
			}
			return head + "no instances connected"
		}
		if instances == 1 {
			return head + "back online (1 instance)"
		}
		return head + fmt.Sprintf("back online (%d instances)", instances)
	}
	win := fmtSecs(max(r.ForSecs, minMetricWindowSecs))
	if value == nil {
		return head + "no " + r.Metric + " data over " + win
	}
	cond := r.Agg + " " + r.Metric + " " + fmtNum(*value)
	if r.State == store.AlertFiring {
		return head + cond + " " + r.Op + " " + fmtNum(r.Threshold) + " over " + win
	}
	return head + cond + " (alert when " + r.Op + " " + fmtNum(r.Threshold) + ") over " + win
}
