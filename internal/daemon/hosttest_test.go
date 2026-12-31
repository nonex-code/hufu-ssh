package daemon

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// host_test resolves the draft against the catalogue the server already holds
// (config.PrepareHost), the way a save and a temporary connection do: a draft
// that leans on another catalogue host — a ProxyJump hop — is dialled through
// it. Parsing the draft as a catalogue of its own refused it with "jump host
// ... is not configured", so 测试连接 could never pass for a host whose 连接
// (session_open on the saved record) works.
func TestHostTestResolvesAJumpHopFromTheCatalogue(t *testing.T) {
	const doc = `{"hosts": {
	  "bastion": {"addr": "127.0.0.1:1", "user": "deploy", "auth": {"type": "password", "password": "pw"}},
	  "behind":  {"addr": "127.0.0.1:1", "user": "deploy", "auth": {"type": "password", "password": "pw"}, "jump": ["bastion"]}
	}}`
	s, _ := configEditServer(t, doc)
	ctx := withRequestSource(context.Background(), proto.SourceCLI)

	args, err := json.Marshal(map[string]any{
		"alias": "behind",
		"host": map[string]any{
			"addr": "127.0.0.1:1",
			"user": "deploy",
			"auth": map[string]any{"type": "password", "password": "pw"},
			"jump": []string{"bastion"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	r := s.dispatch(ctx, proto.Request{Op: proto.OpHostTest, Args: args})
	if r.OK || r.Error == nil {
		t.Fatalf("host_test of a closed port answered ok: %+v", r)
	}
	if r.Error.Code == proto.ErrUsage {
		t.Fatalf("host_test refused the draft as a usage error: %s", r.Error.Message)
	}
	if !strings.Contains(r.Error.Message, "bastion") {
		t.Fatalf("the dial did not go through the jump hop: %s", r.Error.Message)
	}
}
