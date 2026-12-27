package facts

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// collector wraps the three blocks the derivation reads in the marker shape
// the collector prints.
func collector(sshdConf, listen, firewall string) string {
	var b strings.Builder
	b.WriteString("## hufu-facts:os\nid=ubuntu\n")
	b.WriteString("## hufu-facts:sshd-conf\n")
	b.WriteString(sshdConf)
	b.WriteString("## hufu-facts:listen\n")
	b.WriteString(listen)
	b.WriteString("## hufu-facts:firewall\n")
	b.WriteString(firewall)
	b.WriteString("## hufu-facts:end\n")
	return b.String()
}

// The rows below are what `ss -lntup` prints on a host with sshd, a docker
// proxy, a loopback-only cupsd and a systemd-resolved stub; the loopback
// sockets need no firewall rule and are not reported.
const listenRows = `Netid State  Recv-Q Send-Q Local Address:Port Peer Address:PortProcess
tcp   LISTEN 0      128          0.0.0.0:22        0.0.0.0:*    users:(("sshd",pid=65,fd=3))
tcp   LISTEN 0      4096         0.0.0.0:3000      0.0.0.0:*    users:(("docker-proxy",pid=270,fd=4))
tcp   LISTEN 0      128             [::]:22           [::]:*    users:(("sshd",pid=65,fd=4))
tcp   LISTEN 0      4096               *:8090            *:*    users:(("onlyoffice-pers",pid=64,fd=3))
tcp   LISTEN 0      128        127.0.0.1:631       0.0.0.0:*    users:(("cupsd",pid=12,fd=3))
tcp   LISTEN 0      128   127.0.0.53%lo:53          0.0.0.0:*    users:(("systemd-resolve",pid=9,fd=3))
udp   UNCONN 0      0          127.0.0.1:323       0.0.0.0:*
udp   UNCONN 0      0          0.0.0.0:5353        0.0.0.0:*
`

// iptablesFirewall is `iptables -S` with the default DROP policy: SSH, HTTP
// and HTTPS are accepted, the two remaining listeners are not.
const iptablesFirewall = `-P INPUT DROP
-P FORWARD DROP
-P OUTPUT ACCEPT
-A INPUT -i lo -j ACCEPT
-A INPUT -m conntrack --ctstate ESTABLISHED,RELATED -j ACCEPT
-A INPUT -p tcp -m tcp --dport 22 -j ACCEPT
-A INPUT -p tcp -m multiport --dports 80,443 -j ACCEPT
-A INPUT -j REJECT --reject-with icmp-host-prohibited
`

// firewalldFirewall is `firewall-cmd --list-all`: the standard ssh service
// opens 22/tcp, a port list opens 8080 and a range, and one rich rule opens
// 9100 for a subnet.
const firewalldFirewall = `public (active)
  target: default
  icmp-block-inversion: no
  interfaces: eth0
  sources:
  services: ssh dhcpv6-client
  ports: 8080/tcp 9000-9002/tcp
  protocols:
  masquerade: no
  forward-ports:
  source-ports:
  icmp-blocks:
  rich rules:
	rule family="ipv4" source address="192.168.1.0/24" port port="9100" protocol="tcp" accept
`

// nftFirewall is `nft list ruleset` with a default-drop input chain: 22, an
// anonymous set {80, 443} and a range are accepted.
const nftFirewall = `table inet filter {
	chain input {
		type filter hook input priority filter; policy drop;
		iif "lo" accept
		ct state established,related accept
		tcp dport 22 accept
		tcp dport { 80, 443 } accept
		tcp dport 8000-8005 accept
	}
}
`

func TestDeriveNetPortsIPTables(t *testing.T) {
	f := Parse(collector("port 22\n", listenRows, iptablesFirewall), time.Now())
	if got, want := f.Net.Unfirewalled, []string{"3000/tcp", "8090/tcp"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("unfirewalled = %v, want %v", got, want)
	}
	if f.Net.SSHUnfirewalled == nil || len(f.Net.SSHUnfirewalled) != 0 {
		t.Fatalf("ssh_unfirewalled = %v (nil means SKIP), want an empty array", f.Net.SSHUnfirewalled)
	}
}

