package firewall

import (
	"strings"
	"testing"
)

// ── probe ───────────────────────────────────────────────────────────────────

// A host running firewalld: it is in force even though nft can also answer.
const probeFirewalldRunning = `## hufu-fw:firewalld
installed=1
rc=0
out=running
service=active
## hufu-fw:ufw
installed=1
rc=0
out=Status: inactive
service=active (exited)
## hufu-fw:nftables
installed=1
rc=0
out=table ip filter {
lines=12
service=active
## hufu-fw:iptables
installed=1
rc=0
out=-P INPUT ACCEPT
rules=3
## hufu-fw:end
`

func TestParseProbeFirewalldIsEffective(t *testing.T) {
	p := ParseProbe(probeFirewalldRunning)
	if p.Effective != Firewalld {
		t.Fatalf("Effective = %q, want firewalld", p.Effective)
	}
	fw, ok := p.Tool(Firewalld)
	if !ok || !fw.Installed || !fw.Active || fw.State != "" || fw.Service != "active" || fw.Note != "running" {
		t.Fatalf("firewalld tool = %+v (ok=%v)", fw, ok)
	}
	ufw, _ := p.Tool(Ufw)
	if !ufw.Installed || ufw.Active || ufw.Note != "Status: inactive" {
		t.Fatalf("ufw tool = %+v", ufw)
	}
	nft, _ := p.Tool(Nftables)
	if !nft.Installed || !nft.Active {
		t.Fatalf("nftables tool = %+v, want installed and in force (12 lines)", nft)
	}
	ipt, _ := p.Tool(Iptables)
	if !ipt.Installed || !ipt.Active {
		t.Fatalf("iptables tool = %+v, want installed with 3 rules", ipt)
	}
	if got := len(p.Installed()); got != 4 {
		t.Fatalf("Installed() = %d tools, want 4", got)
	}
	if p.Tools[0].Name != Firewalld || p.Tools[3].Name != Iptables {
		t.Fatalf("tool order = %v", p.Tools)
	}
}

// firewalld installed but not running: ufw is the one in force.
const probeUfwActive = `## hufu-fw:firewalld
installed=1
rc=252
out=not running
service=inactive
## hufu-fw:ufw
installed=1
rc=0
out=Status: active
service=active
## hufu-fw:nftables
installed=0
## hufu-fw:iptables
installed=1
rc=0
out=-P INPUT ACCEPT
rules=0
## hufu-fw:end
`

func TestParseProbeUfwIsEffective(t *testing.T) {
	p := ParseProbe(probeUfwActive)
	if p.Effective != Ufw {
		t.Fatalf("Effective = %q, want ufw", p.Effective)
	}
	fw, _ := p.Tool(Firewalld)
	if fw.Active || fw.State != "" {
		t.Fatalf("firewalld = %+v, want installed and not running", fw)
	}
	ufw, _ := p.Tool(Ufw)
	if !ufw.Active {
		t.Fatalf("ufw = %+v, want active", ufw)
	}
	nft, _ := p.Tool(Nftables)
	if nft.Installed {
		t.Fatalf("nftables = %+v, want not installed", nft)
	}
	ipt, _ := p.Tool(Iptables)
	if !ipt.Installed || ipt.Active {
		t.Fatalf("iptables = %+v, want installed with no rules (not in force)", ipt)
	}
}

// nftables holds rules and iptables can only say "not permitted": the kernel
// tables are nft's.
const probeNftActive = `## hufu-fw:firewalld
installed=0
## hufu-fw:ufw
installed=0
## hufu-fw:nftables
installed=1
rc=0
out=table inet filter {
lines=7
service=inactive
## hufu-fw:iptables
installed=1
rc=1
out=iptables v1.8.7 (nf_tables): Could not fetch rule set generation id: Permission denied (you must be root)
rules=0
## hufu-fw:end
`

