package main

import (
	"errors"
	"strings"
	"testing"
)

// --listen on anything but loopback exposes the credential holder to the
// network, so it takes an explicit --allow-remote.
func TestCheckServeListen(t *testing.T) {
	cases := []struct {
		name        string
		listen      string
		allowRemote bool
		want        error
	}{
		{name: "no listen", listen: ""},
		{name: "loopback v4", listen: "127.0.0.1:7443"},
		{name: "loopback v6", listen: "[::1]:7443"},
		{name: "localhost name", listen: "localhost:7443"},
		{name: "wildcard needs allow-remote", listen: "0.0.0.0:7443", want: errListenNeedsAllowRemote},
		{name: "empty host needs allow-remote", listen: ":7443", want: errListenNeedsAllowRemote},
		{name: "lan address needs allow-remote", listen: "10.0.0.5:7443", want: errListenNeedsAllowRemote},
		{name: "wildcard with allow-remote", listen: "0.0.0.0:7443", allowRemote: true},
		{name: "malformed", listen: "7443", want: errListenNeedsAllowRemote},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := checkServeListen(tc.listen, tc.allowRemote)
			if tc.want == nil {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("checkServeListen(%q, %v) = nil, want error", tc.listen, tc.allowRemote)
			}
			// "7443" has no host:port shape; either refusal is fine there as
			// long as it is not accepted. Everything else must name the rule.
			if tc.name == "malformed" {
				if !strings.Contains(err.Error(), "host:port") && !errors.Is(err, errListenNeedsAllowRemote) {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if !errors.Is(err, tc.want) {
				t.Fatalf("error = %v, want %v", err, tc.want)
			}
		})
	}
}

// The embedded server never listens on the network, so --listen is refused as
// an unknown flag instead of being parsed and ignored.
func TestEmbeddedServerRefusesListen(t *testing.T) {
	if _, err := parseFlags([]string{"--listen", "127.0.0.1:7443"}, embeddedFlags); err == nil {
		t.Fatal("--listen must be rejected by the embedded server")
	}
	if _, err := parseFlags([]string{"--endpoint", "/tmp/x.sock", "--vault", "/tmp/v", "--no-idle-lock"}, embeddedFlags); err != nil {
		t.Fatalf("embedded flags: %v", err)
	}
}

// --no-unlock starts the embedded server locked: it holds no vault key until a
// local client sends unlock (create:true on a first run). It is a boolean flag
// of the embedded form, and --listen stays refused beside it.
func TestEmbeddedServerAcceptsNoUnlock(t *testing.T) {
	f, err := parseFlags([]string{"--no-unlock", "--endpoint", "/tmp/x.sock", "--vault", "/tmp/v"}, embeddedFlags)
	if err != nil {
		t.Fatalf("--no-unlock must be accepted: %v", err)
	}
	if !f.bool("no-unlock") {
		t.Fatal("--no-unlock parsed as false")
	}
	if _, err := parseFlags([]string{"--no-unlock", "--listen", "127.0.0.1:7443"}, embeddedFlags); err == nil {
		t.Fatal("--listen must stay rejected with --no-unlock")
	}
}
