package daemon

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/nonex-code/hufu-ssh/internal/wire"
)

// Every audit row carries the six identity fields: empty (and approval_by
// null) when there is no device or nobody answered, filled from the
// connection's identity otherwise.
func TestAuditRowCarriesSixIdentityFields(t *testing.T) {
	// Legacy local path: no device on the context, no approval asked.
	legacy := auditEntry{Time: "2027-01-02T00:00:00Z", Op: "hosts", OK: true}
	auditDeviceFor(context.Background(), &legacy)
	row := auditJSON(t, legacy)
	for _, key := range []string{"device_id", "device_name", "device_kind", "caps", "user", "approval_by"} {
		if _, ok := row[key]; !ok {
			t.Fatalf("audit row lacks %q: %v", key, row)
		}
	}
	if row["approval_by"] != nil {
		t.Fatalf("approval_by = %v, want null when nobody answered", row["approval_by"])
	}
	if row["device_id"] != "local" || row["device_kind"] != "local" {
		t.Fatalf("legacy identity = %v/%v, want local/local", row["device_id"], row["device_kind"])
	}
	if row["caps"] == "" {
		t.Fatal("a local connection holds every capability; caps must not be empty")
	}

	// Mux path: the device from the connection, the answerer from the gate.
	ctx := withDevice(context.Background(),
		wire.DeviceIdentity{ID: "dev-7f3a", Name: "alice-laptop", Kind: "desktop", Caps: []string{"read", "exec"}})
	ctx, slot := withApproverSlot(ctx)
	slot.set("dev-7f3a:alice-laptop")
	mux := auditEntry{Time: "2027-01-02T00:00:01Z", Op: "exec", OK: true}
	auditDeviceFor(ctx, &mux)
	row = auditJSON(t, mux)
	if row["device_id"] != "dev-7f3a" || row["device_name"] != "alice-laptop" || row["device_kind"] != "desktop" {
		t.Fatalf("mux identity = %v/%v/%v", row["device_id"], row["device_name"], row["device_kind"])
	}
	if row["caps"] != "read exec" {
		t.Fatalf("caps = %v, want \"read exec\"", row["caps"])
	}
	if row["user"] != "" {
		t.Fatalf("user = %v, want empty for a network device", row["user"])
	}
	if row["approval_by"] != "dev-7f3a:alice-laptop" {
		t.Fatalf("approval_by = %v", row["approval_by"])
	}
}

func auditJSON(t *testing.T, e auditEntry) map[string]any {
	t.Helper()
	raw, err := json.Marshal(e)
	if err != nil {
		t.Fatal(err)
	}
	var row map[string]any
	if err := json.Unmarshal(raw, &row); err != nil {
		t.Fatal(err)
	}
	return row
}
