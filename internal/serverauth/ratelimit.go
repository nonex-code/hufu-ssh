package serverauth

import (
	"hash/fnv"
	"sync"
	"time"
)

// The pairing throttle (design round #129/#121): a client that gets the
// one-time secret wrong is throttled per address. Five attempts a minute is
// the limit, the table holds at most MaxLimiterKeys addresses, an entry is
// forgotten after the window, and no single lock guards the whole table.
const (
	DefaultPairLimit  = 5
	DefaultPairWindow = time.Minute
	limiterShards     = 64
	MaxLimiterKeys    = 1024
	limiterShardCap   = MaxLimiterKeys / limiterShards
)

// Limiter is a per-key sliding-window limiter: Allow records one attempt and
// reports whether it fit. The table is split into shards so one busy address
// never blocks another; there is no global lock.
type Limiter struct {
	limit  int
	window time.Duration
	now    func() time.Time
	shards [limiterShards]limiterShard
}

type limiterShard struct {
	mu   sync.Mutex
	keys map[string][]time.Time
}

// NewLimiter is the pairing throttle with the default limit and window.
func NewLimiter() *Limiter {
	return NewLimiterAt(DefaultPairLimit, DefaultPairWindow, time.Now)
}

// NewLimiterAt builds a limiter with the limit, window and clock handed in.
// A non-positive limit falls back to DefaultPairLimit, a non-positive window
// to DefaultPairWindow, a nil clock to time.Now.
func NewLimiterAt(limit int, window time.Duration, now func() time.Time) *Limiter {
	if limit <= 0 {
		limit = DefaultPairLimit
	}
	if window <= 0 {
		window = DefaultPairWindow
	}
	if now == nil {
		now = time.Now
	}
	return &Limiter{limit: limit, window: window, now: now}
}

func (l *Limiter) shardFor(key string) *limiterShard {
	h := fnv.New32a()
	_, _ = h.Write([]byte(key))
	return &l.shards[h.Sum32()%limiterShards]
}

// Allow records one attempt for key and reports whether it is within the
// limit. A refused attempt is still recorded: hammering the same address does
// not reset its window.
func (l *Limiter) Allow(key string) bool {
	now := l.now()
	cut := now.Add(-l.window)
	sh := l.shardFor(key)
	sh.mu.Lock()
	defer sh.mu.Unlock()
	if sh.keys == nil {
		sh.keys = map[string][]time.Time{}
	}
	events := recent(sh.keys[key], cut)
	if _, tracked := sh.keys[key]; !tracked && len(sh.keys) >= limiterShardCap {
		sh.evictLocked(cut)
	}
	if len(events) >= l.limit {
		sh.keys[key] = events
		return false
	}
	sh.keys[key] = append(events, now)
	return true
}

// RetryAfter reports how long key has to wait before its next attempt fits.
// Zero means an attempt right now is allowed. It never records an attempt.
func (l *Limiter) RetryAfter(key string) time.Duration {
	now := l.now()
	cut := now.Add(-l.window)
	sh := l.shardFor(key)
	sh.mu.Lock()
	defer sh.mu.Unlock()
	events := recent(sh.keys[key], cut)
	if len(events) < l.limit {
		return 0
	}
	wait := events[0].Add(l.window).Sub(now)
	if wait < 0 {
		return 0
	}
	return wait
}

// Keys reports how many addresses the limiter still tracks (doctor and
// tests). It sums the shards one lock at a time, so the number is exact only
// while nothing else is running.
func (l *Limiter) Keys() int {
	n := 0
	for i := range l.shards {
		sh := &l.shards[i]
		sh.mu.Lock()
		n += len(sh.keys)
		sh.mu.Unlock()
	}
	return n
}

// recent drops the events that fell out of the window. It returns a new slice
// (never the caller's backing array) so a concurrent reader cannot be
// surprised.
func recent(events []time.Time, cut time.Time) []time.Time {
	var out []time.Time
	for _, t := range events {
		if t.After(cut) {
			out = append(out, t)
		}
	}
	return out
}

// evictLocked makes room in a full shard: first the keys whose events all fell
// out of the window, then — if it is still full — the key with the oldest last
// event. The caller holds the shard lock.
func (s *limiterShard) evictLocked(cut time.Time) {
	for k, events := range s.keys {
		if len(recent(events, cut)) == 0 {
			delete(s.keys, k)
		}
	}
	if len(s.keys) < limiterShardCap {
		return
	}
	oldestKey, oldest := "", time.Time{}
	for k, events := range s.keys {
		if len(events) == 0 {
			delete(s.keys, k)
			continue
		}
		last := events[len(events)-1]
		if oldestKey == "" || last.Before(oldest) {
			oldestKey, oldest = k, last
		}
	}
	if oldestKey != "" {
		delete(s.keys, oldestKey)
	}
}
