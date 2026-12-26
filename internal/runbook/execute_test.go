package runbook

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/facts"
	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/safeops"
)

type execCall struct {
	script   string
	execute  bool
	tool     string
	session  string
	approval string
}

// mockHost records every Exec/Collect call and answers from a callback.
type mockHost struct {
	calls     []execCall
	collects  int
	answer    func(c execCall) StepOutput
	factsSnap func() facts.Facts
}

func (m *mockHost) exec(ctx context.Context, host, script string, execute bool, tool, sessionID string) StepOutput {
	c := execCall{script: script, execute: execute, tool: tool, session: sessionID}
	m.calls = append(m.calls, c)
	if m.answer != nil {
		return m.answer(c)
	}
	return StepOutput{Stdout: "ok\n"}
}

func (m *mockHost) collect(ctx context.Context, host, tool, sessionID string) (facts.Facts, StepOutput) {
	m.collects++
	snap := facts.Facts{SchemaVersion: facts.SchemaVersion, CollectedAt: time.Now(), Host: host, OS: facts.OSFact{ID: "ubuntu"}}
	if m.factsSnap != nil {
		snap = m.factsSnap()
	}
	return snap, StepOutput{}
}

func (m *mockHost) executor(host, runID string) *Executor {
	return &Executor{Host: host, RunID: runID, Exec: m.exec, Collect: m.collect}
}

func goodFacts() facts.Facts {
	return facts.Facts{
		SchemaVersion: facts.SchemaVersion,
		CollectedAt:   time.Date(2026, 6, 7, 8, 9, 10, 0, time.UTC),
		Host:          "web1",
		OS:            facts.OSFact{ID: "ubuntu", VersionID: "24.04"},
		SSHd: facts.SSHdFact{
			Version:      "OpenSSH_9.6p1",
			Effective:    map[string]string{"permitrootlogin": "no", "passwordauthentication": "no", "maxauthenticationtries": "3"},
			ConfigTestRC: 0,
		},
		Packages: []facts.Package{{Name: "openssh-server", Version: "1:9.6p1"}},
	}
}

func badFacts() facts.Facts {
	f := goodFacts()
	f.SSHd.Effective = map[string]string{"permitrootlogin": "yes", "passwordauthentication": "yes", "maxauthenticationtries": "6"}
	return f
}

func writeStep(path string) Step {
	args, _ := json.Marshal(map[string]any{"path": path, "content": "x=1\n"})
	return Step{Name: "write " + path, Safe: "ssh_safe_write", Args: args}
}

func TestRunDryRunRunsOnlyGuards(t *testing.T) {
	chdirTemp(t)
	m := &mockHost{answer: func(c execCall) StepOutput { return StepOutput{Stdout: "guard verdict\n"} }}
	r := Runbook{Schema: 1, ID: "dry", Steps: []Step{writeStep("/tmp/a.conf"), {Facts: []string{"os"}}}}
	rep := m.executor("web1", "run-1").Run(context.Background(), r, Options{DryRun: true})
	if rep.Result != ResultOK || !rep.DryRun || rep.Rollback != RollbackNone {
		t.Fatalf("report = %+v", rep)
	}
	if len(m.calls) != 1 {
		t.Fatalf("exec calls = %d", len(m.calls))
	}
	c := m.calls[0]
	if c.execute {
		t.Fatal("dry run must not execute a real script")
	}
	if !strings.HasPrefix(c.script, safeops.LinuxGuard) {
		t.Fatalf("guard prefix missing: %s", c.script)
	}
	if strings.Contains(c.script, "mktemp") {
		t.Fatalf("dry run carried the real script: %s", c.script)
	}
	if rep.Steps[0].State != StateDryRun || rep.Steps[0].Plan == nil || rep.Steps[0].Backup == "" || rep.Steps[0].Rollback == "" {
		t.Fatalf("step = %+v", rep.Steps[0])
	}
	if rep.Steps[1].Kind != KindFacts || m.collects != 1 {
		t.Fatalf("facts step = %+v collects=%d", rep.Steps[1], m.collects)
	}
	if c.session != "run-1" || c.tool != "ssh_safe_write" {
		t.Fatalf("audit labels = %+v", c)
	}
}

