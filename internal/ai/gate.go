package ai

import (
	"context"
	"sync"

	"github.com/go-gocel/gocel/contract"

	"github.com/nonex-code/hufu-ssh/internal/client"
	"github.com/nonex-code/hufu-ssh/internal/ipc"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// AI calls share one bounded gate. The daemon still enforces its own socket
// limits; this gate keeps one model turn from fanning out an unbounded number
// of tool calls before those limits apply.
var (
	gateMu sync.Mutex
	gate   chan struct{}
)

// SetMaxConcurrent configures the per-process AI tool gate. n <= 0 removes the
// limit. It resets the gate; callers do this while creating an engine, before
// any session starts.
func SetMaxConcurrent(n int) {
	gateMu.Lock()
	defer gateMu.Unlock()
	if n <= 0 {
		gate = nil
		return
	}
	gate = make(chan struct{}, n)
}

// runSessionID returns the gocel session id when tests or old callers pass a
// nil RunContext.
func runSessionID(env contract.RunContext) string {
	if env == nil {
		return ""
	}
	return env.SessionID()
}

func acquireAI(ctx context.Context) func() {
	gateMu.Lock()
	g := gate
	gateMu.Unlock()
	if g == nil {
		return func() {}
	}
	select {
	case g <- struct{}{}:
		return func() { <-g }
	case <-ctx.Done():
		return func() {}
	}
}

// callAI is client.Call with the tool gate. Tools use it so ai.policy.max_concurrent
// has a runtime effect without changing the daemon protocol.
func callAI(ctx context.Context, ep ipc.Endpoint, req proto.Request) proto.Response {
	release := acquireAI(ctx)
	defer release()
	return client.Call(ctx, ep, req)
}
