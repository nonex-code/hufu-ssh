package gui

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/config"
	"github.com/nonex-code/hufu-ssh/internal/ipc"
)

// testEndpointSeq keeps names unique within one process; the random suffix
// keeps them unique across runs, because a named pipe from a previous test
// binary can linger on Windows and make its name unavailable briefly.
var testEndpointSeq atomic.Uint64

func testEndpoint(t *testing.T) ipc.Endpoint {
	t.Helper()
	if runtime.GOOS == "windows" {
		var b [6]byte
		_, _ = rand.Read(b[:])
		name := fmt.Sprintf("hufu-ssh-guitest-%d-%d-%s",
			os.Getpid(), testEndpointSeq.Add(1), hex.EncodeToString(b[:]))
		return ipc.FromAddr(`\\.\pipe\` + name)
	}
	return ipc.FromAddr(filepath.Join(t.TempDir(), "agent.sock"))
}

// listenTestEndpoint creates a fresh endpoint and listens. Named pipe creation
// can fail transiently on Windows when a previous name is still being torn
// down, so a bounded retry with a new name keeps the suite stable.
func listenTestEndpoint(t *testing.T) (ipc.Endpoint, net.Listener) {
	t.Helper()
	var lastErr error
	for attempt := 0; attempt < 5; attempt++ {
		ep := testEndpoint(t)
		ln, err := ep.Listen()
		if err == nil {
			t.Cleanup(func() { _ = ln.Close() })
			return ep, ln
		}
		lastErr = err
		if runtime.GOOS != "windows" {
			break
		}
		time.Sleep(time.Duration(attempt+1) * 10 * time.Millisecond)
	}
	t.Fatalf("listen: %v", lastErr)
	return ipc.Endpoint{}, nil
}

// TestLocalConnIsAMuxClient: this machine's server is reached over the local
// IPC endpoint with the same mux protocol a paired server speaks — the hello
// carries the device and its capabilities, and the catalogue snapshot
// (config_get) and the host list arrive on the same connection.
func TestLocalConnIsAMuxClient(t *testing.T) {
	dir := t.TempDir()
	ep := testEndpoint(t)
	agentSrv := openTestAgent(t, dir, ep)
	if err := agentSrv.UpdateConfig(func(cfg *config.Config) error {
		cfg.Hosts["web"] = &config.Host{
			Addr: "10.0.0.5:22", User: "deploy",
			Auth: config.Auth{Type: "key", Key: "/k"},
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	a := readyApp()
	rc := attachTestServer(t, a, ep)
	if rc.kind != "local" {
		t.Fatalf("kind = %q, want local", rc.kind)
	}
	if got := rc.State(); got != ConnConnected {
		t.Fatalf("state = %d, want ConnConnected", got)
	}
	if caps := rc.Caps(); len(caps) != 7 {
		t.Fatalf("hello caps = %v, want the local connection's seven capabilities", caps)
	}
	if rc.Version() == "" {
		t.Fatal("the hello carried no server version")
	}
	cfg := a.config()
	if cfg == nil || cfg.Hosts["web"] == nil {
		t.Fatalf("catalogue snapshot = %+v, want the seeded host", cfg)
	}
	if got := a.snapshot().hosts; len(got) != 1 || got[0].Alias != "web" {
		t.Fatalf("hosts = %+v, want the seeded host from the hosts op", got)
	}
	if rc.ConfigRev() == 0 {
		t.Fatal("the snapshot carries no revision: an edit could not send if_rev")
	}
}

// TestLocalConnToNothingIsOffline: a local endpoint nobody listens on is the
// offline state with the dial's own words — and with the autostart disabled
// (HUFU_NO_AUTOSTART), nothing is spawned.
func TestLocalConnToNothingIsOffline(t *testing.T) {
	t.Setenv("HUFU_NO_AUTOSTART", "1")
	a := readyApp()
	a.opts.Endpoint = testEndpoint(t)
	rc := a.localClient()
	if err := rc.Connect(context.Background(), a); err == nil {
		t.Fatal("dialing an endpoint with no listener must fail")
	}
	if got := rc.State(); got != ConnOffline {
		t.Fatalf("state = %d, want ConnOffline", got)
	}
	if rc.Reason() == "" {
		t.Fatal("the offline state carries no reason")
	}
}

func TestAuditLoopIgnoresMissingFile(t *testing.T) {
	a := readyApp(demoHosts...)
	a.auditPath = filepath.Join(t.TempDir(), "nope.log")
	if got := readAudit(a.auditPath, 10); got != nil {
		t.Fatalf("got %+v", got)
	}
	_ = os.Remove(a.auditPath)
}
