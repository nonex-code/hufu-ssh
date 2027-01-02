package daemon

import (
	"context"
	"testing"

	"github.com/nonex-code/hufu-ssh/internal/opcap"
	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/serverauth"
)

// On the network path the source of a request is the authenticated device
// kind: a paired mcp device that writes "source":"cli" in its request still
// follows the AI policy, and a cli device cannot become an AI request by
// claiming mcp. The legacy local path keeps honouring what the local front end
// claims.
func TestMuxSourceComesFromDeviceKind(t *testing.T) {
	lyingMCP := proto.Request{Op: proto.OpExec, Host: "web1", Source: proto.SourceCLI}
	mcpCtx := withRequestSource(context.Background(), opcap.SourceFor(serverauth.KindMCP))
	if got := sourceFor(mcpCtx, lyingMCP); got != proto.SourceMCP {
		t.Fatalf("source = %q, want mcp", got)
	}
	if !aiPolicyApplies(mcpCtx, lyingMCP) {
		t.Fatal("an mcp device claiming source=cli must still follow the AI policy")
	}

	lyingCLI := proto.Request{Op: proto.OpExec, Host: "web1", Source: proto.SourceMCP}
	cliCtx := withRequestSource(context.Background(), opcap.SourceFor(serverauth.KindCLI))
	if aiPolicyApplies(cliCtx, lyingCLI) {
		t.Fatal("a cli device must not become an AI request by claiming mcp")
	}
	if got := sourceFor(cliCtx, lyingCLI); got != proto.SourceCLI {
		t.Fatalf("source = %q, want cli", got)
	}

	// The desktop app and the built-in copilot map to gui and ai.
	if got := opcap.SourceFor(serverauth.KindDesktop); got != proto.SourceGUI {
		t.Fatalf("desktop source = %q, want gui", got)
	}
	if got := opcap.SourceFor(serverauth.KindAI); got != proto.SourceAI {
		t.Fatalf("ai source = %q, want ai", got)
	}

	// No context value: the legacy local path, where the claim is what there is.
	if !aiPolicyApplies(context.Background(), proto.Request{Source: proto.SourceMCP}) {
		t.Fatal("the legacy local path must still honour the claimed source")
	}

	// A kind the table does not know has no source: the mux path refuses it.
	if got := opcap.SourceFor("nonsense"); got != "" {
		t.Fatalf("unknown kind source = %q, want empty", got)
	}
}
