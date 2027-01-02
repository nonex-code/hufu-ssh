package daemon

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/config"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

func tempTestServer(t *testing.T, hosts string) *Server {
	t.Helper()
	dir := t.TempDir()
	cfg, err := config.Parse([]byte(hosts), dir)
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(Options{Config: cfg, VaultPath: dir + "/vault", AuditPath: dir + "/audit.log"})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// tempSpec is what the window sends for "deploy@10.0.0.5": only what the human
// typed, everything else left to the daemon's defaults.
func tempSpec(addr string) *config.Host {
	return &config.Host{
		User: "deploy",
		Addr: addr,
		Auth: config.Auth{Type: "key", Key: "/tmp/id_ed25519"},
	}
}

func TestRegisterTempHostPreparesAndStaysOutOfTheCatalogue(t *testing.T) {
	s := tempTestServer(t, `{"hosts": {"prod": {"addr": "10.0.0.1:22", "user": "u", "auth": {"type": "key", "key": "/k"}}}}`)

	alias, err := s.RegisterTempHost("deploy@10.0.0.5:22", tempSpec("10.0.0.5"))
	if err != nil {
		t.Fatal(err)
	}
	if alias != "deploy@10.0.0.5:22" {
		t.Fatalf("alias = %q", alias)
	}

	// The record is prepared like a saved host: port filled in, host_key
	// defaulted, alias set to the name everything else uses.
	h, err := s.hostFor(alias)
	if err != nil {
		t.Fatal(err)
	}
	if h.Addr != "10.0.0.5:22" || h.HostKey != config.HostKeyTOFU || h.Alias != alias {
		t.Fatalf("prepared host = %+v", h)
	}

	// It never enters the catalogue, so nothing can save it by accident.
	if _, ok := s.config().Hosts[alias]; ok {
		t.Fatal("a temporary host must not appear in the catalogue")
	}
	if len(s.config().Hosts) != 1 {
		t.Fatalf("catalogue grew: %v", s.config().Aliases())
	}

	// A second temporary connection to the same address gets its own name
	// instead of overwriting the first.
	second, err := s.RegisterTempHost("deploy@10.0.0.5:22", tempSpec("10.0.0.5"))
	if err != nil {
		t.Fatal(err)
	}
	if second == alias || !strings.HasPrefix(second, alias) {
		t.Fatalf("second alias = %q, first = %q", second, alias)
	}

	// A name the catalogue already uses is not handed out either.
	taken, err := s.RegisterTempHost("prod", tempSpec("10.0.0.7"))
	if err != nil {
		t.Fatal(err)
	}
	if taken == "prod" {
		t.Fatal("a temporary host took a catalogue alias")
	}
	if h, err := s.config().Host("prod"); err != nil || h.Addr != "10.0.0.1:22" {
		t.Fatalf("the saved host was disturbed: %+v %v", h, err)
	}

	// Forgetting makes the alias unknown again, like a deleted saved host.
	s.ForgetTempHost(alias)
	if _, err := s.hostFor(alias); err == nil {
		t.Fatal("a forgotten temporary host still resolves")
	}
}

func TestTempHostKeyPinLivesInMemory(t *testing.T) {
	s := tempTestServer(t, `{"hosts": {}}`)
	alias, err := s.RegisterTempHost("deploy@10.0.0.5:22", tempSpec("10.0.0.5"))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.TrustTempHostKey(alias, "SHA256:abc"); err != nil {
		t.Fatal(err)
	}
	h, err := s.hostFor(alias)
	if err != nil {
		t.Fatal(err)
	}
	if h.HostKey != "SHA256:abc" {
		t.Fatalf("pinned host_key = %q", h.HostKey)
	}
	if len(s.config().Hosts) != 0 {
		t.Fatalf("pinning a temporary key wrote to the catalogue: %v", s.config().Aliases())
	}
	if err := s.TrustTempHostKey("nope", "SHA256:abc"); err == nil {
		t.Fatal("pinning an unknown alias must fail")
	}
}

func TestHostsListMarksTemporary(t *testing.T) {
	s := tempTestServer(t, `{"hosts": {"prod": {"addr": "10.0.0.1:22", "user": "u", "auth": {"type": "key", "key": "/k"}}}}`)
	alias, err := s.RegisterTempHost("deploy@10.0.0.5:22", tempSpec("10.0.0.5"))
	if err != nil {
		t.Fatal(err)
	}

	resp := s.handleHosts(context.Background(), proto.Request{})
	if !resp.OK {
		t.Fatal("hosts list failed")
	}
	seen := map[string]bool{}
	for _, h := range resp.Hosts {
		seen[h.Alias] = h.Temporary
	}
	if temp, ok := seen[alias]; !ok || !temp {
		t.Fatalf("temporary host missing or unmarked: %v", resp.Hosts)
	}
	if temp, ok := seen["prod"]; !ok || temp {
		t.Fatalf("saved host marked temporary: %v", resp.Hosts)
	}
}

// TestWireOpsResolveTemporaryHost is the point of the design: the AI's tools go
// through the socket protocol, so a temporary connection has to be reachable
// there too. The dial itself fails (nothing listens on 127.0.0.1:1); what
// matters is that the alias resolves at all.
func TestWireOpsResolveTemporaryHost(t *testing.T) {
	s := tempTestServer(t, `{"hosts": {}}`)
	alias, err := s.RegisterTempHost("deploy@127.0.0.1:1", tempSpec("127.0.0.1:1"))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	for _, req := range []proto.Request{
		{Op: proto.OpExec, Host: alias, Command: []string{"true"}, Source: proto.SourceAI},
		{Op: proto.OpUpload, Host: alias, Local: "/tmp/x", Remote: "/tmp/x", Source: proto.SourceAI},
		{Op: proto.OpDownload, Host: alias, Local: "/tmp/x", Remote: "/tmp/x", Source: proto.SourceAI},
		{Op: proto.OpPing, Host: alias, Source: proto.SourceAI},
		{Op: proto.OpHealth, Host: alias, Source: proto.SourceAI},
		{Op: proto.OpSample, Host: alias, Source: proto.SourceAI},
	} {
		resp := s.dispatch(ctx, req)
		if resp.Error != nil && resp.Error.Code == proto.ErrUnknownHost {
			t.Errorf("%s: the temporary alias did not resolve: %s", req.Op, resp.Error.Message)
		}
		// A dial against a closed port fails; health answers OK with a
		// no-session snapshot because the sampler question was answered, not
		// the dial. Either way the alias resolved, which is what this checks.
		if resp.OK && req.Op != proto.OpHealth {
			t.Errorf("%s: expected the dial to fail against a closed port", req.Op)
		}
		if !resp.OK && resp.Error == nil {
			t.Errorf("%s: no error payload", req.Op)
		}
	}
}
