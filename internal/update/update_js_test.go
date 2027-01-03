//go:build js

package update

import (
	"context"
	"errors"
	"testing"
)

// In a browser there is no executable to replace: every entry point refuses
// with ErrUnsupported before reaching the network, the disk or os.Executable,
// and CleanupOld stays a no-op instead of panicking. (Compile-checked with
// `GOOS=js GOARCH=wasm go vet ./internal/update`; runnable under a js runtime.)
func TestBrowserUpdatesUnsupported(t *testing.T) {
	if _, err := Check(context.Background(), "1.0.0"); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("Check() error = %v, want ErrUnsupported", err)
	}
	rel := &Release{Version: "9.9.9", ArchiveName: "hufu-ssh-9.9.9-js-wasm.tar.gz", ArchiveURL: "https://example.invalid/x"}
	if _, err := Download(context.Background(), rel, t.TempDir()); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("Download() error = %v, want ErrUnsupported", err)
	}
	if err := Install("/tmp/hufu-ssh-9.9.9.tar.gz"); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("Install() error = %v, want ErrUnsupported", err)
	}
	if err := Rollback(); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("Rollback() error = %v, want ErrUnsupported", err)
	}
	if err := StartupCheck(nil); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("StartupCheck() error = %v, want ErrUnsupported", err)
	}
	CleanupOld() // must be a no-op in a browser, not a panic
}