func TestDeriveNetPortsFirewalld(t *testing.T) {
	listen := `Netid State  Recv-Q Send-Q Local Address:Port Peer Address:PortProcess
tcp   LISTEN 0      128          0.0.0.0:22        0.0.0.0:*    users:(("sshd",pid=65,fd=3))
tcp   LISTEN 0      128          0.0.0.0:8080      0.0.0.0:*    users:(("httpd",pid=70,fd=3))
tcp   LISTEN 0      128          0.0.0.0:9001      0.0.0.0:*    users:(("app",pid=71,fd=3))
tcp   LISTEN 0      128          0.0.0.0:9100      0.0.0.0:*    users:(("node-exporter",pid=72,fd=3))
tcp   LISTEN 0      128          0.0.0.0:3000      0.0.0.0:*    users:(("docker-proxy",pid=73,fd=3))
`
	f := Parse(collector("port 22\n", listen, firewalldFirewall), time.Now())
	if got, want := f.Net.Unfirewalled, []string{"3000/tcp"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("unfirewalled = %v, want %v", got, want)
	}
	if f.Net.SSHUnfirewalled == nil || len(f.Net.SSHUnfirewalled) != 0 {
		t.Fatalf("ssh_unfirewalled = %v, want an empty array", f.Net.SSHUnfirewalled)
	}
}

func TestDeriveNetPortsNFT(t *testing.T) {
	listen := `Netid State  Recv-Q Send-Q Local Address:Port Peer Address:PortProcess
tcp   LISTEN 0      128          0.0.0.0:22        0.0.0.0:*    users:(("sshd",pid=65,fd=3))
tcp   LISTEN 0      128          0.0.0.0:80        0.0.0.0:*    users:(("nginx",pid=66,fd=3))
tcp   LISTEN 0      128          0.0.0.0:443       0.0.0.0:*    users:(("nginx",pid=66,fd=4))
tcp   LISTEN 0      128          0.0.0.0:8003      0.0.0.0:*    users:(("app",pid=67,fd=3))
tcp   LISTEN 0      128          0.0.0.0:9999      0.0.0.0:*    users:(("app",pid=67,fd=4))
`
	f := Parse(collector("port 22\n", listen, nftFirewall), time.Now())
	if got, want := f.Net.Unfirewalled, []string{"9999/tcp"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("unfirewalled = %v, want %v", got, want)
	}
	if f.Net.SSHUnfirewalled == nil || len(f.Net.SSHUnfirewalled) != 0 {
		t.Fatalf("ssh_unfirewalled = %v, want an empty array", f.Net.SSHUnfirewalled)
	}
}

// A ruleset whose input chain jumps to a chain holding the accept rules must
// not be read as "nothing is allowed".
func TestDeriveNetPortsNFTFollowsJumps(t *testing.T) {
	fw := `table inet filter {
	chain input {
		type filter hook input priority 0; policy drop;
		jump services
	}
	chain services {
		tcp dport 22 accept
	}
}
`
	listen := "tcp   LISTEN 0 128 0.0.0.0:22 0.0.0.0:*\n"
	f := Parse(collector("port 22\n", listen, fw), time.Now())
	if f.Net.Unfirewalled == nil || len(f.Net.Unfirewalled) != 0 {
		t.Fatalf("unfirewalled = %v, want an empty array", f.Net.Unfirewalled)
	}
	if f.Net.SSHUnfirewalled == nil || len(f.Net.SSHUnfirewalled) != 0 {
		t.Fatalf("ssh_unfirewalled = %v, want an empty array", f.Net.SSHUnfirewalled)
	}
}

// Two Port directives are joined by parseSSHd ("22, 2222"); a firewall that
// only accepts 22 leaves 2222 unfirewalled.
func TestDeriveNetPortsMultipleSSHPorts(t *testing.T) {
	fw := `-P INPUT DROP
-A INPUT -p tcp -m tcp --dport 22 -j ACCEPT
`
	listen := "tcp   LISTEN 0 128 0.0.0.0:22 0.0.0.0:*\n"
	f := Parse(collector("port 22\nport 2222\n", listen, fw), time.Now())
	if got, want := f.Net.SSHUnfirewalled, []string{"2222/tcp"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("ssh_unfirewalled = %v, want %v", got, want)
	}
}

