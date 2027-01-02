package daemon

import (
	"encoding/json"

	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/wire"
)

// handleJobOp answers job_get, job_list and job_cancel on the mux path.
//
// W3-A delivers the subscription bus (subscribe / unsubscribe / topics). The
// job registry — cluster_run / runbook_run returning a job_id, the per-host
// change lock with its FIFO queue, the job.* stream events — lands in the
// next step; until then these three ops answer unsupported rather than
// pretending a job exists.
func (s *Server) handleJobOp(dev wire.DeviceIdentity, req proto.Request, raw json.RawMessage) proto.Response {
	switch req.Op {
	case "job_get", "job_list", "job_cancel":
		return fail(proto.ErrUnsupported, "jobs are not served yet: the job registry lands with the exec plane (W3)", req.Host)
	}
	return fail(proto.ErrUnsupported, "unknown job op", req.Host)
}
