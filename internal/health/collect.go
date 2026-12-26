package health

import (
	"context"
	"errors"
	"sync"
	"time"
)

// Defaults of a session collector.
const (
	DefaultInterval  = 15 * time.Second
	DefaultTimeout   = 10 * time.Second
	DefaultRetries   = 1
	DefaultMaxFailed = 3
	DefaultReset     = 2 * time.Minute
)

// ErrCircuitOpen is returned without touching the host while the collector is
// paused after repeated failures.
var ErrCircuitOpen = errors.New("health: collection paused after repeated failures")

// ExecFunc runs the collection command on the host.
type ExecFunc func(ctx context.Context, command string) (string, error)

// Collector samples one host: one round trip per interval, a bounded retry on
// failure, and a circuit breaker so an unreachable host is not hammered. It
// owns the ring buffer the snapshot is built from.
type Collector struct {
	Host    string
	Exec    ExecFunc
	Command string
	// Services overrides the critical services in the Linux script.
	Services []string
	Timeout  time.Duration
	Retries  int
	// MaxFailed is how many consecutive failures open the breaker; ResetAfter
	// is how long it stays open.
	MaxFailed  int
	ResetAfter time.Duration
	Ring       *Ring
	// Now is the clock, replaceable in tests.
	Now func() time.Time

	mu        sync.Mutex
	failures  int
	openUntil time.Time
	lastErr   error
	lastStat  string
	lastWhy   string
	// prev is the last raw sample, kept to turn the cumulative interface
	// counters into rates; prevDeep does the same for /proc/diskstats.
	prev     *Sample
	prevDeep *Deep
}

// NewCollector builds a collector with the default policy.
func NewCollector(host string, exec ExecFunc) *Collector {
	return &Collector{
		Host:       host,
		Exec:       exec,
		Command:    CollectCommand,
		Timeout:    DefaultTimeout,
		Retries:    DefaultRetries,
		MaxFailed:  DefaultMaxFailed,
		ResetAfter: DefaultReset,
		Ring:       NewRing(DefaultRetain),
		Now:        time.Now,
	}
}

// Collect runs one sample. Parsed results (including "unsupported" hosts) are
// successes: only a failure to reach or execute counts against the breaker.
func (c *Collector) Collect(ctx context.Context) (Result, error) {
	now := c.now()
	c.mu.Lock()
	if now.Before(c.openUntil) {
		last := c.lastErr
		c.mu.Unlock()
		if last == nil {
			last = ErrCircuitOpen
		}
		return Result{}, errors.Join(ErrCircuitOpen, last)
	}
	c.mu.Unlock()

	attempts := c.Retries + 1
	if attempts < 1 {
		attempts = 1
	}
	var lastErr error
	for i := 0; i < attempts; i++ {
		timeout := c.Timeout
		if timeout <= 0 {
			timeout = DefaultTimeout
		}
		runCtx, cancel := context.WithTimeout(ctx, timeout)
		command := c.Command
		if len(c.Services) > 0 {
			command = CollectCommandFor(c.Services)
		}
		out, err := c.Exec(runCtx, command)
		cancel()
		if err == nil {
			res := Parse(out, c.now())
			c.mu.Lock()
			prev := c.prev
			saved := res.Sample
			c.prev = &saved
			c.failures = 0
			c.lastErr = nil
			c.lastStat = res.Status
			c.lastWhy = res.Reason
			c.mu.Unlock()
			// Rates come from the previous sample; the first one has none and
			// stays unknown rather than reporting 0 B/s.
			res.Sample.RateFrom(prev)
			c.Ring.Add(res.Sample)
			return res, nil
		}
		lastErr = err
		// The caller gave up (tab closed, request cancelled): not the host's
		// fault, so do not count it or retry.
		if ctx.Err() != nil {
			return Result{}, ctx.Err()
		}
	}

	c.mu.Lock()
	c.failures++
	c.lastErr = lastErr
	c.lastStat = StatusError
	if c.lastWhy = ""; lastErr != nil {
		c.lastWhy = lastErr.Error()
	}
	maxFailed := c.MaxFailed
	if maxFailed <= 0 {
		maxFailed = DefaultMaxFailed
	}
	if c.failures >= maxFailed {
		reset := c.ResetAfter
		if reset <= 0 {
			reset = DefaultReset
		}
		c.openUntil = c.now().Add(reset)
	}
	c.mu.Unlock()
	return Result{}, lastErr
}

// Failures reports how many consecutive collections have failed.
func (c *Collector) Failures() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.failures
}

func (c *Collector) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}
