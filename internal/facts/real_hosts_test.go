package facts

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// The fixtures are the blocks the WSL acceptance run recorded (issue #17,
// report §C.1 and §C.2), copied byte for byte so the parser is exercised by
// what a real host prints rather than by a hand-written ideal.

// wslHostFacts is the openEuler 24.03 WSL host: `ID=openEuler` in capitals, an
// empty users block (shadow and sudoers read, nothing found), audit services
// that answered, and an `ss -lntup` block whose first row is the header.
const wslHostFacts = `## hufu-facts:os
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
udp   UNCONN 0      0          127.0.0.1:323       0.0.0.0:*
udp   UNCONN 0      0              [::1]:323          [::]:*
tcp   LISTEN 0      128          0.0.0.0:22        0.0.0.0:*    users:(("sshd",pid=65,fd=3))
tcp   LISTEN 0      4096         0.0.0.0:3000      0.0.0.0:*    users:(("docker-proxy",pid=270,fd=4))
tcp   LISTEN 0      4096         0.0.0.0:7777      0.0.0.0:*    users:(("docker-proxy",pid=253,fd=4))
tcp   LISTEN 0      128             [::]:22           [::]:*    users:(("sshd",pid=65,fd=4))
tcp   LISTEN 0      4096               *:8090            *:*    users:(("onlyoffice-pers",pid=64,fd=3))
## hufu-facts:firewall
table ip nat {
	chain DOCKER {
		iifname "docker0" counter packets 0 bytes 0 return
	}
}
## hufu-facts:end
`

// containerFacts is the debian 12 / ubuntu 24.04 container: no systemd, so
// every audit service answered with an empty string, no `ss` at all (listen
// block empty) and no firewall tool (firewall block empty).
const containerFacts = `## hufu-facts:os
id=debian
version_id=12
kernel=6.18.40.1-microsoft-standard-WSL2
arch=x86_64
## hufu-facts:sshd-ver
OpenSSH_9.2, OpenSSL 3.0.22 25 Aug 2026
## hufu-facts:sshd-conf
port 22
permitrootlogin yes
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
/root/.ssh/authorized_keys ssh-ed25519 ops@laptop
## hufu-facts:audit
auditd=
rsyslog=
systemd-journald=
## hufu-facts:listen
## hufu-facts:firewall
## hufu-facts:end
`

// D-2: os.id is normalised, so a pack's lower-case distribution pattern
// matches openEuler without a case-insensitive regex.
func TestParseOSIDIsLowerCase(t *testing.T) {
	f := Parse(wslHostFacts, time.Now())
	if f.OS.ID != "openeuler" {
		t.Fatalf("os.id = %q, want openeuler", f.OS.ID)
	}
	if f.OS.VersionID != "24.03" || f.OS.Arch != "x86_64" {
		t.Fatalf("os = %+v", f.OS)
	}
	if got := Parse(containerFacts, time.Now()).OS.ID; got != "debian" {
		t.Fatalf("os.id = %q", got)
	}
}

// D-5: the `ss -lntup` header row is not a listening socket.
func TestParseListenDropsSSHeader(t *testing.T) {
	f := Parse(wslHostFacts, time.Now())
	if len(f.Net.Listening) != 7 {
		t.Fatalf("listening = %d rows: %q", len(f.Net.Listening), f.Net.Listening)
	}
	for i, row := range f.Net.Listening {
		if strings.HasPrefix(row, "Netid") {
			t.Fatalf("row %d is the ss header: %q", i, row)
		}
	}
	if !strings.Contains(f.Net.Listening[2], "0.0.0.0:22") {
		t.Fatalf("first tcp row = %q", f.Net.Listening[2])
	}
	// A host with ss and nothing listening keeps an empty list and is not
	// reported as a gap; a host without ss (empty block) is.
	onlyHeader := Parse("## hufu-facts:listen\nNetid State  Recv-Q Send-Q Local Address:Port Peer Address:PortProcess\n## hufu-facts:end\n", time.Now())
	if len(onlyHeader.Net.Listening) != 0 {
		t.Fatalf("header-only listen = %q", onlyHeader.Net.Listening)
	}
	for _, u := range onlyHeader.Unsupported {
		if strings.Contains(u, "ss -lntup") {
			t.Fatalf("ss answered with a header and was still called a gap: %q", u)
		}
	}
	empty := Parse(containerFacts, time.Now())
	if len(empty.Net.Listening) != 0 {
		t.Fatalf("listening = %q", empty.Net.Listening)
	}
	if joined := strings.Join(empty.Unsupported, "\n"); !strings.Contains(joined, "net: `ss -lntup` returned nothing") {
		t.Fatalf("unsupported = %q", joined)
	}
}