func TestParseProbeNftEffectiveAndIptablesPermission(t *testing.T) {
	p := ParseProbe(probeNftActive)
	if p.Effective != Nftables {
		t.Fatalf("Effective = %q, want nftables", p.Effective)
	}
	nft, _ := p.Tool(Nftables)
	if !nft.Active || nft.State != "" {
		t.Fatalf("nftables = %+v", nft)
	}
	ipt, _ := p.Tool(Iptables)
	if ipt.Active || ipt.State != StatePermission {
		t.Fatalf("iptables = %+v, want StatePermission", ipt)
	}
	if !strings.Contains(ipt.Note, "Permission denied") {
		t.Fatalf("iptables note = %q, want the tool's own words", ipt.Note)
	}
}

// iptables with rules and nothing else readable is the one in force.
const probeIptablesActive = `## hufu-fw:firewalld
installed=0
## hufu-fw:ufw
installed=0
## hufu-fw:nftables
installed=0
## hufu-fw:iptables
installed=1
rc=0
out=-P INPUT DROP
rules=2
## hufu-fw:end
`

func TestParseProbeIptablesIsTheLastEffectiveBackend(t *testing.T) {
	p := ParseProbe(probeIptablesActive)
	if p.Effective != Iptables {
		t.Fatalf("Effective = %q, want iptables", p.Effective)
	}
}

func TestParseProbeNothingInstalled(t *testing.T) {
	const out = `## hufu-fw:firewalld
installed=0
## hufu-fw:ufw
installed=0
## hufu-fw:nftables
installed=0
## hufu-fw:iptables
installed=0
## hufu-fw:end
`
	p := ParseProbe(out)
	if p.Effective != "" {
		t.Fatalf("Effective = %q, want none", p.Effective)
	}
	if n := len(p.Installed()); n != 0 {
		t.Fatalf("Installed() = %d, want 0", n)
	}
	if len(p.Tools) != len(Backends) {
		t.Fatalf("Tools = %d, want one entry per backend", len(p.Tools))
	}
	for _, tool := range p.Tools {
		if tool.Installed || tool.Active || tool.State != "" {
			t.Fatalf("tool = %+v, want the zero value", tool)
		}
	}
}

// Everything installed but nothing readable without root: every tool says so
// in its own words, and no backend is claimed to be in force.
const probePermission = `## hufu-fw:firewalld
installed=1
rc=0
out=not running
service=inactive
## hufu-fw:ufw
installed=1
rc=1
out=ERROR: You need to be root to run this script
service=inactive
## hufu-fw:nftables
installed=1
rc=1
out=Error: Could not process rule: Operation not permitted
lines=0
service=inactive
## hufu-fw:iptables
installed=1
rc=1
out=iptables v1.8.7 (nf_tables): Permission denied (you must be root)
rules=0
## hufu-fw:end
`

func TestParseProbePermissionAndNotRunning(t *testing.T) {
	p := ParseProbe(probePermission)
	if p.Effective != "" {
		t.Fatalf("Effective = %q, want none when nothing can be read", p.Effective)
	}
	if n := len(p.Installed()); n != 4 {
		t.Fatalf("Installed() = %d, want 4", n)
	}
	fw, _ := p.Tool(Firewalld)
	if fw.Active || fw.State != "" {
		t.Fatalf("firewalld = %+v, want installed, not running", fw)
	}
	for _, name := range []string{Ufw, Nftables, Iptables} {
		tool, _ := p.Tool(name)
		if tool.Active {
			t.Fatalf("%s = %+v, a refused read must not read as in force", name, tool)
		}
		if tool.State != StatePermission {
			t.Fatalf("%s state = %q, want %q (note %q)", name, tool.State, StatePermission, tool.Note)
		}
	}
	ufw, _ := p.Tool(Ufw)
	if !strings.Contains(ufw.Note, "You need to be root") {
		t.Fatalf("ufw note = %q, want the refusal verbatim", ufw.Note)
	}
}

