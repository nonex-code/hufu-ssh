package ai

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/facts"
	"github.com/nonex-code/hufu-ssh/internal/ipc"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// aiFactsFixture is the same facts-collector shape the MCP tests use: enough
// markers for facts.Parse to produce an OS fact and an sshd effective config
// that the ssh-baseline pack can evaluate.
const aiFactsFixture = `## hufu-facts:os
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

// isolateAIHome keeps the facts cache and the runbook/pack lookup away from
// the real user's ~/.hufu-ssh.
func isolateAIHome(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
}

func TestOpsToolsAreRegistered(t *testing.T) {
	names := map[string]bool{}
	callables := opsToolProvider(ipc.Endpoint{})
	for _, c := range callables {
		names[c.Name()] = true
	}
	for _, want := range []string{"facts_get", "check_run", "runbook_list", "runbook_show", "runbook_run"} {
		if !names[want] {
			t.Fatalf("missing %s", want)
		}
	}
	if len(names) != 5 || len(callables) != 5 {
		t.Fatalf("ops provider has %d names in %d callables: %v", len(names), len(callables), names)
	}
	// RegisteredToolNames now exposes the operations tools to the engine too,
	// and every name appears exactly once in the merged callable list.
	registered := RegisteredToolNames(ipc.Endpoint{})
	seen := map[string]int{}
	for _, n := range registered {
		seen[n]++
		if seen[n] > 1 {
			t.Fatalf("tool %q registered %d times", n, seen[n])
		}
	}
	for want := range names {
		if seen[want] != 1 {
			t.Fatalf("%s registered %d times in RegisteredToolNames", want, seen[want])
		}
	}
	merged := MergeTools(nil, ipc.Endpoint{})
	mergedSeen := map[string]int{}
	for _, c := range merged {
		mergedSeen[c.Name()]++
		if mergedSeen[c.Name()] > 1 {
			t.Fatalf("merged callable list has %q twice", c.Name())
		}
	}
	if len(merged) != len(registered) {
		t.Fatalf("MergeTools gave %d callables, RegisteredToolNames %d", len(merged), len(registered))
	}
}

// facts_get over the AI path: tagged Source=ai, tool=facts_get, no approval,
// the collector command exactly as internal/facts exports it, and the second
// call served from the cache without dialling again.
func TestFactsGetUsesAIChannelAndCaches(t *testing.T) {
	isolateAIHome(t)
	ep, requests := containerAgent(t, func(req proto.Request) proto.Response {
		return execOK(aiFactsFixture)
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	text, err := (&aiFactsGetCallable{ep: ep}).Run(ctx, nil, `{"host":"web1"}`)
	if err != nil {
		t.Fatalf("facts_get: %v", err)
	}
	var got struct {
		OK     bool `json:"ok"`
		Cached bool `json:"cached"`
		Facts  struct {
			OS struct {
				ID string `json:"id"`
			} `json:"os"`
		} `json:"facts"`
	}
	if err := json.Unmarshal([]byte(text), &got); err != nil {
		t.Fatalf("facts_get is not JSON: %v (%s)", err, text)
	}
	if !got.OK || got.Cached || got.Facts.OS.ID != "ubuntu" {
		t.Fatalf("facts_get = %+v (%s)", got, text)
	}
	reqs := requests()
	if len(reqs) != 1 {
		t.Fatalf("requests = %d, want 1", len(reqs))
	}
	req := reqs[0]
	if req.Op != proto.OpExec || req.Source != proto.SourceAI || req.Tool != "facts_get" {
		t.Fatalf("request = %+v", req)
	}
	if req.RequireApproval {
		t.Fatalf("a facts read must not ask for approval: %+v", req)
	}
	if len(req.Command) != 1 || req.Command[0] != facts.CollectCommand {
		t.Fatalf("collector command = %q", req.Command)
	}

	// Second call: the cache answers, nothing is sent.
	text, err = (&aiFactsGetCallable{ep: ep}).Run(ctx, nil, `{"host":"web1"}`)
	if err != nil {
		t.Fatalf("cached facts_get: %v", err)
	}
	if err := json.Unmarshal([]byte(text), &got); err != nil {
		t.Fatalf("cached facts_get is not JSON: %v (%s)", err, text)
	}
	if !got.Cached {
		t.Fatalf("second facts_get was not cached: %s", text)
	}
	if n := len(requests()); n != 1 {
		t.Fatalf("a cached read sent %d requests, want 1 total", n)
	}
}

func TestCheckRunOverAI(t *testing.T) {
	isolateAIHome(t)
	ep, requests := containerAgent(t, func(req proto.Request) proto.Response {
		return execOK(aiFactsFixture)
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	text, err := (&aiCheckRunCallable{ep: ep}).Run(ctx, nil, `{"host":"web1","pack":"ssh-baseline","refresh":true}`)
	if err != nil {
		t.Fatalf("check_run: %v", err)
	}
	var got struct {
		OK       bool           `json:"ok"`
		Verdict  string         `json:"verdict"`
		Pack     string         `json:"pack"`
		Counts   map[string]int `json:"counts"`
		Findings []struct {
			ID     string `json:"id"`
			Result string `json:"result"`
		} `json:"findings"`
	}
	if err := json.Unmarshal([]byte(text), &got); err != nil {
		t.Fatalf("check_run is not JSON: %v (%s)", err, text)
	}
	if !got.OK || got.Pack != "ssh-baseline" || got.Verdict != "pass" || got.Counts["pass"] == 0 {
		t.Fatalf("check_run = %+v (%s)", got, text)
	}
	found := false
	for _, f := range got.Findings {
		if f.ID == "ssh.no-root-login" && f.Result == "PASS" {
			found = true
		}
	}
	if !found {
		t.Fatalf("ssh.no-root-login PASS missing: %+v", got.Findings)
	}
	for _, r := range requests() {
		if r.RequireApproval {
			t.Fatalf("check_run must not ask for approval: %+v", r)
		}
		if r.Source != proto.SourceAI {
			t.Fatalf("source = %q", r.Source)
		}
	}
	// pack and profile together is a usage error.
	if _, err := (&aiCheckRunCallable{ep: ep}).Run(ctx, nil, `{"host":"web1","pack":"ssh-baseline","profile":"dengbao-l3"}`); err == nil {
		t.Fatal("pack+profile together was accepted")
	}
}

func TestRunbookListAndShowOverAI(t *testing.T) {
	isolateAIHome(t)
	ep := ipc.Endpoint{}
	ctx := context.Background()

	text, err := (&aiRunbookListCallable{ep: ep}).Run(ctx, nil, `{}`)
	if err != nil {
		t.Fatalf("runbook_list: %v", err)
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
		t.Fatalf("runbook_list is not JSON: %v (%s)", err, text)
	}
	if !list.OK || list.Count == 0 {
		t.Fatalf("runbook_list = %+v", list)
	}
	found := false
	for _, r := range list.Runbooks {
		if r.ID == "openssh-upgrade" && r.Steps > 0 {
			found = true
		}
	}
	if !found {
		t.Fatalf("openssh-upgrade missing from %+v", list.Runbooks)
	}

	text, err = (&aiRunbookShowCallable{ep: ep}).Run(ctx, nil, `{"id":"openssh-upgrade"}`)
	if err != nil {
		t.Fatalf("runbook_show: %v", err)
	}
	if !strings.Contains(text, `"steps"`) || !strings.Contains(text, "ssh_safe_package") {
		t.Fatalf("runbook_show = %s", text)
	}
	if _, err := (&aiRunbookShowCallable{ep: ep}).Run(ctx, nil, `{"id":"nope"}`); err == nil {
		t.Fatal("unknown runbook id was accepted")
	}
}

// runbook_run defaults to a dry run: the read-only guards only, no approval
// anywhere. A real run needs BOTH confirm=true and dry_run=false, and every
// changing step then carries RequireApproval.
func TestRunbookRunNeedsConfirmAndAsksApproval(t *testing.T) {
	isolateAIHome(t)
	handler := func(req proto.Request) proto.Response {
		if len(req.Command) > 0 && strings.Contains(req.Command[0], "## hufu-facts:") {
			return execOK(aiFactsFixture)
		}
		return execOK("guard verdict\n")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	// 1. Default call (no dry_run, no confirm): dry run, no approval.
	ep, requests := containerAgent(t, handler)
	text, err := (&aiRunbookRunCallable{ep: ep}).Run(ctx, nil, `{"host":"web1","runbook":"openssh-upgrade"}`)
	if err != nil {
		t.Fatalf("dry runbook_run: %v", err)
	}
	var rep struct {
		DryRun bool   `json:"dry_run"`
		Result string `json:"result"`
		RunID  string `json:"run_id"`
		Steps  []struct {
			State string `json:"state"`
		} `json:"steps"`
	}
	if err := json.Unmarshal([]byte(text), &rep); err != nil {
		t.Fatalf("runbook_run is not JSON: %v (%s)", err, text)
	}
	if !rep.DryRun || rep.Result != "ok" || len(rep.Steps) != 5 {
		t.Fatalf("dry report = %+v", rep)
	}
	if !strings.HasPrefix(rep.RunID, "ai-openssh-upgrade-") {
		t.Fatalf("run_id = %q, want the ai- prefix", rep.RunID)
	}
	dryReqs := requests()
	if len(dryReqs) == 0 {
		t.Fatal("the dry run sent no request")
	}
	for _, r := range dryReqs {
		if r.RequireApproval {
			t.Fatalf("the default dry run must never ask for approval: %+v", r)
		}
		if r.Source != proto.SourceAI {
			t.Fatalf("request source = %q, want ai", r.Source)
		}
	}

	// 2. dry_run=false WITHOUT confirm: still a dry run, no approval.
	ep2, requests2 := containerAgent(t, handler)
	text, err = (&aiRunbookRunCallable{ep: ep2}).Run(ctx, nil, `{"host":"web1","runbook":"openssh-upgrade","dry_run":false}`)
	if err != nil {
		t.Fatalf("dry_run=false without confirm: %v", err)
	}
	if err := json.Unmarshal([]byte(text), &rep); err != nil {
		t.Fatalf("report is not JSON: %v", err)
	}
	if !rep.DryRun {
		t.Fatalf("dry_run=false without confirm executed: %+v", rep)
	}
	for _, r := range requests2() {
		if r.RequireApproval {
			t.Fatalf("dry_run=false without confirm asked for approval: %+v", r)
		}
	}

	// 3. confirm=true AND dry_run=false: the real run, changing steps carry
	// RequireApproval. The runbook declares no ai, so the global participation
	// (ask by default) would refuse it; allow lets it run as before.
	participation(t, "allow")
	ep3, requests3 := containerAgent(t, handler)
	text, err = (&aiRunbookRunCallable{ep: ep3}).Run(ctx, nil,
		`{"host":"web1","runbook":"openssh-upgrade","dry_run":false,"confirm":true}`)
	if err != nil {
		t.Fatalf("real runbook_run: %v", err)
	}
	if err := json.Unmarshal([]byte(text), &rep); err != nil {
		t.Fatalf("real report is not JSON: %v (%s)", err, text)
	}
	if rep.DryRun {
		t.Fatalf("confirm=true and dry_run=false still ran dry: %+v", rep)
	}
	approvals := 0
	for _, r := range requests3() {
		if r.RequireApproval {
			approvals++
		}
		if r.Source != proto.SourceAI {
			t.Fatalf("real run source = %q", r.Source)
		}
	}
	if approvals < 2 {
		t.Fatalf("changing steps asked for approval %d times of %d requests, want >= 2", approvals, len(requests3()))
	}
}

// runbook_run follows the AI participation: an undeclared runbook under the
// default ask refuses confirm=true (and sends nothing), the dry run still
// works, and deny refuses even the dry run.
func TestAIRunbookRunFollowsParticipation(t *testing.T) {
	isolateAIHome(t)
	handler := func(req proto.Request) proto.Response {
		if len(req.Command) > 0 && strings.Contains(req.Command[0], "## hufu-facts:") {
			return execOK(aiFactsFixture)
		}
		return execOK("guard verdict\n")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	// Default (ask): confirm=true + dry_run=false is refused with no request.
	participation(t, "ask")
	ep, requests := containerAgent(t, handler)
	_, err := (&aiRunbookRunCallable{ep: ep}).Run(ctx, nil,
		`{"host":"web1","runbook":"openssh-upgrade","dry_run":false,"confirm":true}`)
	if err == nil || !strings.Contains(err.Error(), "ask") {
		t.Fatalf("ask refusal = %v", err)
	}
	if len(requests()) != 0 {
		t.Fatalf("the ask refusal sent requests: %+v", requests())
	}
	// The dry run is still allowed.
	if _, err := (&aiRunbookRunCallable{ep: ep}).Run(ctx, nil, `{"host":"web1","runbook":"openssh-upgrade"}`); err != nil {
		t.Fatalf("dry run under ask: %v", err)
	}

	// deny: even the dry run is refused with no request.
	participation(t, "deny")
	ep2, requests2 := containerAgent(t, handler)
	if _, err := (&aiRunbookRunCallable{ep: ep2}).Run(ctx, nil, `{"host":"web1","runbook":"openssh-upgrade"}`); err == nil || !strings.Contains(err.Error(), "deny") {
		t.Fatalf("deny refusal = %v", err)
	}
	if len(requests2()) != 0 {
		t.Fatalf("the deny refusal sent requests: %+v", requests2())
	}
}

// The runbook_run tool description must not promise that confirm=true and
// dry_run=false alone executes: the participation gate (default ask) refuses
// the real run, so the description says so.
func TestRunbookRunDescriptionMentionsParticipation(t *testing.T) {
	desc := (&aiRunbookRunCallable{}).Description()
	for _, want := range []string{"参与程度", "ask", "dry-run"} {
		if !strings.Contains(desc, want) {
			t.Errorf("runbook_run description is missing %q: %s", want, desc)
		}
	}
	props := (&aiRunbookRunCallable{}).Schema()["properties"].(map[string]any)
	dr := props["dry_run"].(map[string]any)["description"].(string)
	if !strings.Contains(dr, "参与程度") {
		t.Errorf("runbook_run dry_run property does not mention the gate: %q", dr)
	}
}
