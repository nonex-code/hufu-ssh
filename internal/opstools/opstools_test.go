package opstools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nonex-code/hufu-ssh/internal/checks"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// opsFactsFixture is the same facts-collector shape the AI and MCP tests use.
const opsFactsFixture = `## hufu-facts:os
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

// isolateHome keeps the facts cache and the runbook lookup away from the real
// user's ~/.hufu-ssh.
func isolateHome(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
}

// installParticipation sets the global AI participation for one test and
// restores the default when it ends.
func installParticipation(t *testing.T, mode string) {
	t.Helper()
	if err := SetAIParticipation(mode); err != nil {
		t.Fatalf("SetAIParticipation(%q): %v", mode, err)
	}
	t.Cleanup(func() { _ = SetAIParticipation("") })
}

// fakeTransport records every request and answers the facts collector with
// the fixture and everything else with a zero exit.
type fakeTransport struct {
	reqs []proto.Request
}

func (f *fakeTransport) deps() Deps {
	return Deps{
		Call: func(ctx context.Context, req proto.Request) proto.Response {
			f.reqs = append(f.reqs, req)
			code := 0
			if len(req.Command) > 0 && strings.Contains(req.Command[0], "## hufu-facts:") {
				return proto.Response{OK: true, Stdout: opsFactsFixture, ExitCode: &code}
			}
			return proto.Response{OK: true, Stdout: "ok\n", ExitCode: &code}
		},
		Source:    proto.SourceAI,
		SessionID: "test",
		RunPrefix: "ai",
	}
}

func TestParticipationDefaultAndInstall(t *testing.T) {
	t.Cleanup(func() { _ = SetAIParticipation("") })
	if err := SetAIParticipation(""); err != nil {
		t.Fatalf("reset: %v", err)
	}
	if got := AIParticipation(); got != "ask" || DefaultAIParticipation != checks.AIModeAsk {
		t.Fatalf("default participation = %q, want ask", got)
	}
	for _, mode := range []string{"allow", "ask", "deny", "ALLOW", " allow "} {
		if err := SetAIParticipation(mode); err != nil {
			t.Fatalf("SetAIParticipation(%q): %v", mode, err)
		}
	}
	if got := AIParticipation(); got != checks.AIModeAllow {
		t.Fatalf("participation after ALLOW = %q", got)
	}
	if err := SetAIParticipation("maybe"); err == nil {
		t.Fatal("an unknown participation mode was accepted")
	}
	// The refused value must not have replaced the previous one.
	if got := AIParticipation(); got != checks.AIModeAllow {
		t.Fatalf("participation after a refused value = %q, want allow", got)
	}
}

// The env value came from the host, not the vault: see ParticipationFromEnv.
func TestParticipationFromEnv(t *testing.T) {
	for _, c := range []struct {
		in   string
		want string
		ok   bool
	}{
		{"allow", "allow", true},
		{"ask", "ask", true},
		{"deny", "deny", true},
		{"ALLOW", "allow", true},
		{"  deny  ", "deny", true},
		{"Ask", "ask", true},
		{"", "", false},
		{"   ", "", false},
		{"always", "", false},
		{"yes", "", false},
		{"ask allow", "", false},
	} {
		got, ok := ParticipationFromEnv(c.in)
		if got != c.want || ok != c.ok {
			t.Errorf("ParticipationFromEnv(%q) = (%q, %v), want (%q, %v)", c.in, got, ok, c.want, c.ok)
		}
	}
}

// DecideWrite is the three-state rule every changing AI action reads: deny
// refuses everything, ask allows only the dry run, allow lets the caller
// execute (still through RequireApproval).
func TestDecideWriteThreeStates(t *testing.T) {
	cases := []struct {
		mode    string
		execute bool
		allowed bool
	}{
		{checks.AIModeDeny, false, false},
		{checks.AIModeDeny, true, false},
		{checks.AIModeAsk, false, true},
		{checks.AIModeAsk, true, false},
		{checks.AIModeAllow, false, true},
		{checks.AIModeAllow, true, true},
		// An unknown mode behaves like the default ask, never like allow.
		{"bogus", true, false},
	}
	for _, c := range cases {
		d := DecideWrite(c.mode, c.execute, "test")
		if d.Allowed != c.allowed {
			t.Fatalf("DecideWrite(%q, %v) allowed = %v, want %v (%s)", c.mode, c.execute, d.Allowed, c.allowed, d.Message)
		}
		if !d.Allowed {
			if d.Code != proto.ErrBlocked {
				t.Fatalf("DecideWrite(%q, %v) code = %q", c.mode, c.execute, d.Code)
			}
			if !strings.Contains(d.Message, "deny") && !strings.Contains(d.Message, "ask") {
				t.Fatalf("DecideWrite(%q, %v) message does not name the mode: %q", c.mode, c.execute, d.Message)
			}
		}
	}
}

// writeRunbook writes one runbook file with the given ai fields and returns
// its path.
func writeRunbook(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "rb.json")
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// runbookRun calls RunbookRun with the fake transport and returns its result.
func runbookRun(t *testing.T, tr *fakeTransport, ref string, dryRun bool) Result {
	t.Helper()
	return RunbookRun(context.Background(), tr.deps(), "web1", ref, dryRun)
}

// The enforcement matrix: a runbook declaring no ai follows the global
// setting; a declared runbook follows its declaration; deny refuses even the
// dry run; ask refuses the real run and allows the dry run; allow runs the
// changing steps with RequireApproval.
func TestRunbookRunEnforcesParticipation(t *testing.T) {
	isolateHome(t)
	plain := writeRunbook(t, `{"schema":1,"id":"plain","steps":[{"facts":["os"]},{"safe":"ssh_safe_chmod","args":{"path":"/tmp/app.conf","mode":"0644"}}]}`)
	allowed := writeRunbook(t, `{"schema":1,"id":"allowed","ai":"allow","steps":[{"facts":["os"]},{"safe":"ssh_safe_chmod","args":{"path":"/tmp/app.conf","mode":"0644"}}]}`)
	asked := writeRunbook(t, `{"schema":1,"id":"asked","ai":"ask","steps":[{"facts":["os"]},{"safe":"ssh_safe_chmod","args":{"path":"/tmp/app.conf","mode":"0644"}}]}`)
	denied := writeRunbook(t, `{"schema":1,"id":"denied","ai":"deny","steps":[{"facts":["os"]},{"safe":"ssh_safe_chmod","args":{"path":"/tmp/app.conf","mode":"0644"}}]}`)

	// Default global (ask): a real run of an undeclared runbook is refused and
	// nothing is sent; the dry run succeeds.
	installParticipation(t, "")
	tr := &fakeTransport{}
	if res := runbookRun(t, tr, plain, false); !res.IsError {
		t.Fatalf("ask: real run of an undeclared runbook was allowed: %+v", res.Value)
	} else if !strings.Contains(res.Message(), "ask") {
		t.Fatalf("ask: refusal does not explain the mode: %q", res.Message())
	}
	if len(tr.reqs) != 0 {
		t.Fatalf("ask: a refused real run sent %d requests: %+v", len(tr.reqs), tr.reqs)
	}
	dry := &fakeTransport{}
	if res := runbookRun(t, dry, plain, true); res.IsError {
		t.Fatalf("ask: dry run was refused: %s", res.Message())
	}
	for _, r := range dry.reqs {
		if r.RequireApproval {
			t.Fatalf("ask: the dry run asked for approval: %+v", r)
		}
	}

	// deny: even the dry run is refused, with zero requests.
	denyTr := &fakeTransport{}
	if res := runbookRun(t, denyTr, denied, true); !res.IsError {
		t.Fatalf("deny: dry run was allowed: %+v", res.Value)
	} else if !strings.Contains(res.Message(), "deny") {
		t.Fatalf("deny: refusal does not explain the mode: %q", res.Message())
	}
	if len(denyTr.reqs) != 0 {
		t.Fatalf("deny: sent %d requests: %+v", len(denyTr.reqs), denyTr.reqs)
	}

	// deny declaration beats a global allow, for both dry and real runs.
	installParticipation(t, "allow")
	denyUnderAllow := &fakeTransport{}
	if res := runbookRun(t, denyUnderAllow, denied, true); !res.IsError {
		t.Fatalf("deny with global allow: dry run was allowed: %+v", res.Value)
	}

	// ask declaration beats a global allow: real run refused, dry allowed.
	askUnderAllow := &fakeTransport{}
	if res := runbookRun(t, askUnderAllow, asked, false); !res.IsError {
		t.Fatalf("ask with global allow: real run was allowed: %+v", res.Value)
	}
	if len(askUnderAllow.reqs) != 0 {
		t.Fatalf("ask with global allow: refused run sent requests: %+v", askUnderAllow.reqs)
	}
	if res := runbookRun(t, &fakeTransport{}, asked, true); res.IsError {
		t.Fatalf("ask with global allow: dry run was refused: %s", res.Message())
	}

	// allow declaration beats the default global ask: the real run goes
	// through, every changing step carries RequireApproval.
	installParticipation(t, "ask")
	allowUnderAsk := &fakeTransport{}
	res := runbookRun(t, allowUnderAsk, allowed, false)
	if res.IsError {
		t.Fatalf("allow with global ask: real run was refused: %s", res.Message())
	}
	approvals := 0
	for _, r := range allowUnderAsk.reqs {
		if r.Source != proto.SourceAI {
			t.Fatalf("request source = %q, want ai", r.Source)
		}
		if r.RequireApproval {
			approvals++
		}
	}
	if approvals == 0 {
		t.Fatalf("allow: no changing step asked for approval: %+v", allowUnderAsk.reqs)
	}

	// Global allow lets an undeclared runbook execute as well.
	installParticipation(t, "allow")
	plainAllow := &fakeTransport{}
	if res := runbookRun(t, plainAllow, plain, false); res.IsError {
		t.Fatalf("global allow: real run refused: %s", res.Message())
	}
	approvals = 0
	for _, r := range plainAllow.reqs {
		if r.RequireApproval {
			approvals++
		}
	}
	if approvals == 0 {
		t.Fatalf("global allow: no changing step asked for approval: %+v", plainAllow.reqs)
	}

	// Global deny refuses an undeclared runbook outright (dry run or not),
	// while a declared allow still wins over the global default — the
	// declaration beats the global setting in both directions.
	installParticipation(t, "deny")
	denyGlobal := &fakeTransport{}
	if res := runbookRun(t, denyGlobal, plain, true); !res.IsError {
		t.Fatalf("global deny: an undeclared runbook was allowed: %+v", res.Value)
	}
	if len(denyGlobal.reqs) != 0 {
		t.Fatalf("global deny: refused run sent %d requests: %+v", len(denyGlobal.reqs), denyGlobal.reqs)
	}
	if res := runbookRun(t, &fakeTransport{}, allowed, true); res.IsError {
		t.Fatalf("global deny: a declared allow runbook was refused: %s", res.Message())
	}
}
