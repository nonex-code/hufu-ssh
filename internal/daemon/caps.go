package daemon

import (
	"fmt"

	"github.com/nonex-code/hufu-ssh/internal/opcap"
	"github.com/nonex-code/hufu-ssh/internal/proto"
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
