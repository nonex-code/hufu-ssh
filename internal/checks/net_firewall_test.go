package checks

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/facts"
)

// issue #41: the net-firewall pack reports two checks from the derived
// net.ssh_unfirewalled / net.unfirewalled arrays.

func loadNetFirewall(t *testing.T) Pack {
	t.Helper()
	chdirTemp(t)
	p, err := LoadPack("net-firewall")
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func netFirewallFindings(t *testing.T, p Pack, snapshot string) map[string]Finding {
	t.Helper()
	out := map[string]Finding{}
	for _, f := range RunPack(p, facts.Parse(snapshot, time.Now())) {
		out[f.ID] = f
	}
	return out
}

func TestNetFirewallPackChecks(t *testing.T) {
	p := loadNetFirewall(t)
	if p.ID != "net-firewall" || p.Title == "" || len(p.Checks) != 2 {
		t.Fatalf("pack = %+v", p)
	}
	for _, c := range p.Checks {
		if c.Title == "" || c.Control == "" || c.Severity == "" {
			t.Fatalf("check %s is missing title, severity or control: %+v", c.ID, c)
		}
	}
	ids := strings.Join(ListPacks(), ",")
	if !strings.Contains(ids, "net-firewall") {
		t.Fatalf("net-firewall not listed among packs: %s", ids)
	}

	// Pass: SSH's configured port is accepted, every listener is allowed.
	allowed := `## hufu-facts:sshd-conf
port 22
## hufu-facts:listen
tcp   LISTEN 0      128    0.0.0.0:22    0.0.0.0:*    users:(("sshd",pid=65,fd=3))
## hufu-facts:firewall
-P INPUT DROP
-A INPUT -p tcp -m tcp --dport 22 -j ACCEPT
## hufu-facts:end
`
	got := netFirewallFindings(t, p, allowed)
	for _, id := range []string{"net.ssh-port-allowed", "net.listening-unfirewalled"} {
		if g := got[id]; g.Result != Pass {
			t.Fatalf("%s = %s (%s), want PASS", id, g.Result, g.Evidence)
		}
	}

	// Fail: the firewall accepts only 8080; the SSH port and a 3000 listener
	// are listening without an allowing rule.
	denied := `## hufu-facts:sshd-conf
port 22
## hufu-facts:listen
tcp   LISTEN 0      128    0.0.0.0:22    0.0.0.0:*    users:(("sshd",pid=65,fd=3))
tcp   LISTEN 0      128    0.0.0.0:3000  0.0.0.0:*    users:(("app",pid=66,fd=3))
## hufu-facts:firewall
-P INPUT DROP
-A INPUT -p tcp -m tcp --dport 8080 -j ACCEPT
## hufu-facts:end
`
	got = netFirewallFindings(t, p, denied)
	if g := got["net.ssh-port-allowed"]; g.Result != Fail || !strings.Contains(g.Evidence, "net.ssh_unfirewalled.count = 1") {
		t.Fatalf("net.ssh-port-allowed = %s (%s), want FAIL with count 1", g.Result, g.Evidence)
	}
	if g := got["net.listening-unfirewalled"]; g.Result != Fail || !strings.Contains(g.Evidence, "net.unfirewalled.count = 2") {
		t.Fatalf("net.listening-unfirewalled = %s (%s), want FAIL with count 2", g.Result, g.Evidence)
	}

	// Skip: no firewall answered (a container without nft/iptables/firewalld),
	// so the snapshot carries no derived arrays and neither check may guess.
	noFirewall := `## hufu-facts:sshd-conf
port 22
## hufu-facts:listen
tcp   LISTEN 0      128    0.0.0.0:22    0.0.0.0:*    users:(("sshd",pid=65,fd=3))
## hufu-facts:firewall
## hufu-facts:end
`
	got = netFirewallFindings(t, p, noFirewall)
	for _, id := range []string{"net.ssh-port-allowed", "net.listening-unfirewalled"} {
		if g := got[id]; g.Result != Skip || !strings.Contains(g.Evidence, "is not present in the snapshot") {
			t.Fatalf("%s = %s (%s), want SKIP", id, g.Result, g.Evidence)
		}
	}

	// Skip: the firewall block answered but only holds a docker nat table, so
	// which ports INPUT allows is still unknown.
	natOnly := `## hufu-facts:sshd-conf
port 22
## hufu-facts:listen
tcp   LISTEN 0      128    0.0.0.0:22    0.0.0.0:*    users:(("sshd",pid=65,fd=3))
## hufu-facts:firewall
table ip nat {
	chain DOCKER {
		iifname "docker0" counter packets 0 bytes 0 return
	}
}
## hufu-facts:end
`
	got = netFirewallFindings(t, p, natOnly)
	for _, id := range []string{"net.ssh-port-allowed", "net.listening-unfirewalled"} {
		if g := got[id]; g.Result != Skip {
			t.Fatalf("%s = %s (%s), want SKIP on a nat-only nft ruleset", id, g.Result, g.Evidence)
		}
	}
}

// A snapshot cached before schema 3 has no derived arrays; facts.Load does not
// check schema_version, so the pack itself must keep both checks SKIP instead
// of reporting the host as compliant.
func TestNetFirewallPackSkipsOldSchemaSnapshot(t *testing.T) {
	p := loadNetFirewall(t)
	old := `{
  "schema_version": 2,
  "collected_at": "2026-01-02T03:04:05Z",
  "net": {
    "listening": ["tcp LISTEN 0 128 0.0.0.0:22 0.0.0.0:*"],
    "firewall": ["-P INPUT DROP", "-A INPUT -p tcp -m tcp --dport 22 -j ACCEPT"]
  }
}`
	path := filepath.Join(t.TempDir(), "old.json")
	if err := os.WriteFile(path, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	snap, err := facts.LoadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	findings := RunPack(p, snap)
	if len(findings) != 2 {
		t.Fatalf("findings = %+v", findings)
	}
	for _, f := range findings {
		if f.Result != Skip {
			t.Fatalf("%s = %s (%s), want SKIP on an old schema-2 snapshot", f.ID, f.Result, f.Evidence)
		}
	}
}
