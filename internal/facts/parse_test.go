package facts

import (
	"strings"
	"testing"
	"time"
)

// golden is one complete collector output, the shape the script prints on a
// Debian/Ubuntu host with sshd installed.
const golden = `## hufu-facts:os
id=ubuntu
version_id=24.04
kernel=6.8.0-45-generic
arch=x86_64
## hufu-facts:sshd-ver
OpenSSH_9.6p1 Ubuntu-3ubuntu13.5, OpenSSL 3.0.13 30 Jan 2024
## hufu-facts:sshd-conf
port 22
permitrootlogin yes
passwordauthentication yes
maxauthenticationtries 6
acceptenv LANG
acceptenv LC_*
## hufu-facts:sshd-files
644 root /etc/ssh/sshd_config
600 root /etc/ssh/sshd_config.d/50-cloud-init.conf
rc=0
## hufu-facts:pkg
openssh-server 1:9.6p1-3ubuntu13.5
## hufu-facts:reboot
/var/run/reboot-required
rc=1
## hufu-facts:users
empty:guest
%deploy ALL=(ALL) NOPASSWD: /bin/systemctl restart nginx
## hufu-facts:keys
/root/.ssh/authorized_keys ssh-ed25519 ops@laptop
/home/deploy/.ssh/authorized_keys ssh-rsa deploy key
## hufu-facts:audit
auditd=active
rsyslog=active
systemd-journald=active
NTPSynchronized=yes
## hufu-facts:listen
tcp LISTEN 0 128 0.0.0.0:22 0.0.0.0:*
## hufu-facts:firewall
-A INPUT -p tcp -m tcp --dport 22 -j ACCEPT
## hufu-facts:end
`

func TestParseGolden(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	f := Parse(golden, now)

	if f.SchemaVersion != SchemaVersion || !f.CollectedAt.Equal(now) {
		t.Fatalf("stamp = %d %v", f.SchemaVersion, f.CollectedAt)
	}
	if f.OS.ID != "ubuntu" || f.OS.VersionID != "24.04" || f.OS.Kernel != "6.8.0-45-generic" || f.OS.Arch != "x86_64" {
		t.Fatalf("os = %+v", f.OS)
	}
	if !strings.Contains(f.SSHd.Version, "OpenSSH_9.6p1") {
		t.Fatalf("version = %q", f.SSHd.Version)
	}
	if f.SSHd.Effective["permitrootlogin"] != "yes" || f.SSHd.Effective["port"] != "22" {
		t.Fatalf("effective = %+v", f.SSHd.Effective)
	}
	// Repeated keys keep every value, so a pack can see both acceptenv lines.
	if f.SSHd.Effective["acceptenv"] != "LANG, LC_*" {
		t.Fatalf("acceptenv = %q", f.SSHd.Effective["acceptenv"])
	}
	if f.SSHd.ConfigTestRC != 0 {
		t.Fatalf("config test rc = %d", f.SSHd.ConfigTestRC)
	}
	if len(f.SSHd.Files) != 2 || f.SSHd.Files[0].Mode != "644" || f.SSHd.Files[0].Owner != "root" || f.SSHd.Files[0].Path != "/etc/ssh/sshd_config" {
		t.Fatalf("files = %+v", f.SSHd.Files)
	}
	if len(f.Packages) != 1 || f.Packages[0].Name != "openssh-server" || !strings.HasPrefix(f.Packages[0].Version, "1:9.6p1") {
		t.Fatalf("packages = %+v", f.Packages)
	}
	if !f.Reboot.Required || !f.Reboot.Marker || f.Reboot.NeedsRestartingRC != 1 {
		t.Fatalf("reboot = %+v", f.Reboot)
	}
	if len(f.Users.EmptyPassword) != 1 || f.Users.EmptyPassword[0] != "guest" {
		t.Fatalf("empty passwords = %+v", f.Users.EmptyPassword)
	}
	if len(f.Users.SudoNopasswd) != 1 || !strings.Contains(f.Users.SudoNopasswd[0], "NOPASSWD") {
		t.Fatalf("sudoers = %+v", f.Users.SudoNopasswd)
	}
	if len(f.Keys) != 2 || f.Keys[0].Type != "ssh-ed25519" || f.Keys[0].Comment != "ops@laptop" {
		t.Fatalf("keys = %+v", f.Keys)
	}
	if f.Keys[1].Comment != "deploy key" {
		t.Fatalf("key comment with space = %q", f.Keys[1].Comment)
	}
	if f.Audit.Services["auditd"] != "active" || f.Audit.NTPSynchronized == nil || !*f.Audit.NTPSynchronized {
		t.Fatalf("audit = %+v", f.Audit)
	}
	if len(f.Net.Listening) != 1 || !strings.Contains(f.Net.Listening[0], ":22") {
		t.Fatalf("listening = %+v", f.Net.Listening)
	}
	if len(f.Net.Firewall) != 1 || !strings.Contains(f.Net.Firewall[0], "--dport 22") {
		t.Fatalf("firewall = %+v", f.Net.Firewall)
	}
	if len(f.Unsupported) != 0 {
		t.Fatalf("unsupported = %+v", f.Unsupported)
	}
}

