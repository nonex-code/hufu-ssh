package ai

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/nonex-code/hufu-ssh/internal/ipc"
)

func TestSafeToolNames(t *testing.T) {
	want := []string{
		"ssh_safe_rm", "ssh_safe_write", "ssh_safe_rsync", "ssh_safe_dd",
		"ssh_safe_mkfs", "ssh_safe_mount", "ssh_safe_chmod", "ssh_safe_chown",
		"ssh_safe_kill", "ssh_safe_service", "ssh_safe_firewall", "ssh_safe_system",
		"ssh_safe_account", "ssh_safe_package", "ssh_safe_cron",
	}
	got := map[string]bool{}
	for _, c := range safeToolProvider(ipc.Endpoint{}) {
		got[c.Name()] = true
	}
	for _, name := range want {
		if !got[name] {
			t.Fatalf("missing %s", name)
		}
	}
}

func TestRejectUnsafePath(t *testing.T) {
	for _, p := range []string{"", "/", "/etc", "/usr", "/home", "/tmp/*", "/tmp/a?b"} {
		if err := rejectPath(p); err == nil {
			t.Fatalf("%q was accepted", p)
		}
	}
	if err := rejectPath("/tmp/app.log"); err != nil {
		t.Fatal(err)
	}
}

func TestSafeRMPlanAndRefusal(t *testing.T) {
	spec, err := buildSafeRM(json.RawMessage(`{"host":"prod","paths":["/tmp/a","/tmp/b"]}`))
	if err != nil {
		t.Fatal(err)
	}
	if spec.Host != "prod" || !spec.DryRun || spec.Confirm {
		t.Fatalf("common = %+v", spec)
	}
	if !strings.Contains(strings.Join(spec.Plan, "\n"), "回收站") || !strings.Contains(spec.Real, "mv -- '/tmp/a'") {
		t.Fatalf("plan = %+v", spec)
	}
	if _, err := buildSafeRM(json.RawMessage(`{"host":"prod","paths":["/etc"]}`)); err == nil {
		t.Fatal("critical path was accepted")
	}
	if _, err := buildSafeRM(json.RawMessage(`{"host":"prod","paths":["/tmp/*"]}`)); err == nil {
		t.Fatal("wildcard was accepted")
	}
}

func TestSafeWriteBacksUp(t *testing.T) {
	spec, err := buildSafeWrite(json.RawMessage(`{"host":"prod","path":"/tmp/app.conf","content":"x=1\n","mode":"0640"}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(spec.Real, "cp -a -- '/tmp/app.conf'") || !strings.Contains(spec.Real, "mktemp") || !strings.Contains(spec.Real, "chmod '0640'") {
		t.Fatalf("real = %s", spec.Real)
	}
}

func TestSafeKillAndCriticalRefusals(t *testing.T) {
	if _, err := buildSafeKill(json.RawMessage(`{"host":"prod","pid":1,"name":"systemd"}`)); err == nil {
		t.Fatal("PID 1 was accepted")
	}
	if _, err := buildSafePackage(json.RawMessage(`{"host":"prod","action":"remove","package":"openssh-server"}`)); err == nil {
		t.Fatal("critical package was accepted")
	}
}

func TestSafeDDBoundsDevice(t *testing.T) {
	if _, err := buildSafeDD(json.RawMessage(`{"host":"prod","input":"/tmp/in","output":"/dev/sda"}`)); err == nil {
		t.Fatal("block device was accepted")
	}
	spec, err := buildSafeDD(json.RawMessage(`{"host":"prod","input":"/tmp/in","output":"/tmp/out","bs":"1M","count":2}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(spec.Real, "dd if='/tmp/in' of='/tmp/out' bs='1M' count=2") {
		t.Fatalf("real = %s", spec.Real)
	}
}

func TestSafeCronAndServiceValidate(t *testing.T) {
	if _, err := buildSafeCron(json.RawMessage(`{"host":"prod","action":"bogus"}`)); err == nil {
		t.Fatal("unknown cron action was accepted")
	}
	if _, err := buildSafeService(json.RawMessage(`{"host":"prod","name":"sshd","action":"bogus"}`)); err == nil {
		t.Fatal("unknown service action was accepted")
	}
}

func TestSafeLinuxGuardAndSymlinkGuard(t *testing.T) {
	if !strings.Contains(safeLinuxGuard, "uname -s") || !strings.Contains(safeLinuxGuard, "nothing changed") {
		t.Fatalf("guard = %q", safeLinuxGuard)
	}
	g := realPathGuard("/tmp/link")
	if !strings.Contains(g, "readlink -f") || !strings.Contains(g, "/etc") {
		t.Fatalf("path guard = %q", g)
	}
}
