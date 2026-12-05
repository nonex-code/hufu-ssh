package daemon_test

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// F5.3.1 / F5.3.3 wiring: OpenShell -> Read -> Close writes a cast through the
// daemon's real secret list, not a test-only redactor.
func TestOpenShellRecordsAndRedacts(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HUFU_SESSION_RECORD", "1")
	t.Setenv("HUFU_RECORD_DIR", dir)
	h := newHarnessCfg(t, harnessCfg{elevMode: "sudo", elevPassword: "hunter2"})

	sh, err := h.srv.OpenShell(context.Background(), "local", 80, 24)
	if err != nil {
		t.Fatalf("open shell: %v", err)
	}
	if _, err := sh.Write([]byte("hunter2\n")); err != nil {
		t.Fatalf("write: %v", err)
	}
	got := make([]byte, 8)
	if _, err := io.ReadFull(sh, got); err != nil {
		t.Fatalf("read: %v", err)
	}
	if err := sh.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var casts int
	for _, de := range entries {
		if !strings.HasSuffix(de.Name(), ".cast") {
			continue
		}
		casts++
		data, err := os.ReadFile(filepath.Join(dir, de.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(data), "hunter2") {
			t.Fatalf("secret reached the recording:\n%s", data)
		}
		if !strings.Contains(string(data), "***") {
			t.Fatalf("recording was not redacted:\n%s", data)
		}
	}
	if casts != 1 {
		t.Fatalf("cast files = %d, want 1", casts)
	}
}