func TestParseProbeTolerantOfMissingSectionsAndCRLF(t *testing.T) {
	// Only one section answered, and with CRLF line endings (a Windows host
	// or a proxy that rewrote the newlines).
	out := "## hufu-fw:iptables\r\ninstalled=1\r\nrc=0\r\nout=-P INPUT ACCEPT\r\nrules=1\r\n## hufu-fw:end\r\n"
	p := ParseProbe(out)
	if p.Effective != Iptables {
		t.Fatalf("Effective = %q, want iptables from a partial answer", p.Effective)
	}
	if len(p.Tools) != len(Backends) {
		t.Fatalf("Tools = %d, want every backend present", len(p.Tools))
	}
	if fw, _ := p.Tool(Firewalld); fw.Installed {
		t.Fatalf("firewalld = %+v, want not installed from a missing section", fw)
	}
	if ipt, _ := p.Tool(Iptables); ipt.Note != "-P INPUT ACCEPT" || !ipt.Active {
		t.Fatalf("iptables = %+v (CRLF must not leak into the note)", ipt)
	}
}

func TestParseProbeFirewalldUnitActiveWithoutRunningState(t *testing.T) {
	// An old firewalld whose --state printed nothing: the unit state is the
	// next best evidence that it is up.
	const out = `## hufu-fw:firewalld
installed=1
rc=0
out=
service=active
## hufu-fw:ufw
installed=0
## hufu-fw:nftables
installed=0
## hufu-fw:iptables
installed=0
## hufu-fw:end
`
	p := ParseProbe(out)
	if p.Effective != Firewalld {
		t.Fatalf("Effective = %q, want firewalld from an active unit", p.Effective)
	}
}

func TestProbeCommandCoversEveryBackend(t *testing.T) {
	for _, want := range []string{
		Marker + "firewalld", "firewall-cmd --state", "systemctl is-active firewalld",
		Marker + "ufw", "ufw status", "systemctl is-active ufw",
		Marker + "nftables", "nft list ruleset",
		Marker + "iptables", "iptables -S",
		Marker + "end",
	} {
		if !strings.Contains(ProbeCommand, want) {
			t.Errorf("ProbeCommand does not run %q", want)
		}
	}
	for _, changing := range []string{"--add-port", "--remove-port", " allow ", " delete ", " -A ", " -D ", " -F ", "flush", "reload"} {
		if strings.Contains(ProbeCommand, changing) {
			t.Errorf("ProbeCommand must stay read-only, found %q", changing)
		}
	}
}

// ── read commands ───────────────────────────────────────────────────────────

func TestReadCommandPerBackend(t *testing.T) {
	want := map[string]string{
		Firewalld: "firewall-cmd --list-all",
		Ufw:       "ufw status verbose",
		Nftables:  "nft list ruleset",
		Iptables:  "iptables -S",
	}
	for backend, cmd := range want {
		if got := ReadCommand(backend); got != cmd {
			t.Errorf("ReadCommand(%q) = %q, want %q", backend, got, cmd)
		}
	}
	if ReadCommand("pf") != "" {
		t.Errorf("ReadCommand of an unknown backend = %q, want empty", ReadCommand("pf"))
	}
}

func TestWritableIsOnlyFirewalldAndUfw(t *testing.T) {
	if !Writable(Firewalld) || !Writable(Ufw) {
		t.Fatal("firewalld and ufw must be writable")
	}
	if Writable(Nftables) || Writable(Iptables) {
		t.Fatal("nftables and iptables are read-only in this version")
	}
}

// ── parsers ─────────────────────────────────────────────────────────────────

const firewalldListAll = `public (active)
  target: default
  icmp-block-inversion: no
  interfaces: eth0
  sources: 
  services: ssh dhcpv6-client
  ports: 8080/tcp 8443/tcp
  protocols: 
  masquerade: no
  forward-ports: 
  source-ports: 
  icmp-blocks: 
  rich rules: 
	rule family="ipv4" source address="192.168.10.0/24" port port="3306" protocol="tcp" accept
`

