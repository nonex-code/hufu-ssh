package health

import (
	"strings"
	"testing"
)

func TestCollectCommandUsesConfiguredServices(t *testing.T) {
	got := CollectCommandFor([]string{"nginx", "postgresql"})
	if !strings.Contains(got, "for s in 'nginx' 'postgresql'; do") {
		t.Fatalf("services not substituted:\n%s", got)
	}
	if strings.Contains(got, "for s in sshd ssh; do") {
		t.Fatal("hard-coded services remained")
	}
	if got := CollectCommandFor(nil); !strings.Contains(got, "for s in sshd ssh; do") {
		t.Fatal("default services changed")
	}
}
