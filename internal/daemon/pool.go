package daemon

import (
	"context"
	"fmt"
	"log"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/nonex-code/hufu-ssh/internal/config"
)

// conn is one authenticated client, plus every intermediate jump client that
// keeps its transport alive. Closing it closes the whole chain.
type conn struct {
	*ssh.Client
	closers []*ssh.Client
	once    sync.Once
}

// Close tears down the final client and every jump in the chain.
func (c *conn) Close() error {
	if c == nil {
		return nil
	}
	var err error
	c.once.Do(func() {
		if c.Client != nil {
			err = c.Client.Close()
		}
		for _, cl := range c.closers {
			if cl != nil && cl != c.Client {
				_ = cl.Close()
			}
		}
	})
	return err
}

// poolKey follows the contract: one connection per host alias and user.
type poolKey struct {
	alias string
	user  string
}

type poolEntry struct {
	key       poolKey
	conn      *conn
	path      []string
	keepAlive time.Duration
	broken    atomic.Bool
	stale     atomic.Bool
	inUse     atomic.Int32
	lastUsed  atomic.Int64
	done      chan struct{}
	closeOne  sync.Once
}

func (e *poolEntry) close() {
	e.closeOne.Do(func() {
		close(e.done)
		_ = e.conn.Close()
	})
}

// connPool is a deliberately small map of live clients. It does not evict by
// idle time: an SSH connection is cheap to keep and expensive to rebuild, and
// the daemon itself is locked after an idle period. Broken entries are dropped
// by keepalive or by the caller's retry path.
type connPool struct {
	mu        sync.Mutex
	entries   map[poolKey]*poolEntry
	dial      func(context.Context, *config.Host, bool) (*conn, []string, error)
	keepAlive func(*config.Host) time.Duration
	log       *log.Logger

	dials atomic.Int64
}

func newConnPool(
	dial func(context.Context, *config.Host, bool) (*conn, []string, error),
	keepAlive func(*config.Host) time.Duration,
	lg *log.Logger,
) *connPool {
	return &connPool{
		entries:   map[poolKey]*poolEntry{},
		dial:      dial,
		keepAlive: keepAlive,
		log:       lg,
	}
}

// acquire returns a live connection and the jump path used the first time it
// was dialled. A cached client is safe for concurrent sessions.
func (p *connPool) acquire(ctx context.Context, h *config.Host, human bool) (*conn, []string, *poolEntry, error) {
	key := poolKey{alias: h.Alias, user: h.User}

	p.mu.Lock()
	if e := p.entries[key]; e != nil && !e.broken.Load() && !e.stale.Load() {
		e.lastUsed.Store(time.Now().UnixNano())
		e.inUse.Add(1)
		p.mu.Unlock()
		return e.conn, e.path, e, nil
	}
	p.mu.Unlock()

	p.dials.Add(1)
	c, path, err := p.dial(ctx, h, human)
	if err != nil {
		return nil, nil, nil, err
	}

	e := &poolEntry{
		key:       key,
		conn:      c,
		path:      append([]string(nil), path...),
		keepAlive: p.keepAlive(h),
		done:      make(chan struct{}),
	}
	e.lastUsed.Store(time.Now().UnixNano())

	p.mu.Lock()
	if old := p.entries[key]; old != nil && !old.broken.Load() && !old.stale.Load() {
		// Another request won the race. Keep the established connection and
		// throw away the duplicate we just made.
		e.lastUsed.Store(time.Now().UnixNano())
		old.lastUsed.Store(time.Now().UnixNano())
		old.inUse.Add(1)
		p.mu.Unlock()
		_ = c.Close()
		return old.conn, old.path, old, nil
	}
	old := p.entries[key]
	p.entries[key] = e
	e.inUse.Add(1)
	p.mu.Unlock()
	if old != nil {
		p.retire(old)
	}

	p.startKeepAlive(e)
	return e.conn, e.path, e, nil
}

func (p *connPool) release(e *poolEntry) {
	if e == nil {
		return
	}
	e.lastUsed.Store(time.Now().UnixNano())
	if e.inUse.Add(-1) == 0 && e.stale.Load() {
		e.close()
	}
}

// retire takes an entry out of the map without interrupting requests that are
// still using it. The last release closes it.
func (p *connPool) retire(e *poolEntry) {
	if e == nil {
		return
	}
	e.stale.Store(true)
	p.mu.Lock()
	if p.entries[e.key] == e {
		delete(p.entries, e.key)
	}
	p.mu.Unlock()
	if e.inUse.Load() == 0 {
		e.close()
	}
}

// drop removes e if it is still the current entry and closes its chain.
func (p *connPool) drop(e *poolEntry) {
	if e == nil {
		return
	}
	e.broken.Store(true)
	e.stale.Store(true)
	p.mu.Lock()
	if p.entries[e.key] == e {
		delete(p.entries, e.key)
	}
	p.mu.Unlock()
	// A drop means the transport is already unusable, so closing it also
	// unblocks any other session sharing it.
	e.close()
}

// closeAll retires every connection: a saved host may point at a different
// address or use another key. In-flight requests keep their client until they
// release it, so saving the catalogue does not kill a running command.
func (p *connPool) closeAll() {
	p.mu.Lock()
	entries := make([]*poolEntry, 0, len(p.entries))
	for _, e := range p.entries {
		e.stale.Store(true)
		entries = append(entries, e)
	}
	p.entries = map[poolKey]*poolEntry{}
	p.mu.Unlock()
	for _, e := range entries {
		if e.inUse.Load() == 0 {
			e.close()
		}
	}
}

func (p *connPool) len() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.entries)
}

// startKeepAlive probes the transport every interval. A failed probe marks the
// entry broken so the next request dials again instead of reusing a socket the
// network already dropped.
func (p *connPool) startKeepAlive(e *poolEntry) {
	d := e.keepAlive
	if d <= 0 {
		return
	}
	go func() {
		t := time.NewTicker(d)
		defer t.Stop()
		for {
			select {
			case <-e.done:
				return
			case <-t.C:
				if _, _, err := e.conn.SendRequest("keepalive@openssh.com", true, nil); err != nil {
					e.broken.Store(true)
					if p.log != nil {
						p.log.Printf("keepalive failed for %s: %v; the next request will reconnect", e.key.alias, err)
					}
					return
				}
			}
		}
	}()
}

// String is handy in tests and logs.
func (k poolKey) String() string { return fmt.Sprintf("%s@%s", k.user, k.alias) }