func TestParseUnsupportedSections(t *testing.T) {
	out := `## hufu-facts:os
id=rocky
version_id=9.4
## hufu-facts:sshd-files
rc=127
## hufu-facts:pkg
openssh-server unknown
## hufu-facts:users
UNSUPPORTED: /etc/shadow is not readable
## hufu-facts:reboot
rc=127
## hufu-facts:end
`
	f := Parse(out, time.Now())
	if f.SSHd.Version != "" || len(f.SSHd.Effective) != 0 {
		t.Fatalf("sshd = %+v", f.SSHd)
	}
	if f.SSHd.ConfigTestRC != 127 {
		t.Fatalf("config test rc = %d", f.SSHd.ConfigTestRC)
	}
	if f.Reboot.Required {
		t.Fatalf("rc=127 must not mean reboot required: %+v", f.Reboot)
	}
	if len(f.Packages) != 0 {
		// A package the host could not look up is not a Package entry: one with
		// an empty version made pkg.openssh-server-installed pass. (#17 D-13)
		t.Fatalf("unknown-version package must not be recorded: %+v", f.Packages)
	}
	joined := strings.Join(f.Unsupported, "\n")
	for _, want := range []string{"sshd:", "pkg: openssh-server", "users: /etc/shadow is not readable", "net:"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("unsupported %q missing %q", joined, want)
		}
	}
}

// The facts collector and the health sampler must never share a marker.
func TestFactsMarkerIsNotTheHealthMarker(t *testing.T) {
	if strings.Contains(CollectCommand, "## hufu:") {
		t.Fatal("facts script contains the health marker")
	}
	if n := strings.Count(CollectCommand, Marker); n < 10 {
		t.Fatalf("expected at least 10 marker blocks, found %d", n)
	}
	if Marker == "## hufu:" {
		t.Fatal("marker must differ from internal/health's prefix")
	}
}

func TestCollectCommandForQuotesPackages(t *testing.T) {
	cmd := CollectCommandFor(Options{Packages: []string{"nginx", "it's"}})
	if !strings.Contains(cmd, `for p in 'nginx' 'it'\''s'; do`) {
		t.Fatalf("packages not quoted: %s", cmd)
	}
	if CollectCommandFor(Options{}) != CollectCommand {
		t.Fatal("empty options must return the default command")
	}
	if CollectCommandFor(Options{Packages: []string{"  "}}) != CollectCommand {
		t.Fatal("blank package names must be ignored")
	}
	// A package name cannot smuggle a second command past the quoting.
	evil := CollectCommandFor(Options{Packages: []string{"x; rm -rf /"}})
	if !strings.Contains(evil, "for p in 'x; rm -rf /'; do") {
		t.Fatalf("package name must stay inside single quotes: %s", evil)
	}
}