// A policy-ACCEPT firewall allows every port; the empty arrays must be
// present (not omitted), so a compliant host gets PASS on `.count == 0`.
func TestDeriveNetPortsAllAllowedAndCacheRoundTrip(t *testing.T) {
	fw := `-P INPUT ACCEPT
-P FORWARD ACCEPT
-P OUTPUT ACCEPT
`
	listen := "tcp   LISTEN 0 128 0.0.0.0:22 0.0.0.0:*\n"
	f := Parse(collector("port 22\n", listen, fw), time.Now())
	if f.Net.Unfirewalled == nil || len(f.Net.Unfirewalled) != 0 {
		t.Fatalf("unfirewalled = %v, want an empty array", f.Net.Unfirewalled)
	}
	if f.Net.SSHUnfirewalled == nil || len(f.Net.SSHUnfirewalled) != 0 {
		t.Fatalf("ssh_unfirewalled = %v, want an empty array", f.Net.SSHUnfirewalled)
	}
	got, ok := Resolve(f, "net.unfirewalled.count")
	if !ok || stringify(got) != "0" {
		t.Fatalf("net.unfirewalled.count = %v ok=%v, want 0", got, ok)
	}
	// The cached JSON has to keep the empty arrays, or a snapshot loaded back
	// with `check --facts` would turn PASS into SKIP.
	b, err := json.Marshal(f)
	if err != nil {
		t.Fatal(err)
	}
	var reread Facts
	if err := json.Unmarshal(b, &reread); err != nil {
		t.Fatal(err)
	}
	if got, ok := Resolve(reread, "net.ssh_unfirewalled.count"); !ok || stringify(got) != "0" {
		t.Fatalf("cached snapshot lost the empty array: %s", b)
	}
}

// When the firewall block cannot be interpreted, the derived arrays stay
// absent: the checks reading them are SKIP, never a false PASS or FAIL.
func TestDeriveNetPortsSkipsWhenFirewallUndecidable(t *testing.T) {
	listen := "tcp   LISTEN 0 128 0.0.0.0:22 0.0.0.0:*\n"

	cases := map[string]string{
		// `nft list ruleset` answered, but the ruleset only has a docker nat
		// table: nothing here says what INPUT allows.
		"nft without input hook": `table ip nat {
	chain DOCKER {
		iifname "docker0" counter packets 0 bytes 0 return
	}
}
`,
		// A firewalld service outside the known table opens an unknown port.
		"unknown firewalld service": `public (active)
  target: default
  services: ssh nginx-custom
  ports:
  rich rules:
`,
		// A named port the model cannot resolve.
		"unknown nft port name": `table inet filter {
	chain input {
		type filter hook input priority filter; policy drop;
		tcp dport nosuchservice accept
	}
}
`,
		// An accept rule whose match is not understood (a source address in a
		// rich rule) is not a claim about one port.
		"firewalld source-only rich accept": `public (active)
  target: default
  services: ssh
  ports:
  rich rules:
	rule family="ipv4" source address="10.0.0.0/8" accept
`,
		// `iptables -S` without the `-P INPUT` line does not state a policy.
		"iptables without policy": "-A INPUT -p tcp -m tcp --dport 22 -j ACCEPT\n",
	}
	for name, fw := range cases {
		t.Run(name, func(t *testing.T) {
			f := Parse(collector("port 22\n", listen, fw), time.Now())
			if f.Net.Unfirewalled != nil || f.Net.SSHUnfirewalled != nil {
				t.Fatalf("derived a verdict from an undecidable block: unfirewalled=%v ssh=%v",
					f.Net.Unfirewalled, f.Net.SSHUnfirewalled)
			}
			for _, path := range []string{"net.unfirewalled.count", "net.ssh_unfirewalled.count"} {
				if v, ok := Resolve(f, path); ok {
					t.Fatalf("%s resolved to %v, want SKIP", path, v)
				}
			}
		})
	}
}

