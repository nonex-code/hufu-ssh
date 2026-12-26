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
	// A host that answered "inactive" is a real failure, not a skip.
	host := runBaseline(t, facts.Parse(wslHostSnapshot, time.Now()))
	g := host["audit.auditd-active"]
	if g.Result != Fail || strings.Contains(g.Evidence, `= ""`) {
		t.Fatalf("wslhost audit.auditd-active = %s (%s)", g.Result, g.Evidence)
	}
	if g := host["audit.ntp-synchronized"]; g.Result != Pass {
		t.Fatalf("wslhost audit.ntp-synchronized = %s (%s)", g.Result, g.Evidence)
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