// D-11: an empty firewall block is named in Unsupported, the way every other
// unanswered block is.
func TestParseFirewallEmptyIsUnsupported(t *testing.T) {
	box := Parse(containerFacts, time.Now())
	if len(box.Net.Firewall) != 0 {
		t.Fatalf("firewall = %q", box.Net.Firewall)
	}
	joined := strings.Join(box.Unsupported, "\n")
	if !strings.Contains(joined, "net: neither nft, iptables nor firewall-cmd printed anything") {
		t.Fatalf("unsupported = %q", joined)
	}
	host := Parse(wslHostFacts, time.Now())
	if len(host.Net.Firewall) != 5 || !strings.Contains(host.Net.Firewall[0], "table ip nat") {
		t.Fatalf("firewall = %q", host.Net.Firewall)
	}
	for _, u := range host.Unsupported {
		if strings.HasPrefix(u, "net:") {
			t.Fatalf("unexpected net gap on a host that answered: %q", u)
		}
	}
}

// D-9: a host without systemd prints an empty service state. That is "not
// answerable", so the service is left out of the snapshot and the check on it
// skips instead of failing.
func TestParseAuditServicesWithoutSystemd(t *testing.T) {
	box := Parse(containerFacts, time.Now())
	if len(box.Audit.Services) != 0 {
		t.Fatalf("audit.services = %+v, want none", box.Audit.Services)
	}
	if _, ok := Resolve(box, "audit.services.auditd"); ok {
		t.Fatal("an unanswered service must not resolve, a check on it could only FAIL")
	}
	joined := strings.Join(box.Unsupported, "\n")
	if !strings.Contains(joined, "audit: systemctl did not report a service state") {
		t.Fatalf("unsupported = %q", joined)
	}

	host := Parse(wslHostFacts, time.Now())
	if host.Audit.Services["auditd"] != "inactive" || host.Audit.Services["systemd-journald"] != "active" {
		t.Fatalf("audit.services = %+v", host.Audit.Services)
	}
	if host.Audit.NTPSynchronized == nil || !*host.Audit.NTPSynchronized {
		t.Fatalf("ntp = %+v", host.Audit.NTPSynchronized)
	}
	// "unknown" is the other way systemctl says it cannot answer.
	unk := Parse("## hufu-facts:audit\nauditd=unknown\nrsyslog=inactive\n## hufu-facts:end\n", time.Now())
	if _, ok := Resolve(unk, "audit.services.auditd"); ok {
		t.Fatalf("unknown must not resolve: %+v", unk.Audit.Services)
	}
	if unk.Audit.Services["rsyslog"] != "inactive" {
		t.Fatalf("rsyslog = %+v", unk.Audit.Services)
	}
}

