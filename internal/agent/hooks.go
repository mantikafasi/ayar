package agent

import (
	"sort"
	"sync"
)

// coalescer runs a job at most once at a time. Triggers that arrive while it
// runs are merged into one more run afterwards, with the union of their
// changed keys.
type coalescer struct {
	do func(changed []string, trigger string)

	mu      sync.Mutex
	running bool
	pending bool
	changed map[string]bool
	trigger string
	wg      sync.WaitGroup
}

func newCoalescer(do func(changed []string, trigger string)) *coalescer {
	return &coalescer{do: do, changed: map[string]bool{}}
}

// Trigger asks for a run. It never blocks.
func (c *coalescer) Trigger(changed []string, trigger string) {
	c.mu.Lock()
	for _, k := range changed {
		c.changed[k] = true
	}
	// "start" wins over "change" when both are merged into one run.
	if c.trigger == "" || trigger == "start" {
		c.trigger = trigger
	}
	if c.running {
		c.pending = true
		c.mu.Unlock()
		return
	}
	c.running = true
	ch, tr := c.takeLocked()
	c.wg.Add(1)
	c.mu.Unlock()
	go c.loop(ch, tr)
}

func (c *coalescer) takeLocked() ([]string, string) {
	ch := make([]string, 0, len(c.changed))
	for k := range c.changed {
		ch = append(ch, k)
	}
	sort.Strings(ch)
	tr := c.trigger
	c.changed, c.trigger, c.pending = map[string]bool{}, "", false
	return ch, tr
}

func (c *coalescer) loop(changed []string, trigger string) {
	defer c.wg.Done()
	for {
		c.do(changed, trigger)
		c.mu.Lock()
		if !c.pending {
			c.running = false
			c.mu.Unlock()
			return
		}
		changed, trigger = c.takeLocked()
		c.mu.Unlock()
	}
}

// Wait blocks until no run is in progress or queued.
func (c *coalescer) Wait() { c.wg.Wait() }
