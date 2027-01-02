package serverauth

import (
	"reflect"
	"strings"
	"testing"
)

func TestAllCapsIsTheSeven(t *testing.T) {
	if len(AllCaps) != 7 {
		t.Fatalf("AllCaps has %d entries, want 7 (design round #187)", len(AllCaps))
	}
	want := []Cap{CapRead, CapExec, CapSession, CapForward, CapApprove, CapAudit, CapAdmin}
	if !reflect.DeepEqual(AllCaps, want) {
		t.Fatalf("AllCaps = %v, want %v", AllCaps, want)
	}
}

func TestValidateCaps(t *testing.T) {
	cases := []struct {
		name string
		kind string
		caps []string
		ok   bool
	}{
		{"desktop with every cap", KindDesktop, []string{"read", "exec", "session", "forward", "approve", "audit", "admin"}, true},
		{"cli with read and exec", KindCLI, []string{"read", "exec"}, true},
		{"mcp with read and exec", KindMCP, []string{"read", "exec"}, true},
		{"ai with read and exec", KindAI, []string{"read", "exec"}, true},
		{"mcp must not approve", KindMCP, []string{"read", "approve"}, false},
		{"ai must not read the audit trail", KindAI, []string{"read", "audit"}, false},
		{"ai must not open a shell", KindAI, []string{"exec", "session"}, false},
		{"ai must not forward ports", KindAI, []string{"forward"}, false},
		{"mcp must not be admin", KindMCP, []string{"admin"}, false},
		{"unknown cap", KindDesktop, []string{"read", "sudo"}, false},
		{"unknown kind is not treated as human", "robot", []string{"read"}, false},
		{"empty kind is refused", "", []string{"read"}, false},
		{"no caps at all is legal but useless", KindCLI, nil, true},
	}
	for _, c := range cases {
		err := ValidateCaps(c.kind, c.caps)
		if c.ok && err != nil {
			t.Errorf("%s: unexpected error: %v", c.name, err)
		}
		if !c.ok && err == nil {
			t.Errorf("%s: ValidateCaps(%q, %v) = nil, want an error", c.name, c.kind, c.caps)
		}
	}
}

func TestValidateCapsNamesTheOffendingCap(t *testing.T) {
	err := ValidateCaps(KindAI, []string{"read", "exec", "approve"})
	if err == nil || !strings.Contains(err.Error(), "approve") {
		t.Fatalf("err = %v, want it to name approve", err)
	}
	err = ValidateCaps(KindDesktop, []string{"sudo"})
	if err == nil || !strings.Contains(err.Error(), "sudo") {
		t.Fatalf("err = %v, want it to name sudo", err)
	}
}

func TestNormalizeCaps(t *testing.T) {
	got := NormalizeCaps([]string{" Admin ", "read", "READ", "", "exec", "audit", "zzz"})
	want := []string{"read", "exec", "audit", "admin", "zzz"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("NormalizeCaps = %v, want %v", got, want)
	}
}

func TestMachineKindsAreNeverHumanOnly(t *testing.T) {
	for _, kind := range []string{KindMCP, KindAI} {
		for _, c := range HumanOnlyCaps() {
			if err := ValidateCaps(kind, []string{string(c)}); err == nil {
				t.Errorf("%s was allowed to hold %q", kind, c)
			}
		}
	}
	for _, kind := range []string{KindDesktop, KindCLI, KindAgent} {
		for _, c := range HumanOnlyCaps() {
			if err := ValidateCaps(kind, []string{string(c)}); err != nil {
				t.Errorf("%s may hold %q, got %v", kind, c, err)
			}
		}
	}
}

func TestHasCap(t *testing.T) {
	caps := []string{"read", "exec"}
	if !HasCap(caps, CapRead) || !HasCap(caps, CapExec) {
		t.Fatal("HasCap missed a cap it holds")
	}
	if HasCap(caps, CapSession) || HasCap(caps, CapApprove) {
		t.Fatal("HasCap invented a cap")
	}
	if HasCap(nil, CapRead) {
		t.Fatal("an empty list holds nothing")
	}
}

func TestAllKindsIsTheFive(t *testing.T) {
	if len(AllKinds) != 5 {
		t.Fatalf("AllKinds has %d entries, want 5 (ruling: desktop/cli/mcp/ai/agent)", len(AllKinds))
	}
	seen := map[string]bool{}
	for _, k := range AllKinds {
		if seen[k] {
			t.Errorf("AllKinds repeats %q", k)
		}
		seen[k] = true
		if !KnownKind(k) {
			t.Errorf("AllKinds lists %q but KnownKind says no", k)
		}
		if err := ValidateCaps(k, []string{"read"}); err != nil {
			t.Errorf("%q is not a valid kind: %v", k, err)
		}
	}
	// "local" is the transport pseudo-kind of a local IPC connection, never a
	// device kind: it must not be accepted as one.
	if KnownKind("local") {
		t.Error(`KnownKind("local") = true; local is a transport pseudo-kind, not a device kind`)
	}
	if err := ValidateCaps("local", []string{"read"}); err == nil {
		t.Error(`ValidateCaps("local", ...) was accepted`)
	}
	for _, k := range AllKinds {
		if k == "local" {
			t.Error(`AllKinds contains "local"`)
		}
	}
	// The machine kinds are exactly mcp and ai, and both are in the list.
	for _, k := range []string{KindMCP, KindAI} {
		if !IsMachineKind(k) {
			t.Errorf("%q is not a machine kind", k)
		}
	}
	for _, k := range []string{KindDesktop, KindCLI, KindAgent} {
		if IsMachineKind(k) {
			t.Errorf("%q was treated as a machine kind", k)
		}
	}
}