func TestParseFirewalld(t *testing.T) {
	r := ParseRules(Firewalld, firewalldListAll)
	if !r.Parsed {
		t.Fatalf("firewalld output was not parsed: %+v", r)
	}
	if r.Zone != "public" || !r.ZoneActive {
		t.Fatalf("zone = %q active = %v", r.Zone, r.ZoneActive)
	}
	if r.Target != "default" {
		t.Fatalf("target = %q", r.Target)
	}
	if len(r.Interfaces) != 1 || r.Interfaces[0] != "eth0" {
		t.Fatalf("interfaces = %v", r.Interfaces)
	}
	if strings.Join(r.Services, ",") != "ssh,dhcpv6-client" {
		t.Fatalf("services = %v", r.Services)
	}
	if strings.Join(r.Ports, ",") != "8080/tcp,8443/tcp" {
		t.Fatalf("ports = %v", r.Ports)
	}
	if len(r.RichRules) != 1 || !strings.Contains(r.RichRules[0], `port="3306"`) {
		t.Fatalf("rich rules = %v", r.RichRules)
	}
}

func TestParseFirewalldInactiveZoneAndGarbage(t *testing.T) {
	r := ParseRules(Firewalld, "work (inactive)\n  target: %%REJECT%%\n  services: \n  ports: \n  rich rules: \n")
	if !r.Parsed || r.Zone != "work" || r.ZoneActive || r.Target != "%%REJECT%%" {
		t.Fatalf("zone = %q active = %v target = %q parsed = %v", r.Zone, r.ZoneActive, r.Target, r.Parsed)
	}
	if len(r.Services) != 0 || len(r.Ports) != 0 || len(r.RichRules) != 0 {
		t.Fatalf("empty fields must stay empty: %+v", r)
	}
	// A refusal or anything the parser does not recognise stays raw.
	raw := "Authorization failed\n"
	r = ParseRules(Firewalld, raw)
	if r.Parsed {
		t.Fatal("a refusal must not parse as a zone")
	}
	if r.Raw != raw {
		t.Fatalf("raw = %q, want the output kept", r.Raw)
	}
}

const ufwVerbose = `Status: active
Logging: on (low)
Default: deny (incoming), allow (outgoing), disabled (routed)
New profiles: skip

To                         Action      From
--                         ------      ----
22/tcp                     ALLOW IN    Anywhere
80,443/tcp (Nginx Full)    ALLOW IN    Anywhere
8080/tcp                   DENY IN     10.0.0.0/8
22/tcp (v6)                ALLOW IN    Anywhere (v6)
`

func TestParseUfwVerbose(t *testing.T) {
	r := ParseRules(Ufw, ufwVerbose)
	if !r.Parsed || r.Status != "active" {
		t.Fatalf("parsed = %v status = %q", r.Parsed, r.Status)
	}
	if r.DefaultIn != "deny" || r.DefaultOut != "allow" {
		t.Fatalf("defaults = %q / %q", r.DefaultIn, r.DefaultOut)
	}
	if len(r.UfwRules) != 4 {
		t.Fatalf("rules = %d, want 4: %+v", len(r.UfwRules), r.UfwRules)
	}
	want := []UfwRule{
		{To: "22/tcp", Action: "ALLOW IN", From: "Anywhere"},
		{To: "80,443/tcp (Nginx Full)", Action: "ALLOW IN", From: "Anywhere"},
		{To: "8080/tcp", Action: "DENY IN", From: "10.0.0.0/8"},
		{To: "22/tcp (v6)", Action: "ALLOW IN", From: "Anywhere (v6)"},
	}
	for i, w := range want {
		if r.UfwRules[i] != w {
			t.Errorf("rule %d = %+v, want %+v", i, r.UfwRules[i], w)
		}
	}
	for _, rule := range r.UfwRules {
		if rule.Number != 0 {
			t.Errorf("verbose output has no numbers, got %d in %+v", rule.Number, rule)
		}
	}
}

const ufwNumbered = `Status: active

     To                         Action      From
     --                         ------      ----
[ 1] 22/tcp                     ALLOW IN    Anywhere
[ 2] 80/tcp                     ALLOW IN    Anywhere
[ 3] 443/tcp                    ALLOW IN    Anywhere (v6)
[ 4] 53                         ALLOW IN    192.168.1.0/24
`

