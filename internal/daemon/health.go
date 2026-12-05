package daemon

import (
	"context"

	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// handleHealth returns the current HealthSnapshot for a host. A3 implements
// the sampler; until then the operation answers with a clear unsupported
// error instead of pretending the host is healthy.
func (s *Server) handleHealth(ctx context.Context, req proto.Request) proto.Response {
	return fail(proto.ErrUnsupported, "health sampling is not implemented yet", req.Host)
}
