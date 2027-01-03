//go:build js

package ipc

import (
	"context"
	"errors"
	"testing"
)

// A browser (GOOS=js) has no local endpoint: Default, Listen and Dial refuse
// with ErrNoLocalEndpoint instead of touching a syscall the runtime does not
// have (os.Getuid panics in a browser, which used to take the window down
// before it drew anything).
func TestBrowserHasNoLocalEndpoint(t *testing.T) {
	t.Setenv("HUFU_ENDPOINT", "")
	if _, err := Default(); !errors.Is(err, ErrNoLocalEndpoint) {
		t.Fatalf("Default() error = %v, want ErrNoLocalEndpoint", err)
	}
	ep := FromAddr("/tmp/hufu-agent/agent.sock")
	if _, err := ep.Listen(); !errors.Is(err, ErrNoLocalEndpoint) {
		t.Fatalf("Listen() error = %v, want ErrNoLocalEndpoint", err)
	}
	if _, err := ep.Dial(context.Background()); !errors.Is(err, ErrNoLocalEndpoint) {
		t.Fatalf("Dial() error = %v, want ErrNoLocalEndpoint", err)
	}
	// DialMux fails at once (no retry wait) and keeps ErrNoLocalEndpoint
	// reachable through the ErrNoDaemon wrap.
	if _, err := DialMux(context.Background(), ep); !errors.Is(err, ErrNoLocalEndpoint) {
		t.Fatalf("DialMux() error = %v, want ErrNoLocalEndpoint", err)
	}
}