func TestRunExecutesAndRecordsBackup(t *testing.T) {
	chdirTemp(t)
	const bak = "/tmp/a.conf.hufu-bak.20260101-000000"
	m := &mockHost{answer: func(c execCall) StepOutput {
		if c.execute {
			return StepOutput{Stdout: "guard ok\n" + bak + "\n"}
		}
		return StepOutput{Stdout: "guard ok\n"}
	}}
	r := Runbook{Schema: 1, ID: "real", Steps: []Step{writeStep("/tmp/a.conf")}}
	rep := m.executor("web1", "run-2").Run(context.Background(), r, Options{})
	if rep.Result != ResultOK || rep.Rollback != RollbackNone {
		t.Fatalf("report = %+v", rep)
	}
	if len(m.calls) != 1 || !m.calls[0].execute {
		t.Fatalf("calls = %+v", m.calls)
	}
	if !strings.Contains(m.calls[0].script, "mktemp") {
		t.Fatalf("real script missing: %s", m.calls[0].script)
	}
	sr := rep.Steps[0]
	if sr.State != StateOK || sr.BackupPath != bak || sr.ExitCode != 0 {
		t.Fatalf("step = %+v", sr)
	}
}

func TestCheckFailureStopsRunAndRollsBackLIFO(t *testing.T) {
	chdirTemp(t)
	m := &mockHost{
		answer: func(c execCall) StepOutput {
			if !c.execute {
				return StepOutput{Stdout: "guard\n"}
			}
			// The rollback script is a cp -a of the backup; the forward scripts
			// echo their backup path last.
			if strings.HasPrefix(c.script, "cp -a -- ") {
				return StepOutput{Stdout: ""}
			}
			if strings.Contains(c.script, "/tmp/apache.conf") {
				return StepOutput{Stdout: "/tmp/apache.conf.hufu-bak.100\n"}
			}
			return StepOutput{Stdout: "/tmp/b.conf.hufu-bak.200\n"}
		},
		factsSnap: badFacts,
	}
	r := Runbook{
		Schema: 1, ID: "rb", OnFailure: OnFailureRollback,
		Steps: []Step{
			writeStep("/tmp/b.conf"),
			writeStep("/tmp/apache.conf"),
			{Check: "ssh-baseline"},
			{Name: "never", Facts: []string{"os"}},
		},
	}
	rep := m.executor("web1", "run-3").Run(context.Background(), r, Options{})
	if rep.Result != ResultFailed {
		t.Fatalf("result = %s", rep.Result)
	}
	if len(rep.Steps) != 3 {
		t.Fatalf("steps = %d (the step after the failing check must not run)", len(rep.Steps))
	}
	if rep.Steps[2].Kind != KindCheck || rep.Steps[2].State != StateFailed || rep.Steps[2].Counts == nil || rep.Steps[2].Counts.Fail == 0 {
		t.Fatalf("check step = %+v", rep.Steps[2])
	}
	// LIFO: the rollbacks run in reverse order of the executed steps, and each
	// is its own Exec with execute=true so approval and policy still apply.
	var rollbacks []string
	for _, c := range m.calls {
		if strings.HasPrefix(c.script, "cp -a -- ") {
			if !c.execute {
				t.Fatal("a rollback must be a real (approved) exec, not a dry run")
			}
			rollbacks = append(rollbacks, c.script)
		}
	}
	if len(rollbacks) != 2 {
		t.Fatalf("rollbacks = %v", rollbacks)
	}
	if !strings.Contains(rollbacks[0], "/tmp/apache.conf.hufu-bak.100") || !strings.Contains(rollbacks[1], "/tmp/b.conf.hufu-bak.200") {
		t.Fatalf("rollback order is not LIFO: %v", rollbacks)
	}
	if rep.Steps[0].RollbackState != RollbackStepDone || rep.Steps[1].RollbackState != RollbackStepDone {
		t.Fatalf("rollback states = %s, %s", rep.Steps[0].RollbackState, rep.Steps[1].RollbackState)
	}
	// Everything that had to be undone was undone automatically.
	if rep.Rollback != RollbackNone {
		t.Fatalf("rollback = %s", rep.Rollback)
	}
}

// A step with no runtime backup path is never rolled back automatically: it
// is reported as manual, and the run says so.
func TestManualRollbackIsNeverExecuted(t *testing.T) {
	chdirTemp(t)
	m := &mockHost{answer: func(c execCall) StepOutput { return StepOutput{Stdout: "active\n"} }, factsSnap: badFacts}
	r := Runbook{
		Schema: 1, ID: "manual", OnFailure: OnFailureRollback,
		Steps: []Step{
			{Name: "restart nginx", Safe: "ssh_safe_service", Args: json.RawMessage(`{"name":"nginx","action":"restart"}`)},
			{Check: "ssh-baseline"},
		},
	}
	rep := m.executor("web1", "run-4").Run(context.Background(), r, Options{})
	if rep.Result != ResultFailed {
		t.Fatalf("result = %s", rep.Result)
	}
	if rep.Rollback != RollbackManual {
		t.Fatalf("rollback = %s, want manual", rep.Rollback)
	}
	for _, c := range m.calls {
		if strings.Contains(c.script, "systemctl status") || strings.Contains(c.script, "nginx") && !strings.Contains(c.script, "systemctl 'restart'") {
			t.Fatalf("a manual rollback was executed: %s", c.script)
		}
	}
	if len(m.calls) != 1 {
		t.Fatalf("expected only the forward step to run, got %d calls", len(m.calls))
	}
	if rep.Steps[0].RollbackState != RollbackStepManual {
		t.Fatalf("step rollback state = %q", rep.Steps[0].RollbackState)
	}
}

