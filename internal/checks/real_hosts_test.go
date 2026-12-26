package checks

import (
	"strings"
	"testing"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/facts"
)

// The two snapshots below are the recorded collector output of the WSL
// acceptance run (issue #17, report §C.1 and §C.2), fed through facts.Parse and
// then through the built-in ssh-baseline pack. They pin the verdicts the run
// got wrong: openEuler reported as an unsupported distribution, and a clean
// host that could never pass the two account checks.

const wslHostSnapshot = `## hufu-facts:os
id=openEuler
version_id=24.03
kernel=6.18.40.1-microsoft-standard-WSL2
arch=x86_64
## hufu-facts:sshd-ver
OpenSSH_9.6p1, OpenSSL 3.5.6 7 Apr 2026
## hufu-facts:sshd-conf
port 22
permitrootlogin yes
passwordauthentication yes
maxauthtries 6
## hufu-facts:sshd-files
600 root /etc/ssh/sshd_config
rc=0
## hufu-facts:pkg
openssh-server 9.6p1-29.2403sp4
## hufu-facts:reboot
rc=127
## hufu-facts:users
## hufu-facts:keys
## hufu-facts:audit
auditd=inactive
rsyslog=inactive
systemd-journald=active
NTPSynchronized=yes
## hufu-facts:listen
Netid State  Recv-Q Send-Q Local Address:Port Peer Address:PortProcess
tcp   LISTEN 0      128          0.0.0.0:22        0.0.0.0:*    users:(("sshd",pid=65,fd=3))
## hufu-facts:firewall
table ip nat {
	chain DOCKER {
	}
}
## hufu-facts:end
`

// rockySnapshot is the rocky 9.9 container: no openssh-server, so `sshd -V`
// printed the shell's error and the pkg block had no version to report.
// (issue #17 D-12/D-13)
const rockySnapshot = `## hufu-facts:os
id=rocky
version_id=9.9
kernel=6.18.40.1-microsoft-standard-WSL2
arch=x86_64
## hufu-facts:sshd-ver
sh: line 2: sshd: command not found
## hufu-facts:sshd-conf
## hufu-facts:sshd-files
rc=127
## hufu-facts:pkg
openssh-server unknown
## hufu-facts:reboot
rc=127
## hufu-facts:users
## hufu-facts:keys
## hufu-facts:audit
auditd=
rsyslog=
systemd-journald=
## hufu-facts:listen
## hufu-facts:firewall
## hufu-facts:end
`

const containerSnapshot = `## hufu-facts:os
id=debian
version_id=12
kernel=6.18.40.1-microsoft-standard-WSL2
arch=x86_64
## hufu-facts:sshd-ver
OpenSSH_9.2, OpenSSL 3.0.22 25 Aug 2026
## hufu-facts:sshd-conf
port 22
permitrootlogin yes
passwordauthentication yes
maxauthtries 6
## hufu-facts:sshd-files
644 root /etc/ssh/sshd_config
644 root /etc/ssh/sshd_config.d/99-root.conf
rc=0
## hufu-facts:pkg
openssh-server 1:9.2p1-2+deb12u10
## hufu-facts:reboot
rc=127
## hufu-facts:users
## hufu-facts:keys
## hufu-facts:audit
auditd=
rsyslog=
systemd-journald=
## hufu-facts:listen
## hufu-facts:firewall
## hufu-facts:end
`

func runBaseline(t *testing.T, f facts.Facts) map[string]Finding {
	t.Helper()
	chdirTemp(t)
	p, err := LoadPack("ssh-baseline")
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]Finding{}
	for _, finding := range RunPack(p, f) {
		out[finding.ID] = finding
	}
	return out
}

