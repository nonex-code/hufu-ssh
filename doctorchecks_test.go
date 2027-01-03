package main

// W7-B: the doctor's health surface. The three scenarios the task names are
// here (daemon not running, vault missing, audit directory not writable), plus
// the append-only JSON shape and the --strict exit code.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// healthReport builds a report the way collectDiagnostics does, then fills the
// W7-B sections. Nothing here touches the network or a real vault.
func healthReport(t *testing.T, vault, audit, logPath, daemonStatus string, hosts int, errMsg string) diagReport {
	t.Helper()
	rep := diagReport{
		Version:  "1.2.3",
		Vault:    vault,
		Config:   filepath.Dir(vault),
		Endpoint: "ipc://test",
		AuditLog: audit,
		LogPath:  logPath,
		Daemon:   daemonStatus,
		Hosts:    hosts,
		Error:    errMsg,
	}
	return collectHealth(rep)
}

func checkByID(t *testing.T, checks []diagCheck, id string) diagCheck {
	t.Helper()
	for _, c := range checks {
		if c.ID == id {
			return c
		}
	}
	t.Fatalf("no check %q in %+v", id, checks)
	return diagCheck{}
}

// Scenario 1: no daemon answers. That is a warning, not a failure: a
// workstation that is not serving anything is a normal machine, and doctor
// must not fail on it even with --strict.
func TestDoctorChecksDaemonNotRunning(t *testing.T) {
	dir := t.TempDir()
	rep := healthReport(t, filepath.Join(dir, "vault"), filepath.Join(dir, "audit.log"), "stderr", "not running", 0, "")
	got := checkByID(t, rep.Checks, "daemon")
	if !got.Warn || got.Fail || got.OK {
		t.Fatalf("daemon check = %+v, want warn", got)
	}
	if !strings.Contains(got.Message, "no daemon answers") {
		t.Fatalf("daemon message = %q", got.Message)
	}
	if rc := doctorExit(true, rep.Checks); rc != 0 {
		t.Fatalf("--strict with only warnings exited %d, want 0", rc)
	}
}

// Scenario 2: no vault yet (a machine before the first "hufu-ssh init").
func TestDoctorChecksVaultMissing(t *testing.T) {
	dir := t.TempDir()
	rep := healthReport(t, filepath.Join(dir, "vault"), filepath.Join(dir, "audit.log"), "stderr", "not running", 0, "")
	if rep.Audit.Exists {
		t.Fatal("audit reported as existing in an empty directory")
	}
	got := checkByID(t, rep.Checks, "vault")
	if got.Fail || !got.Warn {
		t.Fatalf("vault check = %+v, want warn", got)
	}
	if !strings.Contains(got.Message, "no vault") {
		t.Fatalf("vault message = %q", got.Message)
	}
	if rep.VaultInfo.PermOK != nil {
		t.Fatalf("missing vault must not report a permission verdict: %+v", rep.VaultInfo)
	}
	if rc := doctorExit(true, rep.Checks); rc != 0 {
		t.Fatalf("--strict on a machine without a vault exited %d, want 0", rc)
	}
}

// Scenario 3: the audit trail cannot be written. That is a failure: actions
// would go unrecorded. Default exit stays 0, --strict turns it into 1.
func TestDoctorChecksAuditNotWritable(t *testing.T) {
	dir := t.TempDir()
	// An ancestor that is a plain file: neither the file nor its directory can
	// be created, on every platform (chmod would not bind on Windows).
	blocker := filepath.Join(dir, "blocker")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	audit := filepath.Join(blocker, "audit.log")
	rep := healthReport(t, filepath.Join(dir, "vault"), audit, "stderr", "not running", 0, "")
	if rep.Audit.Writable {
		t.Fatalf("audit trail under a plain file reported writable: %+v", rep.Audit)
	}
	got := checkByID(t, rep.Checks, "audit")
	if !got.Fail || got.OK || got.Warn {
		t.Fatalf("audit check = %+v, want fail", got)
	}
	if rc := doctorExit(false, rep.Checks); rc != 0 {
		t.Fatalf("without --strict the exit code must stay 0, got %d", rc)
	}
	if rc := doctorExit(true, rep.Checks); rc != 1 {
		t.Fatalf("--strict with a failing check exited %d, want 1", rc)
	}
}

// The report stays append-only: every key the old doctor wrote keeps its name
// and its type, and the new facts arrive in new keys only.
func TestDoctorJSONIsAppendOnly(t *testing.T) {
	dir := t.TempDir()
	rep := healthReport(t, filepath.Join(dir, "vault"), filepath.Join(dir, "audit.log"), "stderr", "not running", 0, "")
	b, err := json.Marshal(rep)
	if err != nil {
		t.Fatal(err)
	}
	got := string(b)
	for _, want := range []string{
		`"version":"1.2.3"`, `"vault":`, `"config":`, `"endpoint":"ipc://test"`,
		`"audit_log":`, `"log_path":"stderr"`, `"daemon":"not running"`,
		// the W7-B additions
		`"audit":{`, `"log":{`, `"webhook":"unknown"`, `"vault_info":{`,
		`"server_json":{`, `"checks":[`,
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("doctor JSON missing %s:\n%s", want, got)
		}
	}
	// "daemon" is still the status string, not an object: an older reader of
	// the report keeps working.
	if strings.Contains(got, `"daemon":{`) {
		t.Fatalf("daemon changed from a string to an object:\n%s", got)
	}
	// The webhook URL is never printed, and neither is anything resembling one.
	if strings.Contains(got, "http") {
		t.Fatalf("doctor JSON mentions a URL:\n%s", got)
	}
}