// D-7: `account.*` was SKIP on every clean host because the arrays were
// omitted when empty. When the collector read the files the arrays are present
// (empty), so `...count == 0` resolves and passes; when a file could not be
// read the array stays absent and the check stays SKIP.
func TestParseUsersReportsCleanHostAsEmptyNotMissing(t *testing.T) {
	clean := Parse(containerFacts, time.Now())
	if clean.Users.EmptyPassword == nil || clean.Users.SudoNopasswd == nil {
		t.Fatalf("a readable users block must yield present arrays: %+v", clean.Users)
	}
	for _, path := range []string{"users.empty_password.count", "users.sudo_nopasswd.count"} {
		got, ok := Resolve(clean, path)
		if !ok || stringify(got) != "0" {
			t.Fatalf("%s = %v ok=%v, want 0", path, got, ok)
		}
	}
	// The JSON shape has to carry the empty arrays, or a cached snapshot loaded
	// back for `check --facts` would lose them again.
	b, err := json.Marshal(clean)
	if err != nil {
		t.Fatal(err)
	}
	var reread Facts
	if err := json.Unmarshal(b, &reread); err != nil {
		t.Fatal(err)
	}
	if got, ok := Resolve(reread, "users.empty_password.count"); !ok || stringify(got) != "0" {
		t.Fatalf("cached snapshot lost the empty array: %s", b)
	}

	// A non-root probe cannot read either file: SKIP, never a false PASS.
	unreadable := Parse(`## hufu-facts:users
UNSUPPORTED: /etc/shadow is not readable
UNSUPPORTED: /etc/sudoers is not readable
## hufu-facts:end
`, time.Now())
	if _, ok := Resolve(unreadable, "users.empty_password.count"); ok {
		t.Fatal("unreadable /etc/shadow must not resolve a count")
	}
	if _, ok := Resolve(unreadable, "users.sudo_nopasswd.count"); ok {
		t.Fatal("unreadable /etc/sudoers must not resolve a count")
	}
	joined := strings.Join(unreadable.Unsupported, "\n")
	if !strings.Contains(joined, "users: /etc/sudoers is not readable") {
		t.Fatalf("unsupported = %q", joined)
	}

	// Half readable: shadow read, sudoers not. Each check decides on its own.
	half := Parse(`## hufu-facts:users
UNSUPPORTED: /etc/sudoers is not readable
## hufu-facts:end
`, time.Now())
	if got, ok := Resolve(half, "users.empty_password.count"); !ok || stringify(got) != "0" {
		t.Fatalf("shadow side = %v ok=%v", got, ok)
	}
	if _, ok := Resolve(half, "users.sudo_nopasswd.count"); ok {
		t.Fatal("sudoers side must stay unresolved")
	}

	// A snapshot with no users block at all claims nothing.
	absent := Parse("## hufu-facts:os\nid=debian\n## hufu-facts:end\n", time.Now())
	if absent.Users.EmptyPassword != nil || absent.Users.SudoNopasswd != nil {
		t.Fatalf("absent block = %+v", absent.Users)
	}
}

// rockyFacts is the rocky 9.9 container: openssh-server is not installed, so
// `sshd -V` printed the shell's error and the pkg block had no version to
// report. Both must stay out of the snapshot. (issue #17 D-12/D-13)
const rockyFacts = `## hufu-facts:os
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

// D-12: a shell error captured from `sshd -V 2>&1` is not a version, and a
// host without sshd is reported as such instead of "configuration unreadable".
func TestParseSSHdVersionIgnoresShellErrors(t *testing.T) {
	f := Parse(rockyFacts, time.Now())
	if f.SSHd.Version != "" {
		t.Fatalf("sshd.version = %q, want empty", f.SSHd.Version)
	}
	joined := strings.Join(f.Unsupported, "\n")
	if !strings.Contains(joined, "sshd: `sshd -V` printed nothing (sshd not installed?)") {
		t.Fatalf("unsupported = %q", joined)
	}
	if strings.Contains(joined, "configuration unreadable") {
		t.Fatalf("a host without sshd must not be called unreadable: %q", joined)
	}
	// The other branch is still the one for a host that has sshd but cannot
	// read its effective configuration.
	f = Parse(`## hufu-facts:sshd-ver
