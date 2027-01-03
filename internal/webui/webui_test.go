package webui

import (
	"io/fs"
	"strings"
	"testing"
)

// The shell is always embedded, built front end or not: a binary that has not
// run `make wasm` still answers a page that says so.
func TestFSAlwaysHasTheShell(t *testing.T) {
	data, err := fs.ReadFile(FS(), "index.html")
	if err != nil {
		t.Fatalf("index.html: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("index.html is empty")
	}
}

// A rename on either side — the shell's <script>/fetch and the artifacts the
// build writes — would leave a page that loads nothing.
func TestTheShellLoadsWhatTheBuildWrites(t *testing.T) {
	data, err := fs.ReadFile(FS(), "index.html")
	if err != nil {
		t.Fatalf("index.html: %v", err)
	}
	shell := string(data)
	for _, name := range []string{"wasm_exec.js", "hufu-ssh.wasm"} {
		if !strings.Contains(shell, name) {
			t.Errorf("index.html does not mention %s", name)
		}
	}
	// The window mygo's browser backend draws into (internal/web of mygo).
	if !strings.Contains(shell, `id="mygo"`) {
		t.Error("index.html has no element with id=mygo for mygo's browser backend")
	}
}

func TestBuiltMatchesWhatIsEmbedded(t *testing.T) {
	names := []string{"hufu-ssh.wasm", "wasm_exec.js"}
	have := 0
	for _, name := range names {
		if _, err := fs.Stat(FS(), name); err == nil {
			have++
		}
	}
	if Built() != (have == len(names)) {
		t.Errorf("Built() = %v but %d of %d artifacts are embedded", Built(), have, len(names))
	}
}
