package daemon_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/config"
	"github.com/nonex-code/hufu-ssh/internal/daemon"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

func waitResp(t *testing.T, done <-chan proto.Response, what string) proto.Response {
	t.Helper()
	select {
	case resp := <-done:
		return resp
	case <-time.After(5 * time.Second):
		t.Fatalf("%s never returned", what)
		return proto.Response{}
	}
}

// 「允许 AI 操作」off refuses every host-scoped AI/MCP request with the message
// the model reads word for word, while human requests keep working.
func TestAIHostDeniedRefusesModelRequests(t *testing.T) {
	h := newHarnessCfg(t, harnessCfg{hostAI: "deny"})
	const want = "AI 不允许操作主机 local（服务器管理里「允许 AI 操作」已关闭）"

	requests := []proto.Request{
		{Op: proto.OpExec, Host: "local", Command: []string{"echo", "hi"}},
		{Op: proto.OpUpload, Host: "local", Local: "/tmp/a", Remote: "/tmp/b"},
		{Op: proto.OpDownload, Host: "local", Local: "/tmp/a", Remote: "/tmp/b"},
		{Op: proto.OpPing, Host: "local"},
		{Op: proto.OpHealth, Host: "local"},
		{Op: proto.OpSample, Host: "local"},
		{Op: proto.OpMonitorHistory, Host: "local"},
	}
	for _, source := range []string{proto.SourceAI, proto.SourceMCP} {
		for _, base := range requests {
			req := base
			req.Source = source
			resp := h.call(t, req)
			if resp.Error == nil || resp.Error.Code != proto.ErrBlocked {
				t.Errorf("%s %s: expected blocked, got %+v", source, req.Op, resp.Error)
				continue
			}
			if resp.Error.Message != want {
				t.Errorf("%s %s: message = %q, want %q", source, req.Op, resp.Error.Message, want)
			}
		}
		// monitor_purge is admin and human-only: a model is refused by the
		// capability table before any host policy is asked (W8-B2).
		purge := h.call(t, proto.Request{Source: source, Op: proto.OpMonitorPurge, Host: "local"})
		if purge.Error == nil || purge.Error.Code != proto.ErrBlocked || !strings.Contains(purge.Error.Message, "admin") {
			t.Errorf("%s monitor_purge = %+v, want blocked for the missing admin capability", source, purge.Error)
		}
	}

	// The switches cover AI/MCP only: a human (CLI or GUI) still runs.
	for _, source := range []string{"", proto.SourceCLI, proto.SourceGUI} {
		resp := h.call(t, proto.Request{
			Source: source, Op: proto.OpExec, Host: "local", Command: []string{"echo", "hi"},
		})
		if resp.Error != nil || resp.Stdout != "hello\n" {
			t.Errorf("source %q on a host with ai=deny: %+v", source, resp)
		}
	}

	// Refusals land in the audit trail with the AI actor.
	data, err := os.ReadFile(filepath.Join(h.cfg.Dir, "audit.log"))
	if err != nil {
		t.Fatal(err)
	}
	audit := string(data)
	for _, wantPart := range []string{`"source":"ai"`, `"actor":"ai"`, `"error_code":"blocked"`, `"host":"local"`} {
		if !strings.Contains(audit, wantPart) {
			t.Fatalf("audit trail is missing %s: %s", wantPart, audit)
		}
	}
}

