package serverauth

import (
	"reflect"
	"sort"
	"testing"

	"github.com/nonex-code/hufu-ssh/internal/wire"
)

// TestWireDeviceKindsMatchAllKinds locks the two lists together: internal/wire
// mirrors the five device-kind strings in its hello frame without importing
// this package, so a kind added, renamed or dropped on either side has to turn
// this test red. DeviceLocal is the local IPC transport pseudo-kind: it is not
// a device kind, so it must stay out of AllKinds and be refused by
// ValidateCaps.
func TestWireDeviceKindsMatchAllKinds(t *testing.T) {
	wireKinds := []string{
		wire.DeviceDesktop,
		wire.DeviceCLI,
		wire.DeviceMCP,
		wire.DeviceAI,
		wire.DeviceAgent,
	}
	if len(wireKinds) != 5 {
		t.Fatalf("wire lists %d device kinds, want 5", len(wireKinds))
	}
	if len(AllKinds) != 5 {
		t.Fatalf("AllKinds has %d entries, want 5", len(AllKinds))
	}
	a := append([]string(nil), wireKinds...)
	b := append([]string(nil), AllKinds...)
	sort.Strings(a)
	sort.Strings(b)
	if !reflect.DeepEqual(a, b) {
		t.Fatalf("wire device kinds %v != serverauth.AllKinds %v", a, b)
	}
	for _, k := range wireKinds {
		if !KnownKind(k) {
			t.Errorf("wire kind %q is not a known kind in serverauth", k)
		}
		if err := ValidateCaps(k, []string{"read"}); err != nil {
			t.Errorf("wire kind %q is refused by ValidateCaps: %v", k, err)
		}
		// The machine kinds are exactly mcp and ai: the rule that keeps an AI
		// process away from approve/audit/session/forward/admin hangs on this.
		wantMachine := k == wire.DeviceMCP || k == wire.DeviceAI
		if got := IsMachineKind(k); got != wantMachine {
			t.Errorf("IsMachineKind(%q) = %v, want %v", k, got, wantMachine)
		}
	}
	if wire.DeviceLocal == "" {
		t.Fatal("wire.DeviceLocal is empty")
	}
	if KnownKind(wire.DeviceLocal) {
		t.Errorf("serverauth.KnownKind(%q) = true; local is a transport pseudo-kind", wire.DeviceLocal)
	}
	if err := ValidateCaps(wire.DeviceLocal, []string{"read"}); err == nil {
		t.Errorf("ValidateCaps(%q, ...) was accepted; local is not a device kind", wire.DeviceLocal)
	}
	for _, k := range AllKinds {
		if k == wire.DeviceLocal {
			t.Errorf("AllKinds contains the transport pseudo-kind %q", wire.DeviceLocal)
		}
	}
}
