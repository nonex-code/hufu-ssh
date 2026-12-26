package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nonex-code/hufu-ssh/internal/proto"
)

type runReport struct {
	RunID    string       `json:"run_id"`
	Host     string       `json:"host"`
	Runbook  string       `json:"runbook"`
	DryRun   bool         `json:"dry_run"`
	Result   string       `json:"result"`
	Rollback string       `json:"rollback"`
	Semantic bool         `json:"semantic"`
	Steps    []runStepRow `json:"steps"`
	Error    string       `json:"error,omitempty"`
}

type runStepRow struct {
	Index         int    `json:"index"`
	Kind          string `json:"kind"`
	Safe          string `json:"safe,omitempty"`
	State         string `json:"state"`
	BackupPath    string `json:"backup_path,omitempty"`
	RollbackState string `json:"rollback_state,omitempty"`
	Backup        string `json:"backup,omitempty"`
	Err           string `json:"err,omitempty"`
}

// factsGolden is a minimal collector output the fake daemon answers with.
const factsGolden = `## hufu-facts:os
id=ubuntu
version_id=24.04
kernel=6.8
arch=x86_64
## hufu-facts:sshd-ver
OpenSSH_9.6p1
## hufu-facts:sshd-conf
permitrootlogin no
## hufu-facts:sshd-files
644 root /etc/ssh/sshd_config
rc=0
## hufu-facts:pkg
openssh-server 1:9.6p1
## hufu-facts:end
`

