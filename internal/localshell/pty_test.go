package localshell

import (
	"bytes"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// Start runs a shell of this machine in a pseudo-terminal of our own: its
// output comes back from Read, and it is resized through Resize. This is the
// Conn a local terminal tab hands the terminal widget.
func TestPtyRunsAShellOfThisMachine(t *testing.T) {
	cmd := []string{"/bin/sh", "-c", "echo hello; sleep 0.2"}
	if runtime.GOOS == "windows" {
		cmd = []string{"cmd.exe", "/c", "echo hello"}
	}
	sh, err := Start(PtyOptions{Command: cmd, Cols: 80, Rows: 20})
	if err != nil {
		t.Fatal(err)
	}
	var (
		mu  sync.Mutex
		out bytes.Buffer
	)
	done := make(chan struct{})
	go func() {
		buf := make([]byte, 4096)
		for {
			n, err := sh.Read(buf)
			mu.Lock()
			out.Write(buf[:n])
			mu.Unlock()
			if err != nil {
				break
			}
		}
		close(done)
	}()
	t.Cleanup(func() {
		_ = sh.Close()
		<-done
	})

	got := func() string {
		mu.Lock()
		defer mu.Unlock()
		return out.String()
	}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) && !strings.Contains(got(), "hello") {
		time.Sleep(10 * time.Millisecond)
	}
	if !strings.Contains(got(), "hello") {
		t.Fatalf("the shell's output = %q, want hello", got())
	}
	if err := sh.Resize(120, 40); err != nil {
		t.Fatalf("Resize: %v", err)
	}
	// A size that is not a size is ignored, not a panic.
	if err := sh.Resize(0, 0); err != nil {
		t.Fatalf("Resize(0, 0) = %v", err)
	}
}