func TestParseUfwNumbered(t *testing.T) {
	r := ParseRules(Ufw, ufwNumbered)
	if !r.Parsed || len(r.UfwRules) != 4 {
		t.Fatalf("parsed = %v rules = %d: %+v", r.Parsed, len(r.UfwRules), r.UfwRules)
	}
	for i, want := range []UfwRule{
		{Number: 1, To: "22/tcp", Action: "ALLOW IN", From: "Anywhere"},
		{Number: 2, To: "80/tcp", Action: "ALLOW IN", From: "Anywhere"},
		{Number: 3, To: "443/tcp", Action: "ALLOW IN", From: "Anywhere (v6)"},
		{Number: 4, To: "53", Action: "ALLOW IN", From: "192.168.1.0/24"},
	} {
		if r.UfwRules[i] != want {
			t.Errorf("rule %d = %+v, want %+v", i, r.UfwRules[i], want)
		}
	}
}

func TestParseUfwInactiveAndRefusal(t *testing.T) {
	r := ParseRules(Ufw, "Status: inactive\n")
	if !r.Parsed || r.Status != "inactive" || len(r.UfwRules) != 0 {
		t.Fatalf("inactive = %+v", r)
	}
	raw := "ERROR: You need to be root to run this script\n"
	r = ParseRules(Ufw, raw)
	if r.Parsed {
		t.Fatalf("a root refusal must not parse: %+v", r)
	}
	if r.Raw != raw {
		t.Fatalf("raw = %q, want the refusal kept verbatim", r.Raw)
	}
}

const nftRuleset = `table ip filter {
	chain input {
		type filter hook input priority filter; policy accept;
		iif "lo" accept
		tcp dport 22 accept
		ct state established,related accept
	}
	chain forward {
		type filter hook forward priority filter; policy accept;
	}
}
table ip6 nat {
	set blocked {
		type ipv6_addr
	}
	chain prerouting {
		type nat hook prerouting priority dstnat; policy accept;
	}
}
`

func TestParseNftTablesChainsAndSets(t *testing.T) {
	r := ParseRules(Nftables, nftRuleset)
	if !r.Parsed {
		t.Fatalf("nft ruleset was not parsed: %+v", r)
	}
	if len(r.Tables) != 2 {
		t.Fatalf("tables = %d, want 2: %+v", len(r.Tables), r.Tables)
	}
	if r.Tables[0].Name != "ip filter" || r.Tables[1].Name != "ip6 nat" {
		t.Fatalf("table names = %q, %q", r.Tables[0].Name, r.Tables[1].Name)
	}
	in := r.Tables[0].Chains[0]
	if in.Name != "input" || len(in.Rules) != 4 {
		t.Fatalf("input chain = %+v", in)
	}
	if in.Rules[2] != "tcp dport 22 accept" {
		t.Fatalf("rule[2] = %q, want the dport rule", in.Rules[2])
	}
	if got := r.Tables[0].Chains[1]; got.Name != "forward" || len(got.Rules) != 1 {
		t.Fatalf("forward chain = %+v (a closed chain must not collect the next one's rules)", got)
	}
	// The set block inside table ip6 nat must not close the table early: the
	// prerouting chain after it is still found.
	if len(r.Tables[1].Chains) != 1 || r.Tables[1].Chains[0].Name != "prerouting" {
		t.Fatalf("ip6 nat chains = %+v, want prerouting after the set block", r.Tables[1].Chains)
	}
}

func TestParseNftEmptyAndRefusal(t *testing.T) {
	if r := ParseRules(Nftables, ""); r.Parsed || r.Raw != "" {
		t.Fatalf("empty output = %+v, want unparsed and empty raw", r)
	}
	raw := "Error: Could not process rule: Operation not permitted\n"
	r := ParseRules(Nftables, raw)
	if r.Parsed || r.Raw != raw {
		t.Fatalf("refusal = %+v, want unparsed with raw kept", r)
	}
}

