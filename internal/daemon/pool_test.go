package daemon

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"io"
	"log"
	"net"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/nonex-code/hufu-ssh/internal/config"
)

func fakeConn() *conn { return &conn{} }

func TestPoolReusesByHostAndUser(t *testing.T) {
	calls := 0
	p := newConnPool(func(context.Context, *config.Host, bool) (*conn, []string, error) {
		calls++
		return fakeConn(), []string{"bastion"}, nil
	}, func(*config.Host) time.Duration { return -1 }, nil)

	h := &config.Host{Alias: "web", User: "deploy"}
	c1, path1, e1, err := p.acquire(context.Background(), h, false)
	if err != nil {
		t.Fatal(err)
	}
	c2, path2, e2, err := p.acquire(context.Background(), h, false)
	if err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("dial count = %d, want 1 (the second call must reuse)", calls)
	}
	if c1 != c2 || e1 != e2 {
		t.Fatal("the pooled connection was not reused")
	}
	if len(path1) != 1 || path1[0] != "bastion" || len(path2) != 1 {
		t.Fatalf("jump path was not preserved: %v / %v", path1, path2)
	}
	p.release(e1)

	other := &config.Host{Alias: "web", User: "root"}
	if _, _, _, err := p.acquire(context.Background(), other, false); err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatalf("a different user must get its own connection, dials = %d", calls)
	}
}

func TestPoolRedialsBrokenEntry(t *testing.T) {
	calls := 0
	p := newConnPool(func(context.Context, *config.Host, bool) (*conn, []string, error) {
		calls++
		return fakeConn(), nil, nil
	}, func(*config.Host) time.Duration { return -1 }, nil)

	h := &config.Host{Alias: "web", User: "deploy"}
	_, _, e, err := p.acquire(context.Background(), h, false)
	if err != nil {
		t.Fatal(err)
	}
	e.broken.Store(true)
	if _, _, _, err := p.acquire(context.Background(), h, false); err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatalf("broken entry was reused: dials = %d", calls)
	}
}

func TestPoolDropAndCloseAll(t *testing.T) {
	p := newConnPool(func(context.Context, *config.Host, bool) (*conn, []string, error) {
		return fakeConn(), nil, nil
	}, func(*config.Host) time.Duration { return -1 }, nil)
	h := &config.Host{Alias: "web", User: "deploy"}
	_, _, e, _ := p.acquire(context.Background(), h, false)
	if p.len() != 1 {
		t.Fatalf("pool len = %d", p.len())
	}
	p.drop(e)
	if p.len() != 0 {
		t.Fatalf("drop left the entry")
	}
	_, _, _, _ = p.acquire(context.Background(), h, false)
	p.closeAll()
	if p.len() != 0 {
		t.Fatalf("closeAll left entries")
	}
}

func TestAcquireSlotQueuesAndHonoursContext(t *testing.T) {
	s := &Server{sem: make(chan struct{}, 1), closed: make(chan struct{})}
	release, err := s.acquireSlot(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := s.acquireSlot(ctx); err == nil {
		t.Fatal("a full slot must make the second caller wait")
	}
	if elapsed := time.Since(start); elapsed < 40*time.Millisecond {
		t.Fatalf("returned before the context expired: %s", elapsed)
	}

	release()
	release2, err := s.acquireSlot(context.Background())
	if err != nil {
		t.Fatalf("the released slot was not reusable: %v", err)
	}
	release2()
}

func TestAcquireSlotStopsOnShutdown(t *testing.T) {
	s := &Server{sem: make(chan struct{}, 1), closed: make(chan struct{})}
	release, _ := s.acquireSlot(context.Background())
	defer release()
	close(s.closed)
	if _, err := s.acquireSlot(context.Background()); err == nil {
		t.Fatal("a shutting-down daemon must not queue new work")
	}
}

// startBareSSH runs a minimal server that accepts the transport and ignores
// everything else. It is enough to exercise pooling and keepalive.
func startBareSSH(t *testing.T) (string, func()) {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &ssh.ServerConfig{NoClientAuth: true}
	cfg.AddHostKey(signer)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var conns []net.Conn
	closeAll := func() {
		_ = ln.Close()
		mu.Lock()
		live := append([]net.Conn(nil), conns...)
		conns = nil
		mu.Unlock()
		for _, c := range live {
			_ = c.Close()
		}
	}
	t.Cleanup(closeAll)
	go func() {
		for {
			nc, err := ln.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			conns = append(conns, nc)
			mu.Unlock()
			go func() {
				sc, chans, reqs, err := ssh.NewServerConn(nc, cfg)
				if err != nil {
					return
				}
				defer sc.Close()
				go ssh.DiscardRequests(reqs)
				for ch := range chans {
					_ = ch.Reject(ssh.UnknownChannelType, "test")
				}
			}()
		}
	}()
	return ln.Addr().String(), closeAll
}

func TestKeepAliveMarksADeadEntryBroken(t *testing.T) {
	addr, closeServer := startBareSSH(t)
	cfg := &config.Config{Defaults: config.Defaults{}}
	s := &Server{cfg: cfg, log: log.New(io.Discard, "", 0)}
	p := newConnPool(s.dialChain, func(*config.Host) time.Duration { return 50 * time.Millisecond }, s.log)

	h := &config.Host{
		Alias:   "keep",
		Addr:    addr,
		User:    "tester",
		HostKey: config.HostKeyInsecure,
		Auth:    config.Auth{Type: "password", Password: "irrelevant"},
	}
	_, _, e, err := p.acquire(context.Background(), h, false)
	if err != nil {
		t.Fatal(err)
	}
	// The server closes every transport when the listener closes; wait long
	// enough for at least one keepalive probe to notice.
	closeServer()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && !e.broken.Load() {
		time.Sleep(20 * time.Millisecond)
	}
	if !e.broken.Load() {
		t.Fatal("keepalive did not mark the dead connection")
	}
}

func TestHostDialGateQueues(t *testing.T) {
	s := &Server{
		cfg:          &config.Config{Defaults: config.Defaults{MaxConcurrentPerHost: 1}},
		closed:       make(chan struct{}),
		hostDialSems: map[string]chan struct{}{},
	}
	release, err := s.acquireHostDial(context.Background(), "web")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := s.acquireHostDial(ctx, "web"); err == nil {
		t.Fatal("the per-host gate did not queue the second handshake")
	}
	// A different host has its own budget.
	other, err := s.acquireHostDial(context.Background(), "db")
	if err != nil {
		t.Fatalf("another host was blocked: %v", err)
	}
	other()
	release()
	again, err := s.acquireHostDial(context.Background(), "web")
	if err != nil {
		t.Fatalf("released budget was not reusable: %v", err)
	}
	again()
}

func TestCloseAllDefersAnInUseConnection(t *testing.T) {
	p := newConnPool(func(context.Context, *config.Host, bool) (*conn, []string, error) {
		return fakeConn(), nil, nil
	}, func(*config.Host) time.Duration { return -1 }, nil)
	h := &config.Host{Alias: "web", User: "deploy"}
	_, _, e, err := p.acquire(context.Background(), h, false)
	if err != nil {
		t.Fatal(err)
	}
	p.closeAll()
	if p.len() != 0 {
		t.Fatal("closeAll kept the entry in the map")
	}
	select {
	case <-e.done:
		t.Fatal("an in-use connection was closed under a running command")
	default:
	}
	p.release(e)
	select {
	case <-e.done:
	case <-time.After(time.Second):
		t.Fatal("the stale connection was not closed after release")
	}
}
