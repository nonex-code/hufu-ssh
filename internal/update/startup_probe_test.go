//go:build !js

package update

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// TestMain lets the compiled test binary impersonate the real hufu-ssh main()
// when TestStartupCheckRealProbeIsNotRecursive re-executes it. Without this
// hook the integration test could not exercise the real probeExecutable path.
func TestMain(m *testing.M) {
	if os.Getenv("HUFU_TEST_AS_MAIN") != "" {
		// Count the processes that actually entered main(). The probe child is
		// marked with HUFU_STARTUP_PROBE; a recursive self check would spawn
		// more unmarked children and leave more than one line here.
		if path := os.Getenv("HUFU_TEST_PROBE_LOG"); path != "" && os.Getenv(startupProbeEnv) == "" {
			if f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600); err == nil {
				fmt.Fprintln(f, os.Getpid())
				f.Close()
			}
		}
		// Mimic main(): the startup self check runs before version dispatch.
		if err := StartupCheck(nil); err != nil {
			fmt.Fprintf(os.Stderr, "probe main: %v\n", err)
			os.Exit(3)
		}
		if len(os.Args) > 1 && os.Args[1] == "version" {
			fmt.Println("hufu-ssh test-build")
			os.Exit(0)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// F7.1.2 regression: StartupCheck's real probe re-executes the binary. A healthy
// update must finish that probe once, keep the .old backup, and never recurse
// into another StartupCheck (which used to roll back good releases).
func TestStartupCheckRealProbeIsNotRecursive(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if resolved, err := filepath.EvalSymlinks(self); err == nil {
		self = resolved
	}

	dir := t.TempDir()
	name := "hufu-ssh-probe"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	exe := filepath.Join(dir, name)
	copyExecutable(t, self, exe)
	if err := os.WriteFile(exe+".old", []byte("previous build"), 0o755); err != nil {
		t.Fatal(err)
	}

	probeLog := filepath.Join(dir, "main-starts.log")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "version")
	cmd.Env = append(os.Environ(), "HUFU_TEST_AS_MAIN=1", "HUFU_TEST_PROBE_LOG="+probeLog)
	out, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		t.Fatalf("probe process timed out (recursive StartupCheck?):\n%s", out)
	}
	if err != nil {
		t.Fatalf("probe process failed: %v\n%s", err, out)
	}
	if _, err := os.Stat(exe + ".old"); err != nil {
		t.Fatalf("healthy build was rolled back: %v", err)
	}
	if _, err := os.Stat(exe + ".failed"); !os.IsNotExist(err) {
		t.Fatalf("failed build was left behind: %v", err)
	}
	data, err := os.ReadFile(probeLog)
	if err != nil {
		t.Fatal(err)
	}
	if starts := strings.Count(string(data), "\n"); starts != 1 {
		t.Fatalf("main() ran %d times, want only the probed build (%q)", starts, data)
	}
}

func copyExecutable(t *testing.T, src, dst string) {
	t.Helper()
	in, err := os.Open(src)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		t.Fatal(err)
	}
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
}
