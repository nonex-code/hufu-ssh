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
	got, capBytes := readFileCommand("/etc/my app.conf", 10, 20, 4096)
	if capBytes != 4096 {
		t.Fatalf("cap = %d", capBytes)
	}
	for _, want := range []string{"sed -n '10,20p'", "head -c 4096", `'/etc/my app.conf'`} {
		if !strings.Contains(got, want) {
			t.Fatalf("%q missing %q", got, want)
		}
	}
	// A quote in the path must not break out of the single-quoted argument.
	got, _ = readFileCommand("/tmp/a'b", 1, 0, 0)
	if !strings.Contains(got, `'/tmp/a'\''b'`) {
		t.Fatalf("quote not escaped: %q", got)
	}
}

func TestTailAndProcessCommandLimits(t *testing.T) {
	got, capBytes := tailCommand("/var/log/app.log", 0, 0)
	if !strings.Contains(got, "tail -n 200") || !strings.Contains(got, "head -c 65536") {
		t.Fatalf("tail defaults: %q", got)
	}
	if capBytes != 64<<10 {
		t.Fatalf("tail cap = %d", capBytes)
	}
	// The filter keeps the header row so the model can read the columns.
	if got := processCommand("mem", "nginx", 0); !strings.Contains(got, "--sort=-pmem") ||
		!strings.Contains(got, "awk -v pat='nginx'") || !strings.Contains(got, "NR==1") ||
		!strings.Contains(got, "head -n 20") {
		t.Fatalf("process: %q", got)
	}
}

// F4.3.1 / F4.3.2: a read that hit its byte limit has to say so.
func TestCapOutputMarksTruncation(t *testing.T) {
	if got := capOutput("abc", 4096, false); got != "abc" {
		t.Fatalf("short output was marked: %q", got)
	}
	exactly := strings.Repeat("a", 4096)
	if got := capOutput(exactly, 4096, false); !strings.Contains(got, "max_bytes=4096") {
		t.Fatalf("cap reached without a marker: %q", got[len(exactly)-8:])
	}
	if got := capOutput("partial", 4096, true); !strings.Contains(got, "被截断") {
		t.Fatalf("daemon truncation ignored: %q", got)
	}
}
