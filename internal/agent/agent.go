package agent

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/mantikafasi/ayar/ayarclient"
)

// Version is set at build time with -ldflags "-X github.com/mantikafasi/ayar/internal/agent.Version=...".
var Version = "dev"

// Agent is one running ayar-agent.
type Agent struct {
	cfg *Loaded
	log *slog.Logger
	cli *ayarclient.Client

	hooks map[string]*coalescer // by hook name

	busyMu sync.Mutex
	busy   map[string]bool // actions running now

	pendMu  sync.Mutex
	pend    map[string]bool // keys changed since watch last looked
	changed chan struct{}   // signals pend has keys (capacity 1)
}

// noteChange is the SDK's OnChange callback: it never blocks.
func (a *Agent) noteChange(_ int64, keys []string) {
	a.pendMu.Lock()
	for _, k := range keys {
		a.pend[k] = true
	}
	a.pendMu.Unlock()
	select {
	case a.changed <- struct{}{}:
	default:
	}
}

// takeChanges returns and clears the pending changed keys, sorted.
func (a *Agent) takeChanges() []string {
	a.pendMu.Lock()
	defer a.pendMu.Unlock()
	keys := make([]string, 0, len(a.pend))
	for k := range a.pend {
		keys = append(keys, k)
	}
	clear(a.pend)
	sort.Strings(keys)
	return keys
}

// Run connects to the dashboard and works until ctx ends. It returns an
// error only for problems that retrying can't fix.
func Run(ctx context.Context, cfg *Loaded, log *slog.Logger) error {
	if log == nil {
		log = slog.Default()
	}
	instance := cfg.Instance
	if instance == "" {
		instance, _ = os.Hostname()
	}
	every := time.Duration(cfg.Metrics.Every)
	cli, err := ayarclient.Connect(ctx, ayarclient.Options{
		URL:          cfg.URL,
		Key:          cfg.APIKey,
		CacheFile:    cfg.CachePath,
		Instance:     instance,
		Logger:       log,
		MetricsEvery: every,
	})
	if err != nil {
		return err
	}
	a := &Agent{cfg: cfg, log: log, cli: cli, hooks: map[string]*coalescer{}, busy: map[string]bool{},
		pend: map[string]bool{}, changed: make(chan struct{}, 1)}
	cli.OnChange(a.noteChange)
	for i := range cfg.Hooks {
		h := &cfg.Hooks[i]
		a.hooks[h.Name] = newCoalescer(func(changed []string, trigger string) { a.runHook(ctx, h, changed, trigger) })
	}
	for i := range cfg.Actions {
		ad := &cfg.Actions[i]
		cli.Handle(ad.ID, func(ctx context.Context, req *ayarclient.ActionRequest) (string, error) {
			return a.runAction(ctx, ad, req)
		})
	}
	log.Info("ayar-agent starting", "version", Version, "instance", instance, "config", cfg.Path, "summary", cfg.Summary())

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	fatal := make(chan error, 1)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		// The schema goes in every hello, so a dashboard that lost it (a
		// restored backup, a new database) gets it back on reconnect.
		cli.StartWithSchema(a.cfg.SchemaDoc())
		a.watch(ctx)
	}()
	go func() {
		defer wg.Done()
		if cfg.Metrics.On() {
			a.metricsLoop(ctx, every)
		}
	}()

	select {
	case <-ctx.Done():
		err = nil
	case err = <-fatal:
	}
	cancel()
	wg.Wait()
	for _, c := range a.hooks {
		c.Wait() // running hooks were killed by the cancelled context
	}
	cli.Close()
	log.Info("ayar-agent stopped")
	return err
}

// watch notices applied revisions and triggers the hooks whose keys changed.
// After the first sync it also runs on_start hooks and hooks whose keys
// changed while the agent was away (compared with the cache).
func (a *Agent) watch(ctx context.Context) {
	prev, cachedRev := a.cli.Values(), a.cli.Rev()
	select {
	case <-ctx.Done():
		return
	case <-a.cli.Ready():
	}
	// The first sync is covered by the cache diff below, so drop what the SDK
	// queued for it.
	a.takeChanges()
	cur := a.cli.Values()
	prevRev := a.cli.Rev()
	// Keys that changed since the cached revision changed while the agent
	// was away, so their hooks run now. Without a cache nothing is known to
	// have changed; only on_start hooks run.
	var changed []string
	if cachedRev > 0 {
		changed = diffKeys(prev, cur)
	}
	a.log.Info("settings in sync", "rev", prevRev, "changed_since_cache", len(changed))
	for i := range a.cfg.Hooks {
		h := &a.cfg.Hooks[i]
		mine := intersect(h.Keys, changed)
		switch {
		case h.OnStart:
			a.hooks[h.Name].Trigger(mine, "start")
		case len(mine) > 0:
			a.hooks[h.Name].Trigger(mine, "change")
		}
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-a.changed:
			changed := a.takeChanges()
			if len(changed) == 0 {
				continue
			}
			a.log.Info("settings changed", "rev", a.cli.Rev(), "keys", strings.Join(changed, ","))
			a.dispatch(changed)
		}
	}
}

