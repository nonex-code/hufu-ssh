package daemon

import (
	"context"
	"strings"
	"sync"

	"github.com/nonex-code/hufu-ssh/internal/wire"
)

// approverSlot records who answered the approval of one request, so the audit
// row written when the request finishes can name them in approval_by. It is
// filled by gate() / aiHostGate after a yes and read by record()/recordMux.
type approverSlot struct {
	mu sync.Mutex
	by string
}

type approverKey struct{}

// withApproverSlot puts a fresh slot on the request's context. Dispatch does
// it once per request; everything downstream shares the same slot.
func withApproverSlot(ctx context.Context) (context.Context, *approverSlot) {
	slot := &approverSlot{}
	return context.WithValue(ctx, approverKey{}, slot), slot
}

func approverFrom(ctx context.Context) *approverSlot {
	if ctx == nil {
		return nil
	}
	slot, _ := ctx.Value(approverKey{}).(*approverSlot)
	return slot
}

func (a *approverSlot) set(by string) {
	if a == nil || by == "" {
		return
	}
	a.mu.Lock()
	a.by = by
	a.mu.Unlock()
}

// approvalByFrom is the audit value: nil when nobody answered this request.
func approvalByFrom(ctx context.Context) *string {
	slot := approverFrom(ctx)
	if slot == nil {
		return nil
	}
	slot.mu.Lock()
	by := slot.by
	slot.mu.Unlock()
	if by == "" {
		return nil
	}
	return &by
}

// identityOf is how an approval answerer is named everywhere (approval_by,
// approval_closed.by): "device_id:device_name", or the id alone when the
// device has no name.
func identityOf(dev wire.DeviceIdentity) string {
	if strings.TrimSpace(dev.Name) == "" {
		return dev.ID
	}
	return dev.ID + ":" + dev.Name
}

// applyDeviceToAudit fills the six identity fields of an audit row from the
// connection's authenticated identity.
func applyDeviceToAudit(e *auditEntry, dev wire.DeviceIdentity) {
	e.DeviceID = dev.ID
	e.DeviceName = dev.Name
	e.DeviceKind = dev.Kind
	e.Caps = strings.Join(dev.Caps, " ")
	if dev.Kind == wire.DeviceLocal {
		// A local IPC connection belongs to the OS account that owns the
		// socket; a network device has no OS user on this machine.
		e.User = dev.Name
	}
}

// auditDeviceFor closes the row with the identity of the connection that
// carried it. A context without a device (a legacy local request) is "local".
func auditDeviceFor(ctx context.Context, e *auditEntry) {
	dev, ok := deviceFrom(ctx)
	if !ok {
		dev = localDevice()
	}
	applyDeviceToAudit(e, dev)
	e.ApprovalBy = approvalByFrom(ctx)
}

type deviceKey struct{}

// withDevice puts the connection's authenticated device on the context so the
// audit writer can name it without threading it through every handler.
func withDevice(ctx context.Context, dev wire.DeviceIdentity) context.Context {
	return context.WithValue(ctx, deviceKey{}, dev)
}

func deviceFrom(ctx context.Context) (wire.DeviceIdentity, bool) {
	if ctx == nil {
		return wire.DeviceIdentity{}, false
	}
	dev, ok := ctx.Value(deviceKey{}).(wire.DeviceIdentity)
	return dev, ok
}
