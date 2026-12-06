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
	if !strings.Contains(strings.Join(spec.Plan, "\n"), "回收站") || !strings.Contains(spec.Real, `mv -- "$P`) {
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
	plain, err := buildSafeWrite(json.RawMessage(`{"host":"prod","path":"/tmp/app.conf","content":"x"}`))
	if err != nil || !strings.Contains(plain.Real, "chmod --reference='/tmp/app.conf'") {
		t.Fatalf("mode preservation = %+v err=%v", plain, err)
	}
}

func TestSafeKillAndCriticalRefusals(t *testing.T) {
	if _, err := buildSafeKill(json.RawMessage(`{"host":"prod","pid":1,"name":"systemd"}`)); err == nil {
		t.Fatal("PID 1 was accepted")
	}
	if _, err := buildSafeKill(json.RawMessage(`{"host":"prod","pid":42,"name":"nginx","signal":"KILL"}`)); err == nil {
		t.Fatal("KILL without force was accepted")
	}
	if _, err := buildSafePackage(json.RawMessage(`{"host":"prod","action":"remove","package":"openssh-server"}`)); err == nil {
		t.Fatal("critical package was accepted")
	}
	// D02: the critical-name check is a remote shell guard, so verify the guard
	// text instead of a build error.
	kill, err := buildSafeKill(json.RawMessage(`{"host":"prod","pid":42,"name":"whatever"}`))
	if err != nil || !strings.Contains(kill.Real, "sshd|ssh|systemd") || !strings.Contains(kill.Real, "kernel thread") {
		t.Fatalf("kill guards missing: %+v err=%v", kill, err)
	}
}

// D18: the mode check must refuse open modes on SSH paths but accept 0600/0700,
// which are the modes private keys and the .ssh directory are supposed to have.
func TestSafeChmodModeCheck(t *testing.T) {
	for _, mode := range []string{"0600", "0700", "600", "700"} {
		if err := rejectLooseMode("/home/u/.ssh/id_rsa", mode); err != nil {
			t.Fatalf("%s on a key was refused: %v", mode, err)
		}
	}
	for _, mode := range []string{"0644", "0755", "0666", "777"} {
		if err := rejectLooseMode("/home/u/.ssh/id_rsa", mode); err == nil {
			t.Fatalf("%s on a key was accepted", mode)
		}
	}
	// The same mode outside SSH paths is fine.
	if err := rejectLooseMode("/tmp/app.conf", "0644"); err != nil {
		t.Fatalf("0644 outside .ssh was refused: %v", err)
	}
}

func TestSafeDDBoundsDevice(t *testing.T) {
	// The block-device refusal moved to the remote script ([ -b ]-style via the
	// /dev/* case), so a device path now passes the local build and is caught
	// before dd runs on the host.
	spec, err := buildSafeDD(json.RawMessage(`{"host":"prod","input":"/tmp/in","output":"/dev/sda"}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(spec.Real, `case "$OUT" in /dev/*)`) {
		t.Fatalf("device guard missing: %s", spec.Real)
	}
	if strings.Contains(spec.Real, "[ -f \"$OUT\" ]") {
		t.Fatalf("device output must not get a regular-file check: %s", spec.Real)
	}
	spec, err = buildSafeDD(json.RawMessage(`{"host":"prod","input":"/tmp/in","output":"/tmp/out","bs":"1M","count":2}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(spec.Real, "dd if=\"$IN\" of=\"$OUT\" bs='1M' count=2") {
		t.Fatalf("real = %s", spec.Real)
	}
	// The space estimate uses the input size, not a bare >0 check.
	if !strings.Contains(spec.Real, "INSZ") || !strings.Contains(spec.Real, "not enough space") {
		t.Fatalf("space check = %s", spec.Real)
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

func TestSafeDeepGuards(t *testing.T) {
	rm, err := buildSafeRM(json.RawMessage(`{"host":"h","paths":["/tmp/x"]}`))
	if err != nil || !strings.Contains(rm.Real, "cross-filesystem move refused") {
		t.Fatalf("rm = %+v err=%v", rm, err)
	}
	fw, err := buildSafeFirewall(json.RawMessage(`{"host":"h","backend":"iptables","command":"iptables -A INPUT -p tcp --dport 22 -j ACCEPT"}`))
	if err != nil || !strings.Contains(fw.Real, "sleep 60") || !strings.Contains(fw.Real, "iptables-restore") {
		t.Fatalf("firewall = %+v err=%v", fw, err)
	}
	acct, err := buildSafeAccount(json.RawMessage(`{"host":"h","action":"useradd","user":"deploy"}`))
	if err != nil || !strings.Contains(acct.Real, "SUDO_BEFORE") || !strings.Contains(acct.Real, "restored from backup") ||
		!strings.Contains(acct.Real, "mkdir -m 700") {
		t.Fatalf("account = %+v err=%v", acct, err)
	}
	pkg, err := buildSafePackage(json.RawMessage(`{"host":"h","action":"remove","package":"nginx"}`))
	if err != nil || !strings.Contains(pkg.Dry, "apt-get -s remove") || !strings.Contains(pkg.Real, "critical dependency") {
		t.Fatalf("package = %+v err=%v", pkg, err)
	}
	sys, err := buildSafeSystem(json.RawMessage(`{"host":"h","action":"reboot"}`))
	if err != nil || !strings.Contains(sys.Real, "OTHERS") {
		t.Fatalf("system = %+v err=%v", sys, err)
	}
	mkfs, err := buildSafeMkfs(json.RawMessage(`{"host":"h","device":"/dev/sdb1","fstype":"ext4"}`))
	if err != nil || !strings.Contains(mkfs.Real, "lsblk") {
		t.Fatalf("mkfs = %+v err=%v", mkfs, err)
	}
	mnt, err := buildSafeMount(json.RawMessage(`{"host":"h","action":"umount","target":"/mnt/data"}`))
	if err != nil || !strings.Contains(mnt.Real, "fuser -m") {
		t.Fatalf("mount = %+v err=%v", mnt, err)
	}
}
