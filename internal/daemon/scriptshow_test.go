package daemon

// Tests for script_show: one script-library document (runbook / pack /
// profile) as JSON, from the merged catalogue, with the level label and
// whether it is editable in the user directory.

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/nonex-code/hufu-ssh/internal/checks"
	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/runbook"
	"github.com/nonex-code/hufu-ssh/internal/wire"
)

type scriptShowView struct {
	ID       string          `json:"id"`
	Kind     string          `json:"kind"`
	Source   string          `json:"source"`
	Custom   bool            `json:"custom"`
	Document json.RawMessage `json:"document"`
}

func showScript(t *testing.T, s *Server, args map[string]any) scriptShowView {
	t.Helper()
	raw, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	ctx := withRequestSource(context.Background(), proto.SourceCLI)
	resp := s.dispatch(ctx, proto.Request{Op: proto.OpScriptShow, Args: raw})
	if !resp.OK {
		t.Fatalf("script_show %v = %+v", args, resp.Error)
	}
	var v scriptShowView
	if err := json.Unmarshal(resp.Data, &v); err != nil {
		t.Fatalf("script_show data %s: %v", resp.Data, err)
	}
	return v
}

func TestScriptShow(t *testing.T) {
	isolateAppHome(t)
	s := newTestServer(t, nil, "correct-horse")
	ctx := withRequestSource(context.Background(), proto.SourceCLI)

	// An embedded runbook: read-only, and its document round-trips through the
	// same validation the editor uses.
	v := showScript(t, s, map[string]any{"id": "ssh-hardening", "kind": "runbook"})
	if v.Kind != "runbook" || v.Source != "embedded" || v.Custom {
		t.Fatalf("embedded runbook meta = %+v", v)
	}
	var rb runbook.Runbook
	if err := json.Unmarshal(v.Document, &rb); err != nil {
		t.Fatalf("document is not a runbook: %v (%s)", err, v.Document)
	}
	if rb.ID != "ssh-hardening" || len(rb.Steps) == 0 {
		t.Fatalf("document = %+v", rb)
	}
	if err := runbook.Validate(rb); err != nil {
		t.Fatalf("the document script_show returned does not validate: %v", err)
	}

	// A custom runbook in the user directory: custom=true, source=user, and
	// kind may be left out.
	custom := runbook.Runbook{Schema: 1, ID: "my-flow", Title: "mine", Steps: rb.Steps[:1]}
	if _, err := runbook.Save(custom); err != nil {
		t.Fatalf("runbook.Save: %v", err)
	}
	v = showScript(t, s, map[string]any{"id": "my-flow"})
	if v.Kind != "runbook" || v.Source != "user" || !v.Custom {
		t.Fatalf("custom runbook meta = %+v", v)
	}
	if !strings.Contains(string(v.Document), `"my-flow"`) {
		t.Fatalf("document = %s", v.Document)
	}

	// Embedded pack and profile.
	v = showScript(t, s, map[string]any{"id": "ssh-baseline", "kind": "pack"})
	if v.Kind != "pack" || v.Source != "embedded" || v.Custom {
		t.Fatalf("embedded pack meta = %+v", v)
	}
	var pk checks.Pack
	if err := json.Unmarshal(v.Document, &pk); err != nil || pk.ID != "ssh-baseline" || len(pk.Checks) == 0 {
		t.Fatalf("pack document = %+v (%v)", pk, err)
	}
	v = showScript(t, s, map[string]any{"id": "dengbao-l3", "kind": "profile"})
	if v.Kind != "profile" || v.Source != "embedded" {
		t.Fatalf("embedded profile meta = %+v", v)
	}
	var pf checks.Profile
	if err := json.Unmarshal(v.Document, &pf); err != nil || len(pf.Packs) == 0 {
		t.Fatalf("profile document = %+v (%v)", pf, err)
	}

	// Refusals: missing id, unknown kind, unknown document.
	if r := s.dispatch(ctx, proto.Request{Op: proto.OpScriptShow}); r.Error == nil || r.Error.Code != proto.ErrUsage {
		t.Fatalf("script_show without id = %+v, want usage", r.Error)
	}
	if r := s.dispatch(ctx, proto.Request{Op: proto.OpScriptShow, Args: json.RawMessage(`{"id":"x","kind":"wat"}`)}); r.Error == nil || r.Error.Code != proto.ErrUsage {
		t.Fatalf("script_show with a bad kind = %+v, want usage", r.Error)
	}
	if r := s.dispatch(ctx, proto.Request{Op: proto.OpScriptShow, Args: json.RawMessage(`{"id":"no-such-script","kind":"runbook"}`)}); r.Error == nil || r.Error.Code != proto.ErrConfig {
		t.Fatalf("script_show of an unknown runbook = %+v, want config", r.Error)
	}
	if r := s.dispatch(ctx, proto.Request{Op: proto.OpScriptShow, Args: json.RawMessage(`{"id":"no-such-pack","kind":"pack"}`)}); r.Error == nil || r.Error.Code != proto.ErrConfig {
		t.Fatalf("script_show of an unknown pack = %+v, want config", r.Error)
	}

	// Capability: read, human-only.
	machine := wire.DeviceIdentity{ID: "m1", Kind: wire.DeviceMCP, Caps: allCapsForTest()}
	if perr := s.muxGate(machine, proto.OpScriptShow); perr == nil || perr.Code != proto.ErrBlocked {
		t.Fatalf("script_show for a machine device = %+v, want blocked", perr)
	}
	reader := wire.DeviceIdentity{ID: "d1", Kind: wire.DeviceCLI, Caps: []string{"read"}}
	if perr := s.muxGate(reader, proto.OpScriptShow); perr != nil {
		t.Fatalf("script_show with read = %+v, want allowed", perr)
	}
}
