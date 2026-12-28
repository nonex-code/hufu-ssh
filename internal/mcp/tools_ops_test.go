package mcp_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/nonex-code/hufu-ssh/internal/mcp"
	"github.com/nonex-code/hufu-ssh/internal/opstools"
	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/safeops"
)

const mcpFactsGolden = `## hufu-facts:os
id=ubuntu
version_id=24.04
kernel=6.8
arch=x86_64
## hufu-facts:sshd-ver
OpenSSH_9.6p1
## hufu-facts:sshd-conf
permitrootlogin no
passwordauthentication no
maxauthenticationtries 3
## hufu-facts:sshd-files
600 root /etc/ssh/sshd_config
rc=0
## hufu-facts:pkg
openssh-server 1:9.6p1
## hufu-facts:end
`

func okReply(req proto.Request, stdout string) proto.Response {
	code := 0
	return proto.Response{OK: true, Action: req.Op, Host: req.Host, ExitCode: &code, Stdout: stdout}
}

func isolateHome(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
}

func callTool(t *testing.T, cfg mcp.Config, name string, args map[string]any) (string, bool) {
	t.Helper()
	raw, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	call := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"` + name + `","arguments":` + string(raw) + `}}`
	lines := run(t, cfg, call+"\n")
	if len(lines) != 1 {
		t.Fatalf("expected 1 reply, got %d", len(lines))
	}
	return textOf(t, lines[0]), isError(t, lines[0])
}

func TestFactsGetCollectsThenCaches(t *testing.T) {
	isolateHome(t)
	fa := startFakeAgent(t, func(req proto.Request) proto.Response {
		return okReply(req, mcpFactsGolden)
	})
	text, isErr := callTool(t, mcp.Config{Endpoint: fa.ep}, "facts_get", map[string]any{"host": "web1", "refresh": true})
	if isErr {
		t.Fatalf("facts_get failed: %s", text)
	}
	var got struct {
		OK     bool       `json:"ok"`
		Cached bool       `json:"cached"`
		Facts  factsShape `json:"facts"`
	}
	if err := json.Unmarshal([]byte(text), &got); err != nil {
		t.Fatalf("text is not JSON: %v (%s)", err, text)
	}
	if !got.OK || got.Cached || got.Facts.OS.ID != "ubuntu" || got.Facts.SSHd.ConfigTestRC != 0 {
		t.Fatalf("facts_get = %+v", got)
	}
	if len(fa.requests) != 1 {
		t.Fatalf("requests = %d", len(fa.requests))
	}
	req := fa.requests[0]
	if req.Op != proto.OpExec || req.Source != proto.SourceMCP || req.Tool != "facts_get" {
		t.Fatalf("request = %+v", req)
	}
	if req.Command[0] == "" || !strings.Contains(req.Command[0], "## hufu-facts:") {
		t.Fatalf("collector script missing: %q", req.Command[0])
	}
	// The second call reads the cache and never dials again.
	text, isErr = callTool(t, mcp.Config{Endpoint: fa.ep}, "facts_get", map[string]any{"host": "web1"})
	if isErr {
		t.Fatalf("cached facts_get failed: %s", text)
	}
	if err := json.Unmarshal([]byte(text), &got); err != nil || !got.Cached {
		t.Fatalf("cached = %+v err=%v", got, err)
	}
	if len(fa.requests) != 1 {
		t.Fatalf("a cached read must not call the agent: requests = %d", len(fa.requests))
	}
}

type factsShape struct {
	OS struct {
		ID string `json:"id"`
	} `json:"os"`
	SSHd struct {
		Version      string            `json:"version"`
		Effective    map[string]string `json:"effective"`
		ConfigTestRC int               `json:"config_test_rc"`
	} `json:"sshd"`
}

func TestCheckRunEvaluatesPack(t *testing.T) {
	isolateHome(t)
	fa := startFakeAgent(t, func(req proto.Request) proto.Response {
		return okReply(req, mcpFactsGolden)
	})
	text, isErr := callTool(t, mcp.Config{Endpoint: fa.ep}, "check_run", map[string]any{
		"host": "web1", "pack": "ssh-baseline", "refresh": true,
	})
	if isErr {
		t.Fatalf("check_run failed: %s", text)
	}
	var got struct {
		OK       bool   `json:"ok"`
		Verdict  string `json:"verdict"`
		Pack     string `json:"pack"`
		Packs    []string
		Counts   map[string]int `json:"counts"`
		Findings []struct {
			ID     string `json:"id"`
			Result string `json:"result"`
		} `json:"findings"`
	}
	if err := json.Unmarshal([]byte(text), &got); err != nil {
		t.Fatalf("text is not JSON: %v (%s)", err, text)
	}
	if !got.OK || got.Pack != "ssh-baseline" || got.Verdict != "pass" || got.Counts["pass"] == 0 {
		t.Fatalf("check_run = %+v", got)
	}
	seen := map[string]string{}
	for _, f := range got.Findings {
		seen[f.ID] = f.Result
	}
	if seen["ssh.no-root-login"] != "PASS" {
		t.Fatalf("ssh.no-root-login = %s", seen["ssh.no-root-login"])
	}
	// A profile runs every pack it lists.
	text, isErr = callTool(t, mcp.Config{Endpoint: fa.ep}, "check_run", map[string]any{
		"host": "web1", "profile": "dengbao-l3", "refresh": true,
	})
	if isErr {
		t.Fatalf("profile check_run failed: %s", text)
	}
	if err := json.Unmarshal([]byte(text), &got); err != nil || len(got.Packs) != 2 {
		t.Fatalf("profile packs = %+v err=%v", got.Packs, err)
	}
	// Both or neither: pack and profile together is a usage error.
	_, isErr = callTool(t, mcp.Config{Endpoint: fa.ep}, "check_run", map[string]any{"host": "web1", "pack": "ssh-baseline", "profile": "dengbao-l3"})
	if !isErr {
		t.Fatal("pack+profile together was accepted")
	}
}

func TestCheckRunSeesAFailingHost(t *testing.T) {
	isolateHome(t)
	bad := strings.Replace(mcpFactsGolden, "permitrootlogin no", "permitrootlogin yes", 1)
	fa := startFakeAgent(t, func(req proto.Request) proto.Response {
		return okReply(req, bad)
	})
	text, isErr := callTool(t, mcp.Config{Endpoint: fa.ep}, "check_run", map[string]any{
		"host": "web1", "pack": "ssh-baseline", "refresh": true,
	})
	if isErr {
		t.Fatalf("check_run failed: %s", text)
	}
	var got struct {
		Verdict  string         `json:"verdict"`
		Counts   map[string]int `json:"counts"`
		Findings []struct {
			ID     string `json:"id"`
			Result string `json:"result"`
		} `json:"findings"`
	}
	if err := json.Unmarshal([]byte(text), &got); err != nil {
		t.Fatalf("text is not JSON: %s", text)
	}
	if got.Verdict != "fail" || got.Counts["fail"] == 0 {
		t.Fatalf("verdict = %s counts = %+v", got.Verdict, got.Counts)
	}
	seen := map[string]string{}
	for _, f := range got.Findings {
		seen[f.ID] = f.Result
	}
	if seen["ssh.no-root-login"] != "FAIL" {
		t.Fatalf("ssh.no-root-login = %s", seen["ssh.no-root-login"])
	}
}

func TestRunbookListAndShow(t *testing.T) {
	text, isErr := callTool(t, mcp.Config{}, "runbook_list", map[string]any{})
	if isErr {
		t.Fatalf("runbook_list failed: %s", text)
	}
	var list struct {
		OK       bool `json:"ok"`
		Count    int  `json:"count"`
		Runbooks []struct {
			ID    string `json:"id"`
			Steps int    `json:"steps"`
		} `json:"runbooks"`
	}
	if err := json.Unmarshal([]byte(text), &list); err != nil {
		t.Fatalf("text is not JSON: %s", text)
	}
	found := false
	for _, r := range list.Runbooks {
		if r.ID == "openssh-upgrade" {
			found = true
		}
	}
	if !found || list.Count == 0 {
		t.Fatalf("list = %+v", list)
	}
	text, isErr = callTool(t, mcp.Config{}, "runbook_show", map[string]any{"id": "openssh-upgrade"})
	if isErr {
		t.Fatalf("runbook_show failed: %s", text)
	}
	if !strings.Contains(text, "ssh_safe_package") || !strings.Contains(text, `"steps"`) {
		t.Fatalf("show = %s", text)
	}
	_, isErr = callTool(t, mcp.Config{}, "runbook_show", map[string]any{"id": "nope"})
	if !isErr {
		t.Fatal("unknown runbook id was accepted")
	}
}

func TestRunbookRunDefaultsToDryRun(t *testing.T) {
	isolateHome(t)
	fa := startFakeAgent(t, func(req proto.Request) proto.Response {
		if strings.Contains(req.Command[0], "## hufu-facts:") {
			return okReply(req, mcpFactsGolden)
		}
		return okReply(req, "guard verdict\n")
	})
	text, isErr := callTool(t, mcp.Config{Endpoint: fa.ep}, "runbook_run", map[string]any{
		"host": "web1", "runbook": "openssh-upgrade",
	})
	if isErr {
		t.Fatalf("dry runbook_run failed: %s", text)
	}
	var rep struct {
		DryRun bool   `json:"dry_run"`
		Result string `json:"result"`
		Steps  []struct {
			Kind  string `json:"kind"`
			State string `json:"state"`
		} `json:"steps"`
	}
	if err := json.Unmarshal([]byte(text), &rep); err != nil {
		t.Fatalf("text is not JSON: %s", text)
	}
	if !rep.DryRun || rep.Result != "ok" || len(rep.Steps) != 5 {
		t.Fatalf("report = %+v", rep)
	}
	for _, r := range fa.requests {
		if r.RequireApproval {
			t.Fatalf("the default dry run must never ask for approval: %+v", r)
		}
		if r.Source != proto.SourceMCP {
			t.Fatalf("request source = %q", r.Source)
		}
	}

	// dry_run=false sends the real scripts with RequireApproval. The runbook
	// declares no ai, so the MCP process's default participation (ask, the
	// same reader the AI uses) would refuse it; allow lets it run as before.
	if err := opstools.SetAIParticipation("allow"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = opstools.SetAIParticipation("") })
	fa2 := startFakeAgent(t, func(req proto.Request) proto.Response {
		if strings.Contains(req.Command[0], "## hufu-facts:") {
			return okReply(req, mcpFactsGolden)
		}
		return okReply(req, "active\n")
	})
	text, isErr = callTool(t, mcp.Config{Endpoint: fa2.ep}, "runbook_run", map[string]any{
		"host": "web1", "runbook": "openssh-upgrade", "dry_run": false,
	})
	if isErr {
		t.Fatalf("real runbook_run failed: %s", text)
	}
	approvals := 0
	for _, r := range fa2.requests {
		if r.RequireApproval {
			approvals++
		}
	}
	if approvals < 2 {
		t.Fatalf("expected the changing steps to require approval, got %d of %d requests", approvals, len(fa2.requests))
	}
}

// Acceptance: the MCP side sends the same Linux guard prefix as the AI and CLI
// sides, on both the dry-run and the real path.
func TestSafeToolsCarryLinuxGuard(t *testing.T) {
	fa := startFakeAgent(t, func(req proto.Request) proto.Response {
		return okReply(req, "guard ok\n")
	})
	text, isErr := callTool(t, mcp.Config{Endpoint: fa.ep}, "ssh_safe_write", map[string]any{
		"host": "web1", "path": "/tmp/app.conf", "content": "x=1",
	})
	if isErr {
		t.Fatalf("dry ssh_safe_write failed: %s", text)
	}
	if len(fa.requests) != 1 {
		t.Fatalf("requests = %d", len(fa.requests))
	}
	dry := fa.requests[0]
	if !strings.HasPrefix(dry.Command[0], safeops.LinuxGuard) {
		t.Fatalf("dry-run script has no Linux guard: %q", dry.Command[0])
	}
	if dry.RequireApproval || strings.Contains(dry.Command[0], "mktemp") {
		t.Fatalf("dry run = %+v", dry)
	}
	text, isErr = callTool(t, mcp.Config{Endpoint: fa.ep}, "ssh_safe_write", map[string]any{
		"host": "web1", "path": "/tmp/app.conf", "content": "x=1", "confirm": true, "dry_run": false,
	})
	if isErr {
		t.Fatalf("real ssh_safe_write failed: %s", text)
	}
	if len(fa.requests) != 2 {
		t.Fatalf("requests = %d", len(fa.requests))
	}
	real := fa.requests[1]
	if !strings.HasPrefix(real.Command[0], safeops.LinuxGuard) || !strings.Contains(real.Command[0], "mktemp") {
		t.Fatalf("real script = %q", real.Command[0])
	}
	if !real.RequireApproval {
		t.Fatal("a real safe call must carry RequireApproval")
	}
}

// The MCP face reads the same participation gate as the in-app AI: under the
// default ask a runbook_run with dry_run=false is refused and nothing reaches
// the host; the dry run still works.
func TestRunbookRunRefusedUnderAsk(t *testing.T) {
	isolateHome(t)
	if err := opstools.SetAIParticipation(""); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = opstools.SetAIParticipation("") })
	fa := startFakeAgent(t, func(req proto.Request) proto.Response {
		if strings.Contains(req.Command[0], "## hufu-facts:") {
			return okReply(req, mcpFactsGolden)
		}
		return okReply(req, "guard verdict\n")
	})
	text, isErr := callTool(t, mcp.Config{Endpoint: fa.ep}, "runbook_run", map[string]any{
		"host": "web1", "runbook": "openssh-upgrade", "dry_run": false,
	})
	if !isErr {
		t.Fatalf("dry_run=false under ask was accepted: %s", text)
	}
	if !strings.Contains(text, "ask") {
		t.Fatalf("the refusal does not explain the mode: %s", text)
	}
	if len(fa.requests) != 0 {
		t.Fatalf("the refusal sent requests: %+v", fa.requests)
	}
	if text, isErr := callTool(t, mcp.Config{Endpoint: fa.ep}, "runbook_run", map[string]any{
		"host": "web1", "runbook": "openssh-upgrade",
	}); isErr {
		t.Fatalf("dry runbook_run under ask failed: %s", text)
	}
}

// The MCP runbook_run description must not promise execution from dry_run=false
// alone: the default participation (ask) refuses it until the host allows it.
// The full description lives behind hufu_op op "help" now, not in tools/list.
func TestMCPRunbookRunDescriptionMentionsParticipation(t *testing.T) {
	text, isErr := callTool(t, mcp.Config{}, "hufu_op", map[string]any{
		"op":   "help",
		"args": map[string]any{"name": "runbook_run"},
	})
	if isErr {
		t.Fatalf("hufu_op help runbook_run failed: %s", text)
	}
	var help struct {
		Name        string `json:"name"`
		Description string `json:"description"`
	}
	if err := json.Unmarshal([]byte(text), &help); err != nil {
		t.Fatalf("help is not JSON: %v (%s)", err, text)
	}
	if help.Name != "runbook_run" {
		t.Fatalf("help name = %q", help.Name)
	}
	desc := strings.ToLower(help.Description)
	for _, want := range []string{"participation", "ask", "refused"} {
		if !strings.Contains(desc, want) {
			t.Errorf("runbook_run description is missing %q: %s", want, help.Description)
		}
	}
}

// The MCP face follows the same three states through opstools.SetAIParticipation
// (what the mcpcmd process installs from HUFU_AI_PARTICIPATION): allow lets
// dry_run=false run with approvals, ask refuses it and allows the dry run,
// deny refuses both.
func TestRunbookRunFollowsParticipationStates(t *testing.T) {
	isolateHome(t)
	handler := func(req proto.Request) proto.Response {
		if strings.Contains(req.Command[0], "## hufu-facts:") {
			return okReply(req, mcpFactsGolden)
		}
		return okReply(req, "guard verdict\n")
	}
	cases := []struct {
		mode    string
		dryRun  bool
		wantErr bool
	}{
		{"allow", false, false},
		{"ask", false, true},
		{"ask", true, false},
		{"deny", false, true},
		{"deny", true, true},
	}
	for _, c := range cases {
		if err := opstools.SetAIParticipation(c.mode); err != nil {
			t.Fatalf("SetAIParticipation(%q): %v", c.mode, err)
		}
		t.Cleanup(func() { _ = opstools.SetAIParticipation("") })
		fa := startFakeAgent(t, handler)
		text, isErr := callTool(t, mcp.Config{Endpoint: fa.ep}, "runbook_run", map[string]any{
			"host": "web1", "runbook": "openssh-upgrade", "dry_run": c.dryRun,
		})
		if isErr != c.wantErr {
			t.Errorf("mode %s dry_run=%v: isError = %v, want %v (%s)", c.mode, c.dryRun, isErr, c.wantErr, text)
		}
		if c.wantErr {
			if len(fa.requests) != 0 {
				t.Errorf("mode %s dry_run=%v: a refused call sent %d requests", c.mode, c.dryRun, len(fa.requests))
			}
			continue
		}
		if c.dryRun {
			for _, r := range fa.requests {
				if r.RequireApproval {
					t.Errorf("mode %s dry ran with approval: %+v", c.mode, r)
				}
			}
		} else {
			approvals := 0
			for _, r := range fa.requests {
				if r.RequireApproval {
					approvals++
				}
			}
			if approvals == 0 {
				t.Errorf("mode %s real run asked for no approval: %+v", c.mode, fa.requests)
			}
		}
	}
}