func writeTestRunbook(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "rb.json")
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestRunListShowsBuiltInRunbooks(t *testing.T) {
	code, out := captureStdout(t, func() int { return run([]string{"run", "list"}) })
	if code != 0 {
		t.Fatalf("exit = %d, out = %s", code, out)
	}
	var got struct {
		OK       bool `json:"ok"`
		Count    int  `json:"count"`
		Runbooks []struct {
			ID     string `json:"id"`
			Steps  int    `json:"steps"`
			Source string `json:"source"`
		} `json:"runbooks"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &got); err != nil {
		t.Fatalf("stdout is not JSON: %v (%q)", err, out)
	}
	if !got.OK || got.Count == 0 {
		t.Fatalf("list = %+v", got)
	}
	found := false
	for _, r := range got.Runbooks {
		if r.ID == "openssh-upgrade" {
			found = true
			if r.Source != "embedded" || r.Steps == 0 {
				t.Fatalf("openssh-upgrade entry = %+v", r)
			}
		}
	}
	if !found {
		t.Fatalf("openssh-upgrade missing from %+v", got.Runbooks)
	}
}

func TestRunDryRunTouchesNothingReal(t *testing.T) {
	path := writeTestRunbook(t, `{
  "schema": 1, "id": "t-dry", "on_failure": "rollback",
  "steps": [
    {"name": "write", "safe": "ssh_safe_write", "args": {"path": "/tmp/a.conf", "content": "x=1"}},
    {"name": "facts", "facts": ["os"]}
  ]
}`)
	ep, requests := safeCLIDaemon(t, func(req proto.Request) proto.Response {
		if strings.HasPrefix(req.Command[0], "printf '## hufu-facts:os") {
			return okHandler(factsGolden)(req)
		}
		return okHandler("guard verdict\n")(req)
	})
	code, out := captureStdout(t, func() int {
		return run([]string{"run", "web1", path, "--dry-run", "--endpoint", ep.Addr})
	})
	if code != 0 {
		t.Fatalf("exit = %d, out = %s", code, out)
	}
	var rep runReport
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &rep); err != nil {
		t.Fatalf("stdout is not JSON: %v (%q)", err, out)
	}
	if rep.Result != "ok" || !rep.DryRun || rep.Rollback != "none" || !rep.Semantic {
		t.Fatalf("report = %+v", rep)
	}
	if len(rep.Steps) != 2 || rep.Steps[0].State != "dry_run" {
		t.Fatalf("steps = %+v", rep.Steps)
	}
	reqs := requests()
	if len(reqs) != 2 {
		t.Fatalf("requests = %d", len(reqs))
	}
	for _, r := range reqs {
		if r.RequireApproval {
			t.Fatalf("a dry run must never ask for approval: %+v", r)
		}
		if r.Source != proto.SourceCLI || r.Op != proto.OpExec {
			t.Fatalf("request = %+v", r)
		}
	}
	// The run id is the audit session id of every step.
	if reqs[0].SessionID == "" || reqs[1].SessionID != reqs[0].SessionID {
		t.Fatalf("session ids = %q / %q", reqs[0].SessionID, reqs[1].SessionID)
	}
	// The first request is the read-only guard, not the real script.
	if strings.Contains(reqs[0].Command[0], "mktemp") {
		t.Fatalf("dry run carried the real script: %s", reqs[0].Command[0])
	}
	if reqs[0].Tool != "ssh_safe_write" || reqs[1].Tool != "runbook_facts" {
		t.Fatalf("audit labels = %q / %q", reqs[0].Tool, reqs[1].Tool)
	}
}

func TestRunExecutesStepsAndRecordsBackup(t *testing.T) {
	path := writeTestRunbook(t, `{
  "schema": 1, "id": "t-real", "on_failure": "rollback",
  "steps": [
    {"name": "write", "safe": "ssh_safe_write", "args": {"path": "/tmp/a.conf", "content": "x=1"}}
  ]
}`)
	ep, requests := safeCLIDaemon(t, okHandler("/tmp/a.conf.hufu-bak.123\n"))
	code, out := captureStdout(t, func() int {
		return run([]string{"run", "web1", path, "--endpoint", ep.Addr})
	})
	if code != 0 {
		t.Fatalf("exit = %d, out = %s", code, out)
	}
	var rep runReport
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &rep); err != nil {
		t.Fatalf("stdout is not JSON: %v (%q)", err, out)
	}
	if rep.Result != "ok" || rep.DryRun || len(rep.Steps) != 1 {
		t.Fatalf("report = %+v", rep)
	}
	if rep.Steps[0].State != "ok" || rep.Steps[0].BackupPath != "/tmp/a.conf.hufu-bak.123" {
		t.Fatalf("step = %+v", rep.Steps[0])
	}
	reqs := requests()
	if len(reqs) != 1 || !reqs[0].RequireApproval {
		t.Fatalf("a real step must carry RequireApproval: %+v", reqs)
	}
	if !strings.Contains(reqs[0].Command[0], "mktemp") {
		t.Fatalf("real script missing: %s", reqs[0].Command[0])
	}
}

func TestRunPolicyBlockExitsFive(t *testing.T) {
	path := writeTestRunbook(t, `{
  "schema": 1, "id": "t-blocked", "on_failure": "rollback",
  "steps": [
    {"name": "write", "safe": "ssh_safe_write", "args": {"path": "/tmp/a.conf", "content": "x=1"}}
  ]
}`)
	ep, _ := safeCLIDaemon(t, func(req proto.Request) proto.Response {
		return proto.Response{OK: false, Action: req.Op, Host: req.Host,
			Error: &proto.Error{Code: proto.ErrBlocked, Message: "policy blocks: cp"}}
	})
	code, out := captureStdout(t, func() int {
		return run([]string{"run", "web1", path, "--endpoint", ep.Addr})
	})
	if code != proto.ExitBlocked {
		t.Fatalf("exit = %d, want %d (%s)", code, proto.ExitBlocked, out)
	}
	var rep runReport
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &rep); err != nil {
		t.Fatalf("stdout is not JSON: %v (%q)", err, out)
	}
	if rep.Result != "blocked" || rep.Rollback != "none" {
		t.Fatalf("report = %+v", rep)
	}
	if rep.Steps[0].State != "failed" || !strings.Contains(rep.Steps[0].Err, proto.ErrBlocked) {
		t.Fatalf("step = %+v", rep.Steps[0])
	}
}

func TestRunBadRunbookIsAnError(t *testing.T) {
	path := writeTestRunbook(t, `{"schema":1,"steps":[{"exec":"echo hi"}]}`)
	code, out := captureStdout(t, func() int { return run([]string{"run", "web1", path}) })
	if code != proto.ExitUsage {
		t.Fatalf("exit = %d, want 1 (%s)", code, out)
	}
	if !strings.Contains(out, `"code":"config"`) || !strings.Contains(out, "exec steps are not supported yet") {
		t.Fatalf("stdout = %s", out)
	}
	// An unknown id and a missing argument are usage/config errors too.
	code, out = captureStdout(t, func() int { return run([]string{"run", "web1", "no-such-runbook"}) })
	if code == 0 || !strings.Contains(out, `"ok":false`) {
		t.Fatalf("unknown id: exit=%d out=%s", code, out)
	}
	code, out = captureStdout(t, func() int { return run([]string{"run", "web1"}) })
	if code != proto.ExitUsage || !strings.Contains(out, `"code":"usage"`) {
		t.Fatalf("missing ref: exit=%d out=%s", code, out)
	}
}

func TestRunWritesReportFile(t *testing.T) {
	path := writeTestRunbook(t, `{"schema":1,"id":"t-report","steps":[{"facts":["os"]}]}`)
	dir := t.TempDir()
	ep, _ := safeCLIDaemon(t, func(req proto.Request) proto.Response {
		if strings.HasPrefix(req.Command[0], "printf '## hufu-facts:os") {
			return okHandler(factsGolden)(req)
		}
		return okHandler("")(req)
	})
	code, out := captureStdout(t, func() int {
		return run([]string{"run", "web1", path, "--report", dir, "--endpoint", ep.Addr})
	})
	if code != 0 {
		t.Fatalf("exit = %d, out = %s", code, out)
	}
	var rep runReport
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &rep); err != nil {
		t.Fatalf("stdout is not JSON: %v", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 || !strings.HasSuffix(entries[0].Name(), ".json") {
		t.Fatalf("report dir = %v err=%v", entries, err)
	}
}