const iptablesS = `-P INPUT DROP
-P FORWARD DROP
-P OUTPUT ACCEPT
-A INPUT -p tcp -m tcp --dport 22 -j ACCEPT
-A INPUT -i lo -j ACCEPT
-A INPUT -j DROP
`

func TestParseIptables(t *testing.T) {
	r := ParseRules(Iptables, iptablesS)
	if !r.Parsed {
		t.Fatalf("iptables -S was not parsed: %+v", r)
	}
	if len(r.Policies) != 3 {
		t.Fatalf("policies = %+v", r.Policies)
	}
	if r.Policies[0] != (Policy{Chain: "INPUT", Target: "DROP"}) || r.Policies[2] != (Policy{Chain: "OUTPUT", Target: "ACCEPT"}) {
		t.Fatalf("policies = %+v", r.Policies)
	}
	if len(r.Chains) != 3 || !strings.Contains(r.Chains[0], "--dport 22 -j ACCEPT") {
		t.Fatalf("chains = %v", r.Chains)
	}
}

func TestParseIptablesRefusal(t *testing.T) {
	raw := "iptables v1.8.7 (nf_tables): Could not fetch rule set generation id: Permission denied (you must be root)\n"
	r := ParseRules(Iptables, raw)
	if r.Parsed || len(r.Policies) != 0 || len(r.Chains) != 0 {
		t.Fatalf("refusal parsed: %+v", r)
	}
	if r.Raw != raw {
		t.Fatalf("raw = %q, want the refusal kept", r.Raw)
	}
}

// ── validation and plans ────────────────────────────────────────────────────

func TestValidateTargetAcceptsAndNormalises(t *testing.T) {
	cases := []struct{ port, proto, want string }{
		{"8080", "tcp", "8080/tcp"},
		{" 1 ", "UDP", "1/udp"},
		{"65535", "sctp", "65535/sctp"},
		{"65535", "dccp", "65535/dccp"},
		{"8000-8010", "tcp", "8000-8010/tcp"},
		{" 080 ", "tcp", "80/tcp"},
		{"1-1", "udp", "1-1/udp"},
		{"1-65535", "tcp", "1-65535/tcp"},
	}
	for _, c := range cases {
		got, err := ValidateTarget(c.port, c.proto)
		if err != nil {
			t.Errorf("ValidateTarget(%q, %q) refused: %v", c.port, c.proto, err)
			continue
		}
		if got.Spec() != c.want {
			t.Errorf("ValidateTarget(%q, %q) = %q, want %q", c.port, c.proto, got.Spec(), c.want)
		}
	}
}

func TestValidateTargetRefusesWithAReason(t *testing.T) {
	cases := []struct{ port, proto, reason string }{
		{"", "tcp", ReasonPortSyntax},
		{"abc", "tcp", ReasonPortSyntax},
		{"8080/tcp", "tcp", ReasonPortSyntax},
		{"22; rm -rf /", "tcp", ReasonPortSyntax},
		{"+80", "tcp", ReasonPortSyntax},
		{"-80", "tcp", ReasonPortSyntax},
		{"80-", "tcp", ReasonPortSyntax},
		{"1-2-3", "tcp", ReasonPortSyntax},
		{"0", "tcp", ReasonPortRange},
		{"65536", "tcp", ReasonPortRange},
		{"70000", "udp", ReasonPortRange},
		{"8010-8000", "tcp", ReasonPortRange},
		{"0-10", "tcp", ReasonPortRange},
		{"1-70000", "tcp", ReasonPortRange},
		{"8080", "", ReasonProto},
		{"8080", "icmp", ReasonProto},
		{"8080", "tcp udp", ReasonProto},
	}
	for _, c := range cases {
		_, err := ValidateTarget(c.port, c.proto)
		if err == nil {
			t.Errorf("ValidateTarget(%q, %q) was accepted", c.port, c.proto)
			continue
		}
		te, ok := err.(*TargetError)
		if !ok {
			t.Errorf("ValidateTarget(%q, %q) error = %T, want *TargetError", c.port, c.proto, err)
			continue
		}
		if te.Reason != c.reason {
			t.Errorf("ValidateTarget(%q, %q) reason = %q, want %q (%v)", c.port, c.proto, te.Reason, c.reason, err)
		}
	}
}

