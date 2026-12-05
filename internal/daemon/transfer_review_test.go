package daemon_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/daemon"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// A retried transfer must not re-ask a human: one approval covers every attempt
// of the same upload, otherwise approval=always would pop up to six dialogs.
func TestTransferRetryAsksForApprovalOnce(t *testing.T) {
	h := newHarnessCfg(t, harnessCfg{approval: "always"})
	ui := attachUI(t, h.ep)

	src := filepath.Join(h.workDir, "blocked.bin")
	if err := os.WriteFile(src, []byte("payload"), 0o600); err != nil {
		t.Fatal(err)
	}
	// "blocked" is a regular file, so creating a directory below it fails and
	// every retry fails the same way.
	blocked := filepath.Join(h.remote, "blocked")
	if err := os.WriteFile(blocked, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	remote := filepath.ToSlash(filepath.Join(blocked, "sub", "x.bin"))

	done := make(chan proto.Response, 1)
	go func() {
		// No retry field: the daemon retries a transient transfer failure
		// itself (defaultTransferRetries) and must still ask only once.
		done <- h.call(t, proto.Request{
			Op: proto.OpUpload, Host: "local", Local: src, Remote: remote,
			Mkdir: true,
		})
	}()

	ev := ui.nextEvent(t)
	if ev.Approval == nil || ev.Approval.Op != proto.OpUpload {
		t.Fatalf("expected an upload approval, got %+v", ev)
	}
	ui.decide(t, ev.Approval.ID, true)

	select {
	case resp := <-done:
		if resp.Error == nil {
			t.Fatalf("the transfer should fail")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("upload never returned")
	}

	// approval_closed is expected; a second approval_request is not.
	_ = ui.conn.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
	for {
		var extra proto.Event
		if err := ui.dec.Decode(&extra); err != nil {
			break
		}
		if extra.Approval != nil {
			t.Fatalf("a retry asked for approval again: %+v", extra.Approval)
		}
	}
}

// A failed GUI transfer must still reach the audit trail, with the shared
// actor/source fields.
func TestFilesUploadFailureIsAudited(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	f, err := h.srv.OpenFiles(ctx, "local")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	src := filepath.Join(h.workDir, "audit-fail.txt")
	if err := os.WriteFile(src, []byte("nope"), 0o600); err != nil {
		t.Fatal(err)
	}
	blocked := filepath.Join(h.remote, "blocked-file")
	if err := os.WriteFile(blocked, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	remote := filepath.ToSlash(filepath.Join(blocked, "sub", "out.txt"))
	if _, err := f.Upload(ctx, src, remote, daemon.Transfer{}); err == nil {
		t.Fatal("expected the upload to fail")
	}

	b, err := os.ReadFile(h.cfg.Defaults.AuditLog)
	if err != nil {
		t.Fatalf("read audit log: %v", err)
	}
	log := string(b)
	for _, want := range []string{`"op":"upload"`, `"ok":false`, `"source":"gui"`, `"actor":"human"`} {
		if !strings.Contains(log, want) {
			t.Fatalf("audit log missing %s:\n%s", want, log)
		}
	}
}

// A retry must dial again; reusing the dropped SFTP client cannot recover.
func TestFilesTransferReconnectsBeforeRetry(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	f, err := h.srv.OpenFiles(ctx, "local")
	if err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(h.workDir, "reconnect.txt")
	body := []byte(strings.Repeat("retry-me ", 2000))
	if err := os.WriteFile(src, body, 0o600); err != nil {
		t.Fatal(err)
	}
	remote := filepath.ToSlash(filepath.Join(h.remote, "reconnect.txt"))

	// Break the session: the first attempt fails on the closed client and the
	// retry loop has to establish a fresh one.
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	n, err := f.Upload(ctx, src, remote, daemon.Transfer{Retries: 1})
	if err != nil {
		t.Fatalf("upload never recovered: %v", err)
	}
	if n != int64(len(body)) {
		t.Fatalf("uploaded %d bytes, want %d", n, len(body))
	}
	got, err := os.ReadFile(filepath.FromSlash(remote))
	if err != nil || len(got) != len(body) {
		t.Fatalf("remote file = %d bytes, %v", len(got), err)
	}
}

// The GUI shares one *Files between the file pane and the transfer queue, so a
// retry that reconnects must never swap or close the SFTP client under an
// in-flight List. Run with -race: this is the regression guard for that race.
func TestFilesListDoesNotRaceWithReconnect(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	f, err := h.srv.OpenFiles(ctx, "local")
	if err != nil {
		t.Fatal(err)
	}

	src := filepath.Join(h.workDir, "race.txt")
	body := []byte(strings.Repeat("concurrent ", 1000))
	if err := os.WriteFile(src, body, 0o600); err != nil {
		t.Fatal(err)
	}
	remote := filepath.ToSlash(filepath.Join(h.remote, "race.txt"))

	// Break the session so the first attempt fails and the retry loop has to
	// reconnect while the lister keeps reading the same *Files.
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
			}
			if _, err := f.List("/"); err != nil {
				continue
			}
		}
	}()

	n, err := f.Upload(ctx, src, remote, daemon.Transfer{Retries: 3, RetryDelay: time.Millisecond})
	close(stop)
	wg.Wait()
	if err != nil {
		t.Fatalf("upload never recovered: %v", err)
	}
	if n != int64(len(body)) {
		t.Fatalf("uploaded %d bytes, want %d", n, len(body))
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

// One directory transfer must produce one summary audit record with the same
// fields as a single-file transfer, not a record per file plus a summary.
func TestFilesDirectoryTransferAuditsOnce(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	f, err := h.srv.OpenFiles(ctx, "local")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	src := filepath.Join(h.workDir, "tree")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"a.txt": "aaaa", "b.txt": "bb"} {
		if err := os.WriteFile(filepath.Join(src, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	remote := filepath.ToSlash(filepath.Join(h.remote, "tree"))
	n, moved, err := f.UploadDir(ctx, src, remote, daemon.Transfer{})
	if err != nil {
		t.Fatalf("upload dir: %v", err)
	}
	if n != 2 || moved != 6 {
		t.Fatalf("uploaded %d files, %d bytes", n, moved)
	}

	b, err := os.ReadFile(h.cfg.Defaults.AuditLog)
	if err != nil {
		t.Fatalf("read audit log: %v", err)
	}
	log := string(b)
	if got := strings.Count(log, `"op":"upload"`); got != 1 {
		t.Fatalf("directory upload wrote %d audit records, want 1:\n%s", got, log)
	}
	for _, want := range []string{`"detail":"2 files"`, `"duration_ms":`, `"bytes":6`, `"source":"gui"`} {
		if !strings.Contains(log, want) {
			t.Fatalf("audit log missing %s:\n%s", want, log)
		}
	}
}
