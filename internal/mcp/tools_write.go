package mcp

import (
	"context"
	"encoding/json"

	"github.com/nonex-code/hufu-ssh/internal/opstools"
)

// writeToolDefs is the hufu_op catalog face of the changing operations that
// used to exist only as in-app AI callables: the firewall write, the service /
// timer / crontab writes, the six container actions, the eight image actions,
// the seven network/volume/config actions and ssh_compose_create.
//
// The definitions (names, descriptions, input schemas) and the execution come
// from internal/opstools, the very package the AI copilot's callables of the
// same name call, so the two faces cannot drift apart. Every call is
// plan-first (dry_run defaults to true; confirm=true and dry_run=false sends
// the real command as an OpExec carrying RequireApproval) and passes the AI
// participation gate (opstools.DecideWrite with AIParticipation): deny refuses
// everything, ask allows only the dry run, allow permits the real run.
func writeToolDefs() []tool {
	names := opstools.WriteNames()
	defs := make([]tool, 0, len(names))
	for _, n := range names {
		desc, schema, ok := opstools.WriteSpec(n)
		if !ok {
			continue
		}
		defs = append(defs, tool{
			Name:        n,
			Description: desc,
			InputSchema: schema,
		})
	}
	return defs
}

// callWriteOpTool serves one of the shared changing operations. handled is
// false for every other name, so the server's dispatch can delegate.
func (s *Server) callWriteOpTool(ctx context.Context, name string, raw json.RawMessage) (any, *rpcError, bool) {
	if !opstools.KnownWrite(name) {
		return nil, nil, false
	}
	return opsResult(opstools.WriteOp(ctx, s.opsDeps(), name, raw)), nil, true
}