// dispatch triggers every hook watching one of the changed keys.
func (a *Agent) dispatch(changed []string) {
	for i := range a.cfg.Hooks {
		h := &a.cfg.Hooks[i]
		if mine := intersect(h.Keys, changed); len(mine) > 0 {
			a.hooks[h.Name].Trigger(mine, "change")
		}
	}
}

func (a *Agent) runHook(ctx context.Context, h *Hook, changed []string, trigger string) {
	if ctx.Err() != nil {
		return
	}
	vals := a.cfg.currentValues(a.cli.Values(), a.log)
	env := a.cfg.HookEnv(h, vals, changed, trigger)
	a.log.Info("running hook", "hook", h.Name, "trigger", trigger, "changed", strings.Join(changed, ","))
	r := RunCommand(ctx, h.Run, h.Dir, env, time.Duration(h.Timeout))
	attrs := []any{"hook", h.Name, "result", r.Summary(), "output", strings.TrimRight(r.OutputText(), "\n")}
	if r.OK() {
		a.log.Info("hook finished", attrs...)
	} else {
		a.log.Error("hook failed", attrs...)
	}
}

func (a *Agent) runAction(ctx context.Context, ad *ActionDef, req *ayarclient.ActionRequest) (string, error) {
	def, ok := a.cfg.parsed.Action(ad.ID)
	if !ok {
		return "", errors.New("unknown action")
	}
	// The server checks inputs too; checking again here means a confused or
	// hostile server still can't pass inputs the local config doesn't allow.
	params, err := def.CheckParams(req.Params)
	if err != nil {
		return "", err
	}
	a.busyMu.Lock()
	if a.busy[ad.ID] {
		a.busyMu.Unlock()
		return "", errors.New("this action is already running")
	}
	a.busy[ad.ID] = true
	a.busyMu.Unlock()
	defer func() {
		a.busyMu.Lock()
		delete(a.busy, ad.ID)
		a.busyMu.Unlock()
	}()

	vals := a.cfg.currentValues(a.cli.Values(), a.log)
	env := a.cfg.ActionEnv(ad, vals, params, req.By)
	a.log.Info("running action", "action", ad.ID, "by", req.By)
	r := RunCommand(ctx, ad.Run, ad.Dir, env, time.Duration(ad.Timeout))
	req.Print(r.OutputText())
	if r.OK() {
		a.log.Info("action finished", "action", ad.ID, "result", r.Summary())
		return r.Summary(), nil
	}
	a.log.Error("action failed", "action", ad.ID, "result", r.Summary())
	return "", errors.New(r.Summary())
}

func (a *Agent) metricsLoop(ctx context.Context, every time.Duration) {
	if !metricsSupported {
		a.log.Warn("host metrics are only available on Linux; set metrics.enabled to false to hide this")
		return
	}
	c := newCollector(procReader{}, a.cfg.Metrics.Mounts)
	report := func() {
		vals, errs := c.Sample(time.Now())
		for _, err := range errs {
			if !c.warned[err.Error()] {
				c.warned[err.Error()] = true
				a.log.Warn("host metric unavailable", "err", err)
			}
		}
		for n, v := range vals {
			a.cli.Gauge(n, v)
		}
	}
	report()
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			report()
		}
	}
}

func diffKeys(a, b map[string]json.RawMessage) []string {
	var out []string
	for k, v := range b {
		if string(a[k]) != string(v) {
			out = append(out, k)
		}
	}
	for k := range a {
		if _, ok := b[k]; !ok {
			out = append(out, k)
		}
	}
	return out
}

func intersect(keys, changed []string) []string {
	set := map[string]bool{}
	for _, k := range changed {
		set[k] = true
	}
	var out []string
	for _, k := range keys {
		if set[k] {
			out = append(out, k)
		}
	}
	return out
}