// One rollback that could run plus one step that only a human can undo is a
// partial rollback.
func TestPartialRollback(t *testing.T) {
	chdirTemp(t)
	m := &mockHost{
		answer: func(c execCall) StepOutput {
			if strings.HasPrefix(c.script, "cp -a -- ") {
				return StepOutput{}
			}
			if c.tool == "ssh_safe_write" {
				return StepOutput{Stdout: "/tmp/a.conf.hufu-bak.7\n"}
			}
			return StepOutput{Stdout: "active\n"}
		},
		factsSnap: badFacts,
	}
	r := Runbook{
		Schema: 1, ID: "partial", OnFailure: OnFailureRollback,
		Steps: []Step{
			{Name: "restart nginx", Safe: "ssh_safe_service", Args: json.RawMessage(`{"name":"nginx","action":"restart"}`)},
			writeStep("/tmp/a.conf"),
			{Check: "ssh-baseline"},
		},
	}
	rep := m.executor("web1", "run-5").Run(context.Background(), r, Options{})
	if rep.Rollback != RollbackPartial {
		t.Fatalf("rollback = %s, want partial", rep.Rollback)
	}
	if rep.Steps[0].RollbackState != RollbackStepManual || rep.Steps[1].RollbackState != RollbackStepDone {
		t.Fatalf("states = %s / %s", rep.Steps[0].RollbackState, rep.Steps[1].RollbackState)
	}
}

func TestRollbackFailureIsReportedFailed(t *testing.T) {
	chdirTemp(t)
	m := &mockHost{
		answer: func(c execCall) StepOutput {
			if strings.HasPrefix(c.script, "cp -a -- ") {
				return StepOutput{ExitCode: 1, Stderr: "no such file"}
			}
			return StepOutput{Stdout: "/tmp/a.conf.hufu-bak.9\n"}
		},
		factsSnap: badFacts,
	}
	r := Runbook{
		Schema: 1, ID: "rbfail", OnFailure: OnFailureRollback,
		Steps: []Step{writeStep("/tmp/a.conf"), {Check: "ssh-baseline"}},
	}
	rep := m.executor("web1", "run-6").Run(context.Background(), r, Options{})
	if rep.Rollback != RollbackFailed {
		t.Fatalf("rollback = %s, want failed", rep.Rollback)
	}
	if rep.Steps[0].RollbackState != RollbackStepFailed {
		t.Fatalf("step rollback state = %q", rep.Steps[0].RollbackState)
	}
}

// A policy block or a denied approval stops the run and triggers no rollback:
// nothing was executed.
func TestBlockedStepStopsWithoutRollback(t *testing.T) {
	chdirTemp(t)
	m := &mockHost{answer: func(c execCall) StepOutput {
		return StepOutput{ErrorCode: proto.ErrBlocked, ErrorMessage: "policy blocks: systemctl"}
	}}
	r := Runbook{
		Schema: 1, ID: "blocked", OnFailure: OnFailureRollback,
		Steps: []Step{
			{Name: "restart nginx", Safe: "ssh_safe_service", Args: json.RawMessage(`{"name":"nginx","action":"restart"}`)},
			writeStep("/tmp/a.conf"),
		},
	}
	rep := m.executor("web1", "run-7").Run(context.Background(), r, Options{})
	if rep.Result != ResultBlocked || rep.Rollback != RollbackNone {
		t.Fatalf("report = %+v", rep)
	}
	if len(m.calls) != 1 {
		t.Fatalf("calls = %d", len(m.calls))
	}
	if !strings.Contains(rep.Steps[0].Err, proto.ErrBlocked) {
		t.Fatalf("step err = %q", rep.Steps[0].Err)
	}
}

