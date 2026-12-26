package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/checks"
	"github.com/nonex-code/hufu-ssh/internal/facts"
)

// offlineSnapshot writes a facts file with PermitRootLogin yes so the
// acceptance case (ssh.no-root-login must be FAIL) can be checked without a
// host.
func offlineSnapshot(t *testing.T) string {
	t.Helper()
	snap := facts.Facts{
		SchemaVersion: facts.SchemaVersion,
		CollectedAt:   time.Date(2026, 4, 5, 6, 7, 8, 0, time.UTC),
		Host:          "web",
		OS:            facts.OSFact{ID: "ubuntu", VersionID: "24.04"},
		SSHd: facts.SSHdFact{
			Version:      "OpenSSH_9.6p1",
			Effective:    map[string]string{"permitrootlogin": "yes", "passwordauthentication": "yes", "maxauthenticationtries": "3"},
			ConfigTestRC: 0,
		},
		Packages: []facts.Package{{Name: "openssh-server", Version: "1:9.6p1"}},
		Audit:    facts.AuditFact{Services: map[string]string{"auditd": "active"}},
	}
	yes := true
	snap.Audit.NTPSynchronized = &yes
	p := filepath.Join(t.TempDir(), "facts.json")
	b, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, b, 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

type checkOutput struct {
	OK       bool             `json:"ok"`
	Host     string           `json:"host"`
	Pack     string           `json:"pack"`
	Packs    []string         `json:"packs"`
	Verdict  string           `json:"verdict"`
	Counts   checks.Counts    `json:"counts"`
	Findings []checks.Finding `json:"findings"`
	Offline  bool             `json:"offline"`
}

func TestCheckOfflineFindsRootLogin(t *testing.T) {
	// The project level must not leak a local pack into this test.
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	old, _ := os.Getwd()
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(old) })

	file := offlineSnapshot(t)
	code, out := captureStdout(t, func() int {
		return run([]string{"check", "web", "--pack", "ssh-baseline", "--facts", file})
	})
	if code != 0 {
		t.Fatalf("exit = %d, out = %s", code, out)
	}
	var got checkOutput
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &got); err != nil {
		t.Fatalf("stdout is not one JSON object: %v (%q)", err, out)
	}
	if !got.OK || !got.Offline || got.Pack != "ssh-baseline" || got.Host != "web" {
		t.Fatalf("output = %+v", got)
	}
	if got.Verdict != "fail" || got.Counts.Fail == 0 {
		t.Fatalf("counts = %+v verdict = %s", got.Counts, got.Verdict)
	}
	seen := map[string]checks.Result{}
	for _, f := range got.Findings {
		seen[f.ID] = f.Result
	}
	if seen["ssh.no-root-login"] != checks.Fail {
		t.Fatalf("ssh.no-root-login = %s (findings %+v)", seen["ssh.no-root-login"], got.Findings)
	}
	// The states must be reachable from one realistic snapshot: PASS
	// (config-valid), FAIL (no-root-login) and SKIP (a path this snapshot does
	// not have). WARN is covered by internal/checks.
	if got.Counts.Pass == 0 || got.Counts.Skip == 0 {
		t.Fatalf("expected pass and skip too: %+v", got.Counts)
	}
}

// Adding a check is a file: a project-level pack is picked up without touching Go.
func TestCheckUserPackNeedsNoGoChange(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	old, _ := os.Getwd()
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(old) })

	pack := filepath.Join(dir, ".hufu", "policies", "mypack", "checks.json")
	if err := os.MkdirAll(filepath.Dir(pack), 0o755); err != nil {
		t.Fatal(err)
	}
	body := `{"schema":1,"id":"mypack","checks":[
	  {"id":"my.root","path":"sshd.effective.PermitRootLogin","op":"eq","value":"no"},
	  {"id":"my.os","path":"os.id","op":"eq","value":"ubuntu"}
	]}`
	if err := os.WriteFile(pack, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	file := offlineSnapshot(t)
	code, out := captureStdout(t, func() int {
		return run([]string{"check", "web", "--pack", "mypack", "--facts", file})
	})
	if code != 0 {
		t.Fatalf("exit = %d, out = %s", code, out)
	}
	var got checkOutput
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &got); err != nil {
		t.Fatalf("stdout is not JSON: %v (%q)", err, out)
	}
	if got.Counts.Pass != 1 || got.Counts.Fail != 1 {
		t.Fatalf("counts = %+v", got.Counts)
	}
}

func TestCheckUsageErrors(t *testing.T) {
	cases := [][]string{
		{"check"},
		{"check", "web"},
		{"check", "web", "--pack", "a", "--profile", "b"},
		{"check", "a", "b", "--pack", "ssh-baseline"},
		{"check", "web", "--pack", "ssh-baseline", "--facts", filepath.Join(t.TempDir(), "missing.json")},
	}
	for _, args := range cases {
		code, out := captureStdout(t, func() int { return run(args) })
		if code == 0 {
			t.Fatalf("%v exited 0: %s", args, out)
		}
		var resp struct {
			OK    bool `json:"ok"`
			Error *struct {
				Code string `json:"code"`
			} `json:"error"`
		}
		if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &resp); err != nil {
			t.Fatalf("%v: stdout is not JSON: %v (%q)", args, err, out)
		}
		if resp.OK || resp.Error == nil || resp.Error.Code == "" {
			t.Fatalf("%v: response = %+v", args, resp)
		}
	}
}