func TestBuildPlanFirewalld(t *testing.T) {
	p, err := BuildPlan(Firewalld, Open, "8080", "tcp", true)
	if err != nil {
		t.Fatal(err)
	}
	if got := p.Script(); got != "firewall-cmd --permanent --add-port='8080/tcp' && firewall-cmd --reload" {
		t.Fatalf("permanent open = %q", got)
	}
	if !p.Permanent {
		t.Fatal("plan lost its permanent flag")
	}

	p, err = BuildPlan(Firewalld, Close, "8080-8090", "udp", false)
	if err != nil {
		t.Fatal(err)
	}
	if got := p.Script(); got != "firewall-cmd --remove-port='8080-8090/udp'" {
		t.Fatalf("runtime close = %q", got)
	}
	if len(p.Commands) != 1 {
		t.Fatalf("a runtime change must not reload: %v", p.Commands)
	}

	p, err = BuildPlan(Firewalld, Close, "22", "tcp", true)
	if err != nil {
		t.Fatal(err)
	}
	if got := p.Script(); got != "firewall-cmd --permanent --remove-port='22/tcp' && firewall-cmd --reload" {
		t.Fatalf("permanent close = %q", got)
	}
}

func TestBuildPlanUfwUsesRuleMatchAndColonRange(t *testing.T) {
	p, err := BuildPlan(Ufw, Open, "8080", "tcp", false)
	if err != nil {
		t.Fatal(err)
	}
	if got := p.Script(); got != "ufw allow '8080/tcp'" {
		t.Fatalf("ufw open = %q", got)
	}
	if p.Permanent {
		t.Fatal("ufw rules are persistent; the plan must not claim --permanent")
	}
	p, err = BuildPlan(Ufw, Close, "8080", "tcp", true)
	if err != nil {
		t.Fatal(err)
	}
	// Delete matches the rule by name: a row number shifts with every change.
	if got := p.Script(); got != "ufw delete allow '8080/tcp'" {
		t.Fatalf("ufw close = %q", got)
	}
	p, err = BuildPlan(Ufw, Open, "8000-8010", "udp", false)
	if err != nil {
		t.Fatal(err)
	}
	if got := p.Script(); got != "ufw allow '8000:8010/udp'" {
		t.Fatalf("ufw range open = %q", got)
	}
}

func TestBuildPlanRefusesReadOnlyBackendsAndBadInput(t *testing.T) {
	for _, backend := range []string{Nftables, Iptables, "pf"} {
		if _, err := BuildPlan(backend, Open, "8080", "tcp", false); err == nil {
			t.Errorf("BuildPlan(%q) was accepted; only firewalld and ufw are writable", backend)
		}
	}
	if _, err := BuildPlan(Firewalld, Action("toggle"), "8080", "tcp", false); err == nil {
		t.Error("an unknown action was accepted")
	}
	_, err := BuildPlan(Firewalld, Open, "70000", "tcp", false)
	te, ok := err.(*TargetError)
	if !ok || te.Reason != ReasonPortRange {
		t.Fatalf("bad port error = %v, want a range refusal", err)
	}
	if _, err := BuildPlan(Ufw, Open, "22; rm -rf /", "tcp", false); err == nil {
		t.Error("a shell injection in the port was accepted")
	}
}

func TestShellQuoteWrapsForPOSIXShell(t *testing.T) {
	if got := shellQuote("8080/tcp"); got != "'8080/tcp'" {
		t.Fatalf("shellQuote = %q", got)
	}
	if got := shellQuote("a'b"); got != `'a'\''b'` {
		t.Fatalf("shellQuote of a quote = %q", got)
	}
}