// The audit section reads the trail without loading it: the last record's ts
// comes from the tail, and the rotated archives beside it are counted.
func TestDoctorAuditState(t *testing.T) {
	dir := t.TempDir()
	audit := filepath.Join(dir, "audit.log")
	body := "{\"ts\":\"2026-01-01T00:00:00Z\",\"op\":\"exec\",\"ok\":true}\n" +
		"{\"ts\":\"2026-01-02T03:04:05Z\",\"op\":\"hosts\",\"ok\":true}\n"
	if err := os.WriteFile(audit, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(audit+".20260101T000000.000000000", []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got := auditState(audit)
	if !got.Exists || !got.Writable {
		t.Fatalf("audit state = %+v, want existing and writable", got)
	}
	if got.LastTS != "2026-01-02T03:04:05Z" {
		t.Fatalf("last_ts = %q", got.LastTS)
	}
	if got.Archives != 1 {
		t.Fatalf("archives = %d, want 1", got.Archives)
	}
	if got.Size != int64(len(body)) {
		t.Fatalf("size = %d, want %d", got.Size, len(body))
	}
	if got.RotateHours <= 0 || got.RetentionDays <= 0 {
		t.Fatalf("rotation numbers missing: %+v", got)
	}
}

// The log target and the level knob are reported as the daemon will apply
// them, including HUFU_LOG_LEVEL.
func TestDoctorLogState(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "serve.log")
	if err := os.WriteFile(path, []byte("hello\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HUFU_LOG_LEVEL", "warn")
	got := logState(path)
	if got.Path != path || got.Writable == nil || !*got.Writable || got.Size != 6 {
		t.Fatalf("log state = %+v", got)
	}
	if got.Level != "warn" {
		t.Fatalf("level = %q, want warn", got.Level)
	}
	if got.MaxBytes <= 0 || got.RotateHours <= 0 {
		t.Fatalf("rotation numbers missing: %+v", got)
	}
	stderr := logState("")
	if stderr.Path != "stderr" || stderr.Writable != nil {
		t.Fatalf("stderr log state = %+v", stderr)
	}
}

// The webhook switch lives inside the vault, which doctor never unlocks: it is
// reported as unknown rather than guessed.
func TestDoctorWebhookUnknown(t *testing.T) {
	dir := t.TempDir()
	rep := healthReport(t, filepath.Join(dir, "vault"), filepath.Join(dir, "audit.log"), "stderr", "not running", 0, "")
	if rep.Webhook != "unknown" {
		t.Fatalf("webhook = %q, want unknown", rep.Webhook)
	}
	got := checkByID(t, rep.Checks, "webhook")
	if !got.Warn || got.Fail {
		t.Fatalf("webhook check = %+v, want warn", got)
	}
}

// Whether the service unit is installed is decided by the path its template
// names; where the platform gives no such path the answer is "cannot tell".
func TestUnitInstalled(t *testing.T) {
	home := t.TempDir()
	if got := unitInstalled("linux", home); got == nil || *got {
		t.Fatalf("linux without a unit = %v, want false", got)
	}
	unitDir := filepath.Join(home, ".config", "systemd", "user")
	if err := os.MkdirAll(unitDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(unitDir, "hufu-ssh.service"), []byte("[Unit]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := unitInstalled("linux", home); got == nil || !*got {
		t.Fatalf("linux with a unit = %v, want true", got)
	}
	if got := unitInstalled("windows", home); got != nil {
		t.Fatalf("windows unit = %v, want nil (cannot tell)", got)
	}
	darwinHome := t.TempDir()
	plist := filepath.Join(darwinHome, "Library", "LaunchAgents", "dev.hufu-ssh.serve.plist")
	if err := os.MkdirAll(filepath.Dir(plist), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(plist, []byte("<plist/>"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := unitInstalled("darwin", darwinHome); got == nil || !*got {
		t.Fatalf("darwin with a plist = %v, want true", got)
	}
}

// The text report carries the new sections, and a failing check is visible on
// its own line.
func TestDoctorTextShowsHealthSurface(t *testing.T) {
	dir := t.TempDir()
	blocker := filepath.Join(dir, "blocker")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	rep := healthReport(t, filepath.Join(dir, "vault"), filepath.Join(blocker, "audit.log"), "stderr", "not running", 0, "")
	got := diagText(rep)
	for _, want := range []string{
		"audit: exists=", "log level:", "webhook: unknown", "server.json:", "unit:", "checks:", "FAIL audit",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("doctor text missing %q:\n%s", want, got)
		}
	}
}
