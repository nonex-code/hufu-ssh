package ai

import (
	"strings"
	"testing"

	"github.com/nonex-code/hufu-ssh/internal/ipc"
)

func TestContextToolsAreRegistered(t *testing.T) {
	names := map[string]bool{}
	for _, c := range contextToolProvider(ipc.Endpoint{}) {
		names[c.Name()] = true
	}
	for _, want := range []string{"ssh_read_file", "ssh_tail", "ssh_service", "ssh_process", "ssh_disk"} {
		if !names[want] {
			t.Fatalf("missing %s", want)
		}
	}
}

func TestReadFileCommandBoundsAndQuotes(t *testing.T) {
	got := readFileCommand("/etc/my app.conf", 10, 20, 4096)
	for _, want := range []string{"sed -n '10,20p'", "head -c 4096", `'/etc/my app.conf'`} {
		if !strings.Contains(got, want) {
			t.Fatalf("%q missing %q", got, want)
		}
	}
	// A quote in the path must not break out of the single-quoted argument.
	got = readFileCommand("/tmp/a'b", 1, 0, 0)
	if !strings.Contains(got, `'/tmp/a'\''b'`) {
		t.Fatalf("quote not escaped: %q", got)
	}
}

func TestTailAndProcessCommandLimits(t *testing.T) {
	if got := tailCommand("/var/log/app.log", 0, 0); !strings.Contains(got, "tail -n 200") || !strings.Contains(got, "head -c 65536") {
		t.Fatalf("tail defaults: %q", got)
	}
	if got := processCommand("mem", "nginx", 0); !strings.Contains(got, "--sort=-pmem") || !strings.Contains(got, "grep -i -- 'nginx'") || !strings.Contains(got, "head -n 20") {
		t.Fatalf("process: %q", got)
	}
}