func TestOnFailureStopDoesNotRollback(t *testing.T) {
	chdirTemp(t)
	m := &mockHost{
		answer: func(c execCall) StepOutput {
			return StepOutput{Stdout: "/tmp/a.conf.hufu-bak.1\n"}
		},
		factsSnap: badFacts,
	}
	r := Runbook{Schema: 1, ID: "stop", OnFailure: OnFailureStop, Steps: []Step{writeStep("/tmp/a.conf"), {Check: "ssh-baseline"}}}
	rep := m.executor("web1", "run-8").Run(context.Background(), r, Options{})
	if rep.Rollback != RollbackNone {
		t.Fatalf("rollback = %s", rep.Rollback)
	}
	for _, c := range m.calls {
		if strings.HasPrefix(c.script, "cp -a -- ") {
			t.Fatalf("on_failure=stop must not roll back: %s", c.script)
		}
	}
	if rep.Steps[0].RollbackState != "" {
		t.Fatalf("step rollback state = %q", rep.Steps[0].RollbackState)
	}
}

func TestCheckStepPassesAndReportIsWritten(t *testing.T) {
	chdirTemp(t)
	dir := t.TempDir()
	m := &mockHost{
		answer:    func(c execCall) StepOutput { return StepOutput{Stdout: "/tmp/a.conf.hufu-bak.3\n"} },
		factsSnap: goodFacts,
	}
	r := Runbook{Schema: 1, ID: "ok", Steps: []Step{writeStep("/tmp/a.conf"), {Check: "ssh-upgrade-post"}}}
	rep := m.executor("web1", "run-9").Run(context.Background(), r, Options{ReportDir: dir, Now: func() time.Time {
		return time.Date(2026, 7, 8, 9, 10, 11, 0, time.UTC)
	}})
	if rep.Result != ResultOK {
		t.Fatalf("report = %+v", rep)
	}
	if rep.Steps[1].State != StateOK || rep.Steps[1].Counts == nil || rep.Steps[1].Counts.Pass == 0 {
		t.Fatalf("check step = %+v", rep.Steps[1])
	}
	if rep.ReportPath == "" || !strings.HasSuffix(rep.ReportPath, "run-9.json") {
		t.Fatalf("report path = %q", rep.ReportPath)
	}
	b, err := json.MarshalIndent(rep, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"rollback": "none"`) || !strings.Contains(string(b), `"semantic": true`) {
		t.Fatalf("report json = %s", b)
	}
}

func TestRunRefusesInvalidRunbook(t *testing.T) {
	chdirTemp(t)
	m := &mockHost{}
	r := Runbook{Schema: 2, ID: "bad", Steps: []Step{{Facts: []string{"os"}}}}
	rep := m.executor("web1", "run-10").Run(context.Background(), r, Options{})
	if rep.Result != ResultFailed || rep.Error == "" {
		t.Fatalf("report = %+v", rep)
	}
	if len(m.calls) != 0 || m.collects != 0 {
		t.Fatalf("an invalid runbook must not touch the host: calls=%d collects=%d", len(m.calls), m.collects)
	}
}

func TestScrapeBackupPath(t *testing.T) {
	cases := map[string]string{
		"guard ok\n/var/backups/hufu-ssh/sshd_config.20260101-000000\n":       "/var/backups/hufu-ssh/sshd_config.20260101-000000",
		"some output\nbackup: /home/u/.hufu-backup/crontab.20260101-000000\n": "/home/u/.hufu-backup/crontab.20260101-000000",
		"active\n": "",
		"target: /etc/ssh/sshd_config (free 10KB)\n": "",
	}
	for in, want := range cases {
		if got := scrapeBackupPath(in); got != want {
			t.Fatalf("scrapeBackupPath(%q) = %q, want %q", in, got, want)
		}
	}
}

// The report file name is a bare file name even when the run id is not: a
// report must never land outside --report DIR.
func TestWriteReportStaysInsideDir(t *testing.T) {
	chdirTemp(t)
	dir := t.TempDir()
	m := &mockHost{answer: func(c execCall) StepOutput { return StepOutput{Stdout: "ok\n"} }}
	r := Runbook{Schema: 1, ID: "ok", Steps: []Step{{Facts: []string{"os"}}}}
	rep := m.executor("web1", `run-a\..\..\evil`).Run(context.Background(), r, Options{ReportDir: dir})
	if rep.Result != ResultOK {
		t.Fatalf("report = %+v", rep)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".json") {
			found = true
		}
	}
	if !found {
		t.Fatalf("no report written inside %s: %v", dir, entries)
	}
	// Nothing may appear next to dir either.
	parent, err := os.ReadDir(filepath.Dir(dir))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range parent {
		if strings.Contains(e.Name(), "evil") {
			t.Fatalf("report escaped the directory: %s", e.Name())
		}
	}
}