// No firewall at all (a container without nft/iptables/firewall-cmd) and an
// empty listen block stay SKIP too; no new net gap is invented on top of the
// collector's own note.
func TestDeriveNetPortsEmptyBlocksStaySkip(t *testing.T) {
	f := Parse(collector("port 22\n", "", ""), time.Now())
	if f.Net.Unfirewalled != nil || f.Net.SSHUnfirewalled != nil {
		t.Fatalf("empty blocks derived a verdict: %+v", f.Net)
	}
	// Only the collector's two notes are present (listen and firewall blocks
	// returned nothing); the derivation adds none of its own.
	netNotes := []string{}
	for _, u := range f.Unsupported {
		if strings.HasPrefix(u, "net:") {
			netNotes = append(netNotes, u)
		}
	}
	if len(netNotes) != 2 || !strings.Contains(netNotes[0], "ss -lntup") || !strings.Contains(netNotes[1], "neither nft") {
		t.Fatalf("net unsupported notes = %q, want just the collector's two", netNotes)
	}
}

// A listening block with only the ss header answered and found nothing to
// listen: there is no port to cross-check, so net.unfirewalled stays SKIP,
// while the configured SSH port can still be judged against the firewall.
func TestDeriveNetPortsHeaderOnlyListen(t *testing.T) {
	fw := `-P INPUT DROP
-A INPUT -p tcp -m tcp --dport 22 -j ACCEPT
`
	header := "Netid State  Recv-Q Send-Q Local Address:Port Peer Address:PortProcess\n"
	f := Parse(collector("port 22\n", header, fw), time.Now())
	if len(f.Net.Listening) != 0 {
		t.Fatalf("listening = %q", f.Net.Listening)
	}
	if f.Net.Unfirewalled != nil {
		t.Fatalf("unfirewalled = %v, want nil (no listening row to judge)", f.Net.Unfirewalled)
	}
	if f.Net.SSHUnfirewalled == nil || len(f.Net.SSHUnfirewalled) != 0 {
		t.Fatalf("ssh_unfirewalled = %v, want an empty array", f.Net.SSHUnfirewalled)
	}
}

// A snapshot cached by an older build (schema 2) has no derived arrays. It
// must read back as undecidable (SKIP), never as a clean host -- facts.Load
// does not compare schema_version, so the nil arrays are the only guard.
func TestOldCacheSnapshotWithoutDerivedFieldsStaysSkip(t *testing.T) {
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
	f, err := LoadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if f.SchemaVersion != 2 || f.Net.Unfirewalled != nil || f.Net.SSHUnfirewalled != nil {
		t.Fatalf("old snapshot loaded as %+v", f.Net)
	}
	for _, p := range []string{"net.unfirewalled.count", "net.ssh_unfirewalled.count"} {
		if v, ok := Resolve(f, p); ok {
			t.Fatalf("%s resolved to %v on an old snapshot, want SKIP", p, v)
		}
	}
}

// The collector keeps only the first 50 firewall lines; a cut ruleset may
// lack the allow rule, so nothing is derived from it.
func TestDeriveNetPortsFirewallTruncated(t *testing.T) {
	fw := strings.Repeat("-A INPUT -p tcp -m tcp --dport 22 -j ACCEPT\n", fwLineLimit)
	listen := "tcp   LISTEN 0 128 0.0.0.0:22 0.0.0.0:*\n"
	f := Parse("## hufu-facts:sshd-conf\nport 22\n## hufu-facts:listen\n"+listen+
		"## hufu-facts:firewall\n"+fw+"## hufu-facts:end\n", time.Now())
	if len(f.Net.Firewall) < fwLineLimit {
		t.Fatalf("fixture did not reach the limit: %d lines", len(f.Net.Firewall))
	}
	if f.Net.Unfirewalled != nil || f.Net.SSHUnfirewalled != nil {
		t.Fatalf("derived a verdict from a cut firewall block: %+v", f.Net)
	}
}