// 「AI 连接时需要确认」asks once, opens a lease for the window and lets the
// next AI/MCP request through without asking again.
func TestAIHostConfirmPromptsOncePerWindow(t *testing.T) {
	h := newHarnessCfg(t, harnessCfg{
		hostAIConfirm: true,
		aiApproval:    "auto",
		approvalAfter: "2s",
	})
	ui := attachUI(t, h.ep)

	// A human request never hits the AI confirmation gate.
	if resp := h.call(t, proto.Request{
		Source: proto.SourceCLI, Op: proto.OpExec, Host: "local", Command: []string{"echo", "hi"},
	}); resp.Error != nil || resp.Stdout != "hello\n" {
		t.Fatalf("human exec on a confirm host: %+v", resp)
	}

	done := make(chan proto.Response, 1)
	go func() {
		done <- h.call(t, proto.Request{
			Source: proto.SourceAI, Op: proto.OpExec, Host: "local", Command: []string{"echo", "hi"},
		})
	}()
	ev := ui.nextEvent(t)
	if ev.Type != proto.EventApprovalRequest || ev.Approval == nil {
		t.Fatalf("expected an AI connection approval, got %+v", ev)
	}
	ap := ev.Approval
	if ap.Host != "local" || ap.Source != proto.SourceAI || ap.Op != proto.OpExec {
		t.Fatalf("approval payload = %+v", ap)
	}
	const wantReason = "AI 请求连接 local，需要确认（确认后 15 分钟内不再询问）"
	if ap.Reason != wantReason {
		t.Fatalf("approval reason = %q, want %q", ap.Reason, wantReason)
	}
	if ap.TimeoutS <= 0 {
		t.Fatalf("timeout not advertised: %+v", ap)
	}
	ui.decide(t, ap.ID, true)

	resp := waitResp(t, done, "first AI exec")
	if resp.Error != nil || resp.Stdout != "hello\n" {
		t.Fatalf("first AI exec after approval: %+v", resp)
	}
	if closed := ui.nextEvent(t); closed.Type != proto.EventApprovalClosed || closed.ID != ap.ID {
		t.Fatalf("expected the approval to close, got %+v", closed)
	}

	// Inside the window the next model request (MCP shares the lease) runs
	// straight through: nobody is asked.
	second := h.call(t, proto.Request{
		Source: proto.SourceMCP, Op: proto.OpExec, Host: "local", Command: []string{"echo", "again"},
	})
	if second.Error != nil || second.Stdout != "hello\n" {
		t.Fatalf("second AI request inside the window should not ask again: %+v", second)
	}

	// Opening the lease is audited.
	data, err := os.ReadFile(filepath.Join(h.cfg.Dir, "audit.log"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "AI 确认空窗期开启 local 15 分钟") {
		t.Fatalf("audit trail has no lease opening: %s", data)
	}
}

// A denied confirmation refuses the request, grants no lease, and the next
// request is asked again.
func TestAIHostConfirmDeniedGrantsNoLease(t *testing.T) {
	h := newHarnessCfg(t, harnessCfg{
		hostAIConfirm: true,
		aiApproval:    "auto",
		approvalAfter: "10s",
	})
	ui := attachUI(t, h.ep)
	ping := func() <-chan proto.Response {
		done := make(chan proto.Response, 1)
		go func() {
			done <- h.call(t, proto.Request{Source: proto.SourceAI, Op: proto.OpPing, Host: "local"})
		}()
		return done
	}

	done := ping()
	ev := ui.nextEvent(t)
	if ev.Approval == nil {
		t.Fatalf("expected an approval request, got %+v", ev)
	}
	ui.decide(t, ev.Approval.ID, false)
	resp := waitResp(t, done, "denied ping")
	if resp.Error == nil || resp.Error.Code != proto.ErrApprovalDenied || resp.Approval != "denied" {
		t.Fatalf("denied confirmation = %+v", resp)
	}

	data, err := os.ReadFile(filepath.Join(h.cfg.Dir, "audit.log"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"error_code":"approval_denied"`) {
		t.Fatalf("audit trail does not record the denied confirmation: %s", data)
	}
	if closed := ui.nextEvent(t); closed.Type != proto.EventApprovalClosed {
		t.Fatalf("expected the denial to close, got %+v", closed)
	}

	// No lease from a denial: the next request asks again, and a yes lets it run.
	done = ping()
	ev = ui.nextEvent(t)
	if ev.Approval == nil {
		t.Fatalf("expected a fresh approval after a denial, got %+v", ev)
	}
	ui.decide(t, ev.Approval.ID, true)
	resp = waitResp(t, done, "second ping")
	if resp.Error != nil {
		t.Fatalf("ping after approval: %+v", resp)
	}
}

// The lease expires at the end of the host's confirmation window: the next AI
// request after it is asked again.
func TestAIHostConfirmWindowExpires(t *testing.T) {
	h := newHarnessCfg(t, harnessCfg{
		hostAIConfirm:     true,
		aiApproval:        "auto",
		approvalAfter:     "10s",
		hostConfirmWindow: "1s",
	})
	ui := attachUI(t, h.ep)
	exec := func() <-chan proto.Response {
		done := make(chan proto.Response, 1)
		go func() {
			done <- h.call(t, proto.Request{
				Source: proto.SourceAI, Op: proto.OpExec, Host: "local", Command: []string{"echo", "hi"},
			})
		}()
		return done
	}

	done := exec()
	ev := ui.nextEvent(t)
	if ev.Approval == nil {
		t.Fatalf("expected an approval request, got %+v", ev)
	}
	if !strings.Contains(ev.Approval.Reason, "确认后 1 秒内不再询问") {
		t.Fatalf("approval reason does not use the host's window: %q", ev.Approval.Reason)
	}
	ui.decide(t, ev.Approval.ID, true)
	resp := waitResp(t, done, "first exec")
	if resp.Error != nil {
		t.Fatalf("first exec: %+v", resp)
	}
	if closed := ui.nextEvent(t); closed.Type != proto.EventApprovalClosed {
		t.Fatalf("expected the approval to close, got %+v", closed)
	}

	time.Sleep(1200 * time.Millisecond)

	done = exec()
	ev = ui.nextEvent(t)
	if ev.Type != proto.EventApprovalRequest || ev.Approval == nil {
		t.Fatalf("expected a fresh approval after the window expired, got %+v", ev)
	}
	ui.decide(t, ev.Approval.ID, true)
	if resp := waitResp(t, done, "second exec"); resp.Error != nil {
		t.Fatalf("second exec: %+v", resp)
	}
}

// Changing the host's AI settings in the live catalogue drops its lease: the
// next AI request must confirm under the new window.
func TestAIHostConfigChangeDropsLease(t *testing.T) {
	h := newHarnessCfg(t, harnessCfg{
		hostAIConfirm: true,
		aiApproval:    "auto",
		approvalAfter: "10s",
	})
	ui := attachUI(t, h.ep)

	done := make(chan proto.Response, 1)
	go func() {
		done <- h.call(t, proto.Request{
			Source: proto.SourceAI, Op: proto.OpExec, Host: "local", Command: []string{"echo", "hi"},
		})
	}()
	ev := ui.nextEvent(t)
	if ev.Approval == nil {
		t.Fatalf("expected an approval request, got %+v", ev)
	}
	ui.decide(t, ev.Approval.ID, true)
	if resp := waitResp(t, done, "first exec"); resp.Error != nil {
		t.Fatalf("first exec: %+v", resp)
	}
	if closed := ui.nextEvent(t); closed.Type != proto.EventApprovalClosed {
		t.Fatalf("expected the approval to close, got %+v", closed)
	}

	// Save a new catalogue with a different window: the old yes must not carry.
	next := *h.cfg
	next.Hosts = map[string]*config.Host{}
	for alias, host := range h.cfg.Hosts {
		cp := *host
		next.Hosts[alias] = &cp
	}
	next.Hosts["local"].AIConfirmWindow = config.Duration(5 * time.Minute)
	h.srv.SetConfig(&next)

	done = make(chan proto.Response, 1)
	go func() {
		done <- h.call(t, proto.Request{
			Source: proto.SourceAI, Op: proto.OpExec, Host: "local", Command: []string{"echo", "again"},
		})
	}()
	ev = ui.nextEvent(t)
	if ev.Type != proto.EventApprovalRequest || ev.Approval == nil {
		t.Fatalf("expected a fresh approval after the host's window changed, got %+v", ev)
	}
	if !strings.Contains(ev.Approval.Reason, "确认后 5 分钟内不再询问") {
		t.Fatalf("approval reason does not use the new window: %q", ev.Approval.Reason)
	}
	ui.decide(t, ev.Approval.ID, false)
	if resp := waitResp(t, done, "second exec"); resp.Error == nil || resp.Error.Code != proto.ErrApprovalDenied {
		t.Fatalf("expected approval_denied, got %+v", resp)
	}
}

// OpHosts hides hosts whose「允许 AI 操作」is off from AI/MCP, while human
// callers still list the whole catalogue. The HostInfo AI fields are the
// effective values a front end renders.
func TestOpHostsFiltersDeniedHostsForAI(t *testing.T) {
	cfgJSON := `{
	  "defaults": {"timeout": "5s", "policy": {"enabled": []}},
	  "hosts": {
	    "dev":  {"addr": "10.0.0.5:22", "user": "deploy", "auth": {"type": "key", "key": "/k"}, "host_key": "tofu"},
	    "prod": {"addr": "10.0.0.6:22", "user": "deploy", "auth": {"type": "key", "key": "/k"}, "host_key": "tofu", "ai": "deny"},
	    "ask":  {"addr": "10.0.0.7:22", "user": "deploy", "auth": {"type": "key", "key": "/k"}, "host_key": "tofu",
	             "ai_confirm": true, "ai_confirm_window": "5m"}
	  }
	}`
	_, ep := startDaemonFor(t, cfgJSON, t.TempDir(), daemon.Options{})

	aliases := func(hosts []proto.HostInfo) []string {
		out := make([]string, 0, len(hosts))
		for _, h := range hosts {
			out = append(out, h.Alias)
		}
		return out
	}
	byAlias := func(hosts []proto.HostInfo) map[string]proto.HostInfo {
		out := map[string]proto.HostInfo{}
		for _, h := range hosts {
			out[h.Alias] = h
		}
		return out
	}

	for _, source := range []string{proto.SourceAI, proto.SourceMCP} {
		resp := call(t, ep, proto.Request{Op: proto.OpHosts, Source: source})
		if resp.Error != nil {
			t.Fatalf("%s OpHosts: %+v", source, resp.Error)
		}
		got := aliases(resp.Hosts)
		if len(got) != 2 || got[0] != "ask" || got[1] != "dev" {
			t.Fatalf("%s OpHosts aliases = %v, want [ask dev] (prod is denied)", source, got)
		}
		m := byAlias(resp.Hosts)
		if h := m["dev"]; h.AI != config.HostAIAllow || h.AIConfirm || h.AIConfirmWindow != 900 {
			t.Errorf("%s dev HostInfo AI fields = %+v, want allow / no confirm / 900s", source, h)
		}
		if h := m["ask"]; h.AI != config.HostAIAllow || !h.AIConfirm || h.AIConfirmWindow != 300 {
			t.Errorf("%s ask HostInfo AI fields = %+v, want allow / confirm / 300s", source, h)
		}
	}

	for _, source := range []string{"", proto.SourceCLI, proto.SourceGUI} {
		resp := call(t, ep, proto.Request{Op: proto.OpHosts, Source: source})
		if resp.Error != nil {
			t.Fatalf("%q OpHosts: %+v", source, resp.Error)
		}
		got := aliases(resp.Hosts)
		if len(got) != 3 || got[0] != "ask" || got[1] != "dev" || got[2] != "prod" {
			t.Fatalf("%q OpHosts aliases = %v, want [ask dev prod] (humans see every host)", source, got)
		}
		if h := byAlias(resp.Hosts)["prod"]; h.AI != config.HostAIDeny || h.AIConfirm || h.AIConfirmWindow != 900 {
			t.Errorf("%q prod HostInfo AI fields = %+v, want deny / no confirm / 900s", source, h)
		}
	}
}

// OpHosts also trims the cluster view for AI/MCP: a host with「允许 AI 操作」
// off must not surface as a member, declared member or role, and a cluster
// left with no visible member disappears. Humans keep the full view.
func TestOpHostsClustersHideDeniedHostsFromAI(t *testing.T) {
	cfgJSON := `{
	  "defaults": {"timeout": "5s", "policy": {"enabled": []}},
	  "hosts": {
	    "dev":  {"addr": "10.0.0.5:22", "user": "deploy", "auth": {"type": "key", "key": "/k"}, "host_key": "tofu", "group": "web"},
	    "prod": {"addr": "10.0.0.6:22", "user": "deploy", "auth": {"type": "key", "key": "/k"}, "host_key": "tofu", "ai": "deny", "group": "be"},
	    "ops":  {"addr": "10.0.0.7:22", "user": "deploy", "auth": {"type": "key", "key": "/k"}, "host_key": "tofu", "group": "be"}
	  },
	  "clusters": {
	    "mixed":    {"members": ["dev", "prod"], "roles": {"dev": "primary", "prod": "replica"}},
	    "onlydeny": {"members": ["prod"]},
	    "bygroup":  {"group": "be"}
	  }
	}`
	_, ep := startDaemonFor(t, cfgJSON, t.TempDir(), daemon.Options{})

	byName := func(clusters []proto.ClusterInfo) map[string]proto.ClusterInfo {
		out := map[string]proto.ClusterInfo{}
		for _, cl := range clusters {
			out[cl.Name] = cl
		}
		return out
	}

	for _, source := range []string{proto.SourceAI, proto.SourceMCP} {
		resp := call(t, ep, proto.Request{Op: proto.OpHosts, Source: source})
		if resp.Error != nil {
			t.Fatalf("%s OpHosts: %+v", source, resp.Error)
		}
		raw, err := json.Marshal(resp)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(raw), "prod") {
			t.Fatalf("%s OpHosts still mentions the denied host anywhere: %s", source, raw)
		}
		if len(resp.Clusters) != 2 {
			t.Fatalf("%s clusters = %+v, want mixed and bygroup only (onlydeny has no visible member)", source, resp.Clusters)
		}
		m := byName(resp.Clusters)
		mixed, ok := m["mixed"]
		if !ok {
			t.Fatalf("%s: cluster mixed missing: %+v", source, resp.Clusters)
		}
		if want := []string{"dev"}; !slices.Equal(mixed.Members, want) {
			t.Errorf("%s mixed members = %v, want %v", source, mixed.Members, want)
		}
		if want := []string{"dev"}; !slices.Equal(mixed.Declared, want) {
			t.Errorf("%s mixed declared = %v, want %v", source, mixed.Declared, want)
		}
		if len(mixed.Roles) != 1 || mixed.Roles["dev"] != "primary" {
			t.Errorf("%s mixed roles = %v, want only dev=primary", source, mixed.Roles)
		}
		bygroup, ok := m["bygroup"]
		if !ok {
			t.Fatalf("%s: cluster bygroup missing: %+v", source, resp.Clusters)
		}
		if want := []string{"ops"}; !slices.Equal(bygroup.Members, want) {
			t.Errorf("%s bygroup members = %v, want %v (selector match minus the denied host)", source, bygroup.Members, want)
		}
		if len(bygroup.Declared) != 0 {
			t.Errorf("%s bygroup declared = %v, want none", source, bygroup.Declared)
		}
	}

	// Humans keep the full cluster view.
	resp := call(t, ep, proto.Request{Op: proto.OpHosts, Source: proto.SourceCLI})
	if resp.Error != nil {
		t.Fatalf("cli OpHosts: %+v", resp.Error)
	}
	if len(resp.Clusters) != 3 {
		t.Fatalf("cli clusters = %+v, want all 3", resp.Clusters)
	}
	m := byName(resp.Clusters)
	if want := []string{"dev", "prod"}; !slices.Equal(m["mixed"].Members, want) {
		t.Errorf("cli mixed members = %v, want %v", m["mixed"].Members, want)
	}
	if want := []string{"dev", "prod"}; !slices.Equal(m["mixed"].Declared, want) {
		t.Errorf("cli mixed declared = %v, want %v", m["mixed"].Declared, want)
	}
	if m["mixed"].Roles["prod"] != "replica" {
		t.Errorf("cli mixed roles = %v, want prod=replica", m["mixed"].Roles)
	}
	if want := []string{"prod"}; !slices.Equal(m["onlydeny"].Members, want) {
		t.Errorf("cli onlydeny members = %v, want %v", m["onlydeny"].Members, want)
	}
	if want := []string{"ops", "prod"}; !slices.Equal(m["bygroup"].Members, want) {
		t.Errorf("cli bygroup members = %v, want %v", m["bygroup"].Members, want)
	}
}