// D-2: a host whose os.id comes in capitals is a supported Linux distribution.
func TestBaselineLinuxLikeAcceptsOpenEuler(t *testing.T) {
	got := runBaseline(t, facts.Parse(wslHostSnapshot, time.Now()))
	if g := got["host.linux-like"]; g.Result != Pass {
		t.Fatalf("host.linux-like = %s (%s)", g.Result, g.Evidence)
	}
	// A snapshot cached before the fix still says "openEuler": the pack's own
	// pattern has to be case-insensitive too, or a stale cache keeps failing.
	stale := sampleFacts()
	stale.OS.ID = "openEuler"
	p, err := LoadPack("ssh-baseline")
	if err != nil {
		t.Fatal(err)
	}
	for _, finding := range RunPack(p, stale) {
		if finding.ID == "host.linux-like" && finding.Result != Pass {
			t.Fatalf("stale snapshot: host.linux-like = %s (%s)", finding.Result, finding.Evidence)
		}
	}
	// A distribution nobody claims support for still fails.
	other := sampleFacts()
	other.OS.ID = "gentoo"
	for _, finding := range RunPack(p, other) {
		if finding.ID == "host.linux-like" && finding.Result != Fail {
			t.Fatalf("gentoo: host.linux-like = %s", finding.Result)
		}
	}
}

// D-7: a clean host the collector could read gets PASS on both account checks
// instead of a SKIP that would never go away.
func TestBaselineAccountChecksPassOnCleanHost(t *testing.T) {
	got := runBaseline(t, facts.Parse(containerSnapshot, time.Now()))
	for _, id := range []string{"account.no-empty-password", "account.no-sudo-nopasswd"} {
		g, ok := got[id]
		if !ok {
			t.Fatalf("%s missing from the pack", id)
		}
		if g.Result != Pass {
			t.Fatalf("%s = %s (%s)", id, g.Result, g.Evidence)
		}
	}
	// A host whose files could not be read stays SKIP: an unreadable host must
	// never look compliant.
	unreadable := facts.Parse(`## hufu-facts:users
UNSUPPORTED: /etc/shadow is not readable
UNSUPPORTED: /etc/sudoers is not readable
## hufu-facts:end
`, time.Now())
	got = runBaseline(t, unreadable)
	for _, id := range []string{"account.no-empty-password", "account.no-sudo-nopasswd"} {
		if g := got[id]; g.Result != Skip {
			t.Fatalf("unreadable host: %s = %s (%s)", id, g.Result, g.Evidence)
		}
	}
}

// D-9: without systemd the service state is unknown, so the audit check skips
// rather than reporting the host as non-compliant.
func TestBaselineAuditCheckSkipsWithoutSystemd(t *testing.T) {
	container := runBaseline(t, facts.Parse(containerSnapshot, time.Now()))
	if g := container["audit.auditd-active"]; g.Result != Skip {
		t.Fatalf("container audit.auditd-active = %s (%s)", g.Result, g.Evidence)
	}
	if g := container["audit.ntp-synchronized"]; g.Result != Skip {
		t.Fatalf("container audit.ntp-synchronized = %s (%s)", g.Result, g.Evidence)
	}
	// systemctl's other way of saying it cannot tell: the literal "unknown".
	unknown := runBaseline(t, facts.Parse("## hufu-facts:audit\nauditd=unknown\n## hufu-facts:end\n", time.Now()))
	if g := unknown["audit.auditd-active"]; g.Result != Skip {
		t.Fatalf("literal unknown: audit.auditd-active = %s (%s)", g.Result, g.Evidence)
	}
	// A host that answered "inactive" is a real failure, not a skip: the key
	// stays in the snapshot and the check still fails on it.
	host := runBaseline(t, facts.Parse(wslHostSnapshot, time.Now()))
	g := host["audit.auditd-active"]
	if g.Result != Fail || !strings.Contains(g.Evidence, `audit.services.auditd = "inactive"`) {
		t.Fatalf("wslhost audit.auditd-active = %s (%s)", g.Result, g.Evidence)
	}
	if g := host["audit.ntp-synchronized"]; g.Result != Pass {
		t.Fatalf("wslhost audit.ntp-synchronized = %s (%s)", g.Result, g.Evidence)
	}
}

