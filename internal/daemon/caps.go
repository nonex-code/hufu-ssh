package daemon

import (
	"context"
	"fmt"

	"github.com/nonex-code/hufu-ssh/internal/opcap"
	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/serverauth"
	"github.com/nonex-code/hufu-ssh/internal/wire"
)

// requiredCaps is the shared op → capability table (internal/opcap): which of
// the seven device capabilities an op needs, and whether it is human-only.
// Unknown ops are refused (fail-closed); the legacy local path still serves
// every op as before.
var requiredCaps = opcap.Required

// muxGate enforces the capability table for one op on the mux path.
func (s *Server) muxGate(dev wire.DeviceIdentity, op string) *proto.Error {
	if opcap.IsRemoved(op) {
		return &proto.Error{Code: proto.ErrUnsupported,
			Message: fmt.Sprintf("op %q was removed in protocol 2 (use vault_lock)", op)}
	}
	if _, _, known := requiredCaps(op); !known {
		return &proto.Error{Code: proto.ErrUnsupported,
			Message: fmt.Sprintf("op %q is not served over the network path yet", op)}
	}
	if err := opcap.Allowed(op, dev.Kind, dev.Caps); err != nil {
		return &proto.Error{Code: proto.ErrBlocked, Message: err.Error()}
	}
	return nil
}

// subscribeGate checks a subscribe request's topics against the per-topic
// capability table. The subscribe operation's own rule is not enough: a reader
// holding `read` must not be able to subscribe to the approval inbox.
func subscribeGate(dev wire.DeviceIdentity, topics []string) *proto.Error {
	for _, topic := range topics {
		need, known := opcap.TopicRequired(topic)
		if !known {
			return &proto.Error{Code: proto.ErrBlocked, Message: fmt.Sprintf("unknown subscription topic %q", topic)}
		}
		if !hasString(dev.Caps, need) {
			return &proto.Error{Code: proto.ErrBlocked,
				Message: fmt.Sprintf("subscribing to %q needs the %s capability", topic, need)}
		}
	}
	return nil
}

func hasString(list []string, want string) bool {
	for _, v := range list {
		if v == want {
			return true
		}
	}
	return false
}

// machineCaps is the capability set a paired ai/mcp device may hold: every
// capability except the human-only ones (session, forward, approve, audit,
// admin), i.e. read and exec. It is derived from internal/serverauth, so the
// legacy path below and ValidateCaps can never drift apart.
func machineCaps() []string {
	humanOnly := map[serverauth.Cap]bool{}
	for _, c := range serverauth.HumanOnlyCaps() {
		humanOnly[c] = true
	}
	out := make([]string, 0, len(serverauth.AllCaps))
	for _, c := range serverauth.AllCaps {
		if !humanOnly[c] {
			out = append(out, string(c))
		}
	}
	return out
}

// legacyModelGate holds a model-facing request on the legacy/in-process path
// (source ai or mcp, no device on the context) to the same capability table
// the mux path applies to a paired ai/mcp device. Without it a local AI could
// call the admin/audit/approve/session/forward operations that a paired mcp
// device is refused (W8-B2): the two paths would disagree about what a model
// may do.
//
// Only source ai/mcp is gated here; cli, gui and server keep their own rules.
// A request on the mux path has its device on the context and was already
// checked by muxGate, so it is left alone. An op the table does not know is
// left to dispatch, which answers unsupported.
func legacyModelGate(ctx context.Context, req proto.Request) *proto.Error {
	if _, ok := deviceFrom(ctx); ok {
		return nil
	}
	var kind string
	switch sourceFor(ctx, req) {
	case proto.SourceAI:
		kind = serverauth.KindAI
	case proto.SourceMCP:
		kind = serverauth.KindMCP
	default:
		return nil
	}
	if opcap.IsRemoved(req.Op) {
		return &proto.Error{Code: proto.ErrUnsupported,
			Message: fmt.Sprintf("op %q was removed in protocol 2 (use vault_lock)", req.Op)}
	}
	if _, _, known := requiredCaps(req.Op); !known {
		return nil
	}
	if err := opcap.Allowed(req.Op, kind, machineCaps()); err != nil {
		return &proto.Error{Code: proto.ErrBlocked, Message: err.Error()}
	}
	return nil
}