OpenSSH_9.6p1, OpenSSL 3.5.6 7 Apr 2026
## hufu-facts:sshd-conf
## hufu-facts:end
`, time.Now())
	if f.SSHd.Version != "OpenSSH_9.6p1, OpenSSL 3.5.6 7 Apr 2026" {
		t.Fatalf("sshd.version = %q", f.SSHd.Version)
	}
	if joined := strings.Join(f.Unsupported, "\n"); !strings.Contains(joined, "`sshd -T` returned nothing (configuration unreadable?)") {
		t.Fatalf("unsupported = %q", joined)
	}
	// A banner is taken from whichever line carries it.
	f = Parse("## hufu-facts:sshd-ver\nsh: line 2: warning\nOpenSSH_9.6p1, OpenSSL 3.5.6\n## hufu-facts:end\n", time.Now())
	if f.SSHd.Version != "OpenSSH_9.6p1, OpenSSL 3.5.6" {
		t.Fatalf("sshd.version = %q", f.SSHd.Version)
	}
}

// D-13: a package that is not installed is not a Package entry, so
// pkg.openssh-server-installed cannot pass on a host without openssh-server.
func TestParsePackagesDropsUninstalledAndUnknown(t *testing.T) {
	f := Parse(rockyFacts, time.Now())
	if len(f.Packages) != 0 {
		t.Fatalf("packages = %+v, want none", f.Packages)
	}
	joined := strings.Join(f.Unsupported, "\n")
	if !strings.Contains(joined, "pkg: openssh-server presence unknown (neither rpm nor dpkg-query on this host)") {
		t.Fatalf("unsupported = %q", joined)
	}
	if got, ok := Resolve(f, "packages[?name=='openssh-server'].count"); !ok || stringify(got) != "0" {
		// count 0 is what turns pkg.openssh-server-installed into a FAIL
		// instead of a false PASS or a SKIP.
		t.Fatalf("count = %v ok=%v, want 0", got, ok)
	}
	if _, ok := Resolve(f, "packages[?name=='openssh-server'][0].version"); ok {
		t.Fatal("an uninstalled package has no version to resolve")
	}
	// A snapshot with no pkg block at all claims nothing: the checks stay SKIP.
	absent := Parse("## hufu-facts:os\nid=rocky\n## hufu-facts:end\n", time.Now())
	if absent.Packages != nil {
		t.Fatalf("absent pkg block = %+v", absent.Packages)
	}
	if _, ok := Resolve(absent, "packages[?name=='openssh-server'].count"); ok {
		t.Fatal("an absent pkg block must not resolve a count")
	}
	// The collector's new answer for a package manager that does not know the
	// package.
	f = Parse("## hufu-facts:pkg\nopenssh-server not-installed\n## hufu-facts:end\n", time.Now())
	if len(f.Packages) != 0 {
		t.Fatalf("packages = %+v", f.Packages)
	}
	if joined := strings.Join(f.Unsupported, "\n"); !strings.Contains(joined, "pkg: openssh-server is not installed") {
		t.Fatalf("unsupported = %q", joined)
	}
	// An installed package is still recorded with its version.
	f = Parse("## hufu-facts:pkg\nopenssh-server 9.6p1-29.2403sp4\n## hufu-facts:end\n", time.Now())
	if len(f.Packages) != 1 || f.Packages[0].Version != "9.6p1-29.2403sp4" {
		t.Fatalf("packages = %+v", f.Packages)
	}
	for _, u := range f.Unsupported {
		if strings.HasPrefix(u, "pkg:") {
			t.Fatalf("an installed package must not be reported as a gap: %q", u)
		}
	}
	// A bare name with no second field is "no version reported", kept out too.
	f = Parse("## hufu-facts:pkg\nopenssh-server\n## hufu-facts:end\n", time.Now())
	if len(f.Packages) != 0 {
		t.Fatalf("packages = %+v", f.Packages)
	}
	if joined := strings.Join(f.Unsupported, "\n"); !strings.Contains(joined, "pkg: openssh-server version not reported (no rpm/dpkg-query?)") {
		t.Fatalf("unsupported = %q", joined)
	}
}

// The collector has to gate `sshd -V` on the binary existing and has to tell
// "not installed" apart from "no package manager".
func TestCollectCommandReportsMissingSSHdAndPackage(t *testing.T) {
	if !strings.Contains(CollectCommand, "command -v sshd >/dev/null 2>&1 && sshd -V 2>&1 | head -1") {
		t.Fatal("sshd -V must not run on a host without sshd")
	}
	if !strings.Contains(CollectCommand, "sshd -V 2>&1") {
		t.Fatal("OpenSSH prints its banner to stderr, so stderr must still be captured")
	}
	if !strings.Contains(CollectCommand, `printf '%s %s\n' "$p" "$v"`) {
		t.Fatal("an installed package must be printed as '<name> <version>'")
	}
	if !strings.Contains(CollectCommand, "printf '%s not-installed\\n' \"$p\"") {
		t.Fatal("a package the package manager does not know must be reported as not-installed")
	}
	if !strings.Contains(CollectCommand, "printf '%s unknown\\n' \"$p\"") {
		t.Fatal("a host with neither rpm nor dpkg-query must be reported as unknown")
	}
}

// The collector has to report readability, otherwise the parser cannot tell an
// empty result from a file it never saw.
func TestCollectCommandReportsUsersReadability(t *testing.T) {
	if !strings.Contains(CollectCommand, `if [ -r /etc/sudoers ]; then`) {
		t.Fatal("the collector must say when /etc/sudoers is not readable")
	}
	if !strings.Contains(CollectCommand, "UNSUPPORTED: /etc/sudoers is not readable") {
		t.Fatal("/etc/sudoers readability is not reported")
	}
	if !strings.Contains(CollectCommand, "UNSUPPORTED: /etc/shadow is not readable") {
		t.Fatal("/etc/shadow readability is not reported")
	}
}