// #28: a host that runs systemd but does not install a service reports
// unknown for it (LoadState not-found), so the audit checks on it SKIP
// instead of failing the host for a daemon it never had. A unit that exists
// and is stopped is still a real finding.
func TestAuditChecksSkipUnitsTheHostDoesNotHave(t *testing.T) {
	// openEuler-like: systemd answers, rsyslog is not installed.
	snap := facts.Parse(`## hufu-facts:os
id=openEuler
version_id=24.03
## hufu-facts:audit
auditd=active
rsyslog=unknown
systemd-journald=active
NTPSynchronized=yes
## hufu-facts:end
`, time.Now())
	if g := runBaseline(t, snap)["audit.auditd-active"]; g.Result != Pass {
		t.Fatalf("audit.auditd-active = %s (%s)", g.Result, g.Evidence)
	}

	chdirTemp(t)
	p, err := LoadPack("dengbao-l3")
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, finding := range RunPack(p, snap) {
		switch finding.ID {
		case "db.audit.auditd-active", "db.audit.journald-active":
			seen[finding.ID] = true
			if finding.Result != Pass {
				t.Fatalf("%s = %s (%s)", finding.ID, finding.Result, finding.Evidence)
			}
		case "db.audit.rsyslog-active":
			seen[finding.ID] = true
			if finding.Result != Skip {
				t.Fatalf("db.audit.rsyslog-active = %s (%s), want Skip: the host has no rsyslog unit", finding.Result, finding.Evidence)
			}
		}
	}
	for _, id := range []string{"db.audit.auditd-active", "db.audit.journald-active", "db.audit.rsyslog-active"} {
		if !seen[id] {
			t.Fatalf("%s missing from dengbao-l3", id)
		}
	}

	// The same host with auditd installed but stopped is a real failure.
	down := facts.Parse(`## hufu-facts:audit
auditd=inactive
rsyslog=unknown
systemd-journald=active
## hufu-facts:end
`, time.Now())
	if g := runBaseline(t, down)["audit.auditd-active"]; g.Result != Fail {
		t.Fatalf("audit.auditd-active = %s (%s), want Fail", g.Result, g.Evidence)
	}
}

// The whole pack on the two recorded hosts: the fixes must not lose a verdict.
func TestBaselineOnRecordedHosts(t *testing.T) {
	host := Count(findingsOf(runBaseline(t, facts.Parse(wslHostSnapshot, time.Now()))))
	if host.Pass != 9 || host.Fail != 4 || host.Warn != 0 || host.Skip != 0 {
		t.Fatalf("wslhost counts = %+v", host)
	}
	box := Count(findingsOf(runBaseline(t, facts.Parse(containerSnapshot, time.Now()))))
	if box.Pass != 7 || box.Fail != 3 || box.Warn != 1 || box.Skip != 2 {
		t.Fatalf("container counts = %+v", box)
	}
}

func findingsOf(m map[string]Finding) []Finding {
	out := make([]Finding, 0, len(m))
	for _, f := range m {
		out = append(out, f)
	}
	return out
}

// D-12/D-13: on a host without openssh-server the shell error is not a version
// and the uninstalled package is not a Package entry, so
// pkg.openssh-server-installed fails instead of passing.
func TestBaselineOnHostWithoutSSHd(t *testing.T) {
	snap := facts.Parse(rockySnapshot, time.Now())
	got := runBaseline(t, snap)
	if g := got["pkg.openssh-server-installed"]; g.Result != Fail {
		t.Fatalf("pkg.openssh-server-installed = %s (%s)", g.Result, g.Evidence)
	}
	if g := got["ssh.config-valid"]; g.Result != Fail {
		t.Fatalf("ssh.config-valid = %s (%s)", g.Result, g.Evidence)
	}
	if g := got["host.linux-like"]; g.Result != Pass {
		t.Fatalf("host.linux-like = %s (%s)", g.Result, g.Evidence)
	}
	n := Count(findingsOf(got))
	if n.Pass != 4 || n.Fail != 2 || n.Warn != 0 || n.Skip != 7 {
		t.Fatalf("rocky baseline counts = %+v", n)
	}

	// The version check of dengbao-l3 indexes into the filtered package list;
	// with no package there, the path stops resolving and the check is SKIP --
	// never a panic and never a FAIL.
	chdirTemp(t)
	p, err := LoadPack("dengbao-l3")
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, finding := range RunPack(p, snap) {
		if finding.ID == "db.patch.openssh-version" {
			found = true
			if finding.Result != Skip {
				t.Fatalf("db.patch.openssh-version = %s (%s)", finding.Result, finding.Evidence)
			}
		}
		if finding.ID == "db.sshd.config-valid" && finding.Result != Fail {
			t.Fatalf("db.sshd.config-valid = %s (%s)", finding.Result, finding.Evidence)
		}
	}
	if !found {
		t.Fatal("db.patch.openssh-version missing from dengbao-l3")
	}
}
