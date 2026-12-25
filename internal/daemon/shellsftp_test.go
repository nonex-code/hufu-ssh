package daemon_test

import (
	"context"
	"testing"
)

// TestShellSFTPRidesTheSameTransport is issue #2 §8.1: the SFTP channel must
// come up on the shell's own connection — no second TCP connect, no second
// handshake, no second authentication.
func TestShellSFTPRidesTheSameTransport(t *testing.T) {
	h := newHarness(t)
	sh, err := h.srv.OpenShell(context.Background(), "local", 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	defer sh.Close()

	before := h.ssh.acceptCount()
	sc, err := sh.SFTP()
	if err != nil {
		t.Fatal(err)
	}
	defer sc.Close()

	if got := h.ssh.acceptCount(); got != before {
		t.Fatalf("SFTP dialled a second connection: accepts %d -> %d", before, got)
	}

	// A real round trip over that channel: the fake server serves this
	// process's filesystem, so the working directory is there to read.
	wd, err := sc.Getwd()
	if err != nil || wd == "" {
		t.Fatalf("Getwd over the shell's SFTP = %q, %v", wd, err)
	}

	// Two SFTP clients can ride one shell: nothing is cached between them.
	if sc2, err := sh.SFTP(); err != nil {
		t.Fatalf("second SFTP channel: %v", err)
	} else {
		_ = sc2.Close()
	}

	// A closed shell refuses: the channel dies with the connection it rides.
	_ = sh.Close()
	if _, err := sh.SFTP(); err == nil {
		t.Fatal("a closed shell must not hand out an SFTP channel")
	}
}
