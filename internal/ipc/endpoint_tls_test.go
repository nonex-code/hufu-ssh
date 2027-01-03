//go:build !js

package ipc

import (
	"os"
	"strings"
	"testing"
)

// A tls:// endpoint names a server to dial, never a socket path: Listen must
// refuse it instead of treating "host:port" as a file name (which would create
// a stray unix socket called e.g. "127.0.0.1:7448" in the working directory).
func TestListenRefusesATLSEndpoint(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	ep := FromAddr("tls://127.0.0.1:7448")
	if _, err := ep.Listen(); err == nil {
		t.Fatal("Listen on a tls endpoint must fail")
	} else if !strings.Contains(err.Error(), "tls") {
		t.Fatalf("error = %v, want it to mention the tls endpoint", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		names := make([]string, 0, len(entries))
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Fatalf("Listen left files behind in the working directory: %v", names)
	}
}
