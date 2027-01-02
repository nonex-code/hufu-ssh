package daemon

import (
	"errors"
	"io"
	"log"
	"path/filepath"
	"testing"

	"github.com/nonex-code/hufu-ssh/internal/appdir"
	"github.com/nonex-code/hufu-ssh/internal/config"
	"github.com/nonex-code/hufu-ssh/internal/proto"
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
