package daemon

import (
	"context"
	"errors"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nonex-code/hufu-ssh/internal/appdir"
	"github.com/nonex-code/hufu-ssh/internal/config"
	"github.com/nonex-code/hufu-ssh/internal/pairing"
	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/servconf"
)

// The deny-list covers the audit log and every rotated archive beside it, plus
// the server-side state directories (copilot transcripts, monitor history). A
// sibling that merely starts with the same letters stays allowed.
func TestProtectedPathsCoverAuditArchivesAndServerState(t *testing.T) {
	dir := t.TempDir()
	auditPath := filepath.Join(dir, "audit.log")
	cfg, err := config.Parse([]byte(`{"hosts": {}}`), dir)
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(Options{Config: cfg, VaultPath: filepath.Join(dir, "vault"), AuditPath: auditPath,
		Logger: log.New(io.Discard, "", 0)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Shutdown)

	denied := []string{
		auditPath,
		auditPath + ".20270102T010203.000000000",
		auditPath + ".bak",
	}
	if home, err := appdir.Dir(); err == nil {
		denied = append(denied,
			filepath.Join(home, "ai-sessions", "chat-1.jsonl"),
			filepath.Join(home, "monitor", "web1", "raw-2027-01-02.1.jsonl.gz"),
		)
	}
	for _, p := range denied {
		_, err := s.checkLocalPath(p, nil, false)
		if err == nil {
			t.Fatalf("%s must be protected", p)
		}
		var ce *CodedError
		if !errors.As(err, &ce) || ce.Code != proto.ErrPathDenied {
			t.Fatalf("%s: error = %v, want path_denied", p, err)
		}
	}

	// A server started with --vault /srv/hufu/vault keeps its state beside the
	// vault; those directories are protected too, not just ~/.hufu-ssh.
	if _, err := s.checkLocalPath(filepath.Join(dir, "ai-sessions", "chat-1.jsonl"), nil, false); err == nil {
		t.Fatal("the vault's own data directory must be protected as well (ai-sessions)")
	} else {
		var ce *CodedError
		if !errors.As(err, &ce) || ce.Code != proto.ErrPathDenied {
			t.Fatalf("ai-sessions beside the vault: error = %v, want path_denied", err)
		}
	}
	if _, err := s.checkLocalPath(filepath.Join(dir, "monitor", "web1", "raw.jsonl.gz"), nil, false); err == nil {
		t.Fatal("the vault's own data directory must be protected as well (monitor)")
	}

	allowed := []string{
		filepath.Join(dir, "audit.log2"), // shares the prefix letters only
		filepath.Join(dir, "notes.txt"),
	}
	for _, p := range allowed {
		if _, err := s.checkLocalPath(p, nil, false); err != nil {
			t.Fatalf("%s should stay allowed: %v", p, err)
		}
	}
}

// The server's own state files are off limits to a client: a paired device
// with exec must not be able to read server.key or overwrite server.json (add
// itself a device, turn remote unlock on), nor jobs.json / schedules.json,
// nor the pairing invitations (W8-I1). Upload and download pointing at them
// answer path_denied before anything is dialled or asked.
func TestProtectedPathsCoverTheServersOwnStateFiles(t *testing.T) {
	dir := t.TempDir()
	vaultPath := filepath.Join(dir, "vault")
	doc := `{"hosts": {"prod": {"addr": "10.0.0.1:22", "user": "u", "auth": {"type": "key", "key": "/k"}}}}`
	cfg, err := config.Parse([]byte(doc), dir)
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(Options{
		Config: cfg, VaultPath: vaultPath, AuditPath: filepath.Join(dir, "audit.log"),
		Network: &NetworkOptions{DataDir: dir},
		Logger:  log.New(io.Discard, "", 0),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Shutdown)

	stateFiles := []string{
		servconf.ServerPath(dir),
		servconf.KeyPath(dir),
		servconf.StatePath(dir),
		pairing.PendingPath(dir),
		filepath.Join(dir, jobStoreFileName),
		filepath.Join(dir, scheduleStoreFileName),
	}
	// The files exist, so the refusals below are the deny-list and not a
	// missing-file error.
	for _, f := range stateFiles {
		for _, p := range []string{f, f + ".tmp"} {
			if err := os.WriteFile(p, []byte("{}\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, f := range stateFiles {
		for _, p := range []string{
			f,
			f + ".tmp",
			filepath.Join(dir, "sub", "..", filepath.Base(f)), // same file, written another way
		} {
			_, err := s.checkLocalPath(p, nil, true)
			if err == nil {
				t.Fatalf("%s must be protected (server state)", p)
			}
			var ce *CodedError
			if !errors.As(err, &ce) || ce.Code != proto.ErrPathDenied {
				t.Fatalf("%s: error = %v, want path_denied", p, err)
			}
			if !strings.Contains(err.Error(), "protected") {
				t.Fatalf("%s was refused as %v, want the deny-list (protected)", p, err)
			}
		}
	}
	// A sibling in the same directory is still ordinary user ground.
	if _, err := s.checkLocalPath(filepath.Join(dir, "report.txt"), nil, false); err != nil {
		t.Fatalf("an ordinary file in the data directory must stay allowed: %v", err)
	}

	// upload and download refuse them before anything is dialled or asked.
	ctx := context.Background()
	for _, local := range []string{servconf.ServerPath(dir), servconf.KeyPath(dir)} {
		up := s.handleUpload(ctx, proto.Request{Op: proto.OpUpload, Host: "prod", Local: local, Remote: "/tmp/x"})
		if up.Error == nil || up.Error.Code != proto.ErrPathDenied {
			t.Fatalf("upload from %s = %+v, want path_denied", local, up)
		}
		down := s.handleDownload(ctx, proto.Request{Op: proto.OpDownload, Host: "prod", Local: local, Remote: "/etc/passwd"})
		if down.Error == nil || down.Error.Code != proto.ErrPathDenied {
			t.Fatalf("download to %s = %+v, want path_denied", local, down)
		}
	}
}

// W8-I4: the protected state directories follow the configuration the server
// actually runs with: the copilot transcripts beside the audit trail and the
// monitor directory the config resolves to (HUFU_MONITOR_DIR / monitor.dir),
// not only the hardcoded ~/.hufu-ssh candidates.
func TestProtectedPathsFollowConfiguredMonitorAndCopilotDirs(t *testing.T) {
	dir := t.TempDir()
	monDir := filepath.Join(dir, "custom-monitor")
	t.Setenv("HUFU_MONITOR_DIR", monDir)
	cfg, err := config.Parse([]byte(`{"hosts": {}}`), dir)
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(Options{Config: cfg, VaultPath: filepath.Join(dir, "vault"),
		AuditPath: filepath.Join(dir, "audit.log"), Logger: log.New(io.Discard, "", 0)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Shutdown)

	for _, p := range []string{
		filepath.Join(monDir, "web1", "raw-2027-01-02.1.jsonl.gz"),
		filepath.Join(monDir, "web1", "alerts-2027-01-02.jsonl.gz"),
		filepath.Join(dir, "ai-sessions", "conv-1.json"),
	} {
		if _, err := s.checkLocalPath(p, nil, false); err == nil {
			t.Fatalf("%s must be protected (the configured state directory)", p)
		}
	}
}
