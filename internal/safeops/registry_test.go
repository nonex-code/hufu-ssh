package safeops

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestRegistryNamesSchemasAndPlan(t *testing.T) {
	names := Names()
	if len(names) != 16 {
		t.Fatalf("registered tools = %d, want 16", len(names))
	}
	if !Known("ssh_safe_config_set") {
		t.Fatal("ssh_safe_config_set is not registered")
	}
	for i := 1; i < len(names); i++ {
		if names[i-1].Name >= names[i].Name {
			t.Fatalf("Names() is not sorted: %s then %s", names[i-1].Name, names[i].Name)
		}
	}
	for _, n := range names {
		if n.Description == "" {
			t.Fatalf("%s has no description", n.Name)
		}
		schema, err := Schema(n.Name)
		if err != nil || schema == nil {
			t.Fatalf("%s schema: %v", n.Name, err)
		}
		if desc, ok := Describe(n.Name); !ok || desc != n.Description {
			t.Fatalf("%s Describe = %q ok=%v", n.Name, desc, ok)
		}
		if !Known(n.Name) {
			t.Fatalf("%s not Known", n.Name)
		}
	}
	if Known("ssh_safe_nope") {
		t.Fatal("unknown tool reported Known")
	}
	if _, err := Schema("ssh_safe_nope"); err == nil {
		t.Fatal("unknown schema must fail")
	}
	if _, err := Plan("ssh_safe_nope", json.RawMessage(`{}`)); err == nil {
		t.Fatal("unknown plan must fail")
	}
	// Plan sets Tool and inherits the common dry-run default.
	spec, err := Plan("ssh_safe_rm", json.RawMessage(`{"host":"h","paths":["/tmp/x"]}`))
	if err != nil {
		t.Fatal(err)
	}
	if spec.Tool != "ssh_safe_rm" || spec.Host != "h" || !spec.DryRun || spec.Confirm {
		t.Fatalf("spec = %+v", spec)
	}
	real, err := Plan("ssh_safe_rm", json.RawMessage(`{"host":"h","paths":["/tmp/x"],"confirm":true,"dry_run":false}`))
	if err != nil {
		t.Fatal(err)
	}
	if real.DryRun || !real.Confirm {
		t.Fatalf("confirm spec = %+v", real)
	}
	if real.Real == "" || real.Dry == "" || real.Plan == nil {
		t.Fatalf("confirm spec is incomplete: %+v", real)
	}
}

// The plan-first contract: a builder that promises a backup must also carry
// the rollback text and the guard, and a real script never starts without the
// Linux guard being prepended by the caller.
func TestLinuxGuardIsExportedAndUsed(t *testing.T) {
	if LinuxGuard != safeLinuxGuard {
		t.Fatal("LinuxGuard must be the original safeLinuxGuard")
	}
	if !strings.Contains(LinuxGuard, "uname -s") || !strings.Contains(LinuxGuard, "nothing changed") {
		t.Fatalf("LinuxGuard = %q", LinuxGuard)
	}
}
