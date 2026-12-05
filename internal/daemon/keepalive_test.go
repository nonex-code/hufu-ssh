package daemon_test

import (
	"context"
	"testing"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/config"
)

func TestHumanShellSendsKeepAlive(t *testing.T) {
	h := newHarness(t)
	h.cfg.Defaults.KeepAlive = config.Duration(30 * time.Millisecond)
	sh, err := h.srv.OpenShell(context.Background(), "local", 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	defer sh.Close()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && h.ssh.keepalives.Load() == 0 {
		time.Sleep(10 * time.Millisecond)
	}
	if h.ssh.keepalives.Load() == 0 {
		t.Fatal("shell connection sent no keepalive")
	}
}
