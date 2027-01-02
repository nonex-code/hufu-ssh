package daemon

import (
	"context"

	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// requestSourceKey carries the source a request is attributed to down the
// context. On the network path it is derived from the authenticated device
// (opcap.SourceFor) before anything is dispatched, so the "source" field a
// client puts in its request is ignored there: a paired mcp device cannot ask
// for the human cli policy by claiming to be one.
type requestSourceKey struct{}

// withRequestSource pins the source of one request on its context.
func withRequestSource(ctx context.Context, source string) context.Context {
	return context.WithValue(ctx, requestSourceKey{}, source)
}

// sourceFor is the one question every policy, approval and audit writer asks:
// who is this request from? The authenticated value from the context wins; a
// context without one is the legacy local path, where the front end's own
// claim (ai, cli, gui or mcp) is what it has always been.
func sourceFor(ctx context.Context, req proto.Request) string {
	if ctx != nil {
		if s, ok := ctx.Value(requestSourceKey{}).(string); ok && s != "" {
			return s
		}
	}
	return req.SourceOrDefault()
}
