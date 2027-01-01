package firewall

import (
	"strings"
	"testing"
)

// The rules table rows of a firewalld zone: interfaces, services, ports and
// rich rules, one row each, with the host's own line and what a delete would
// name.
func TestRulesRowsFirewalld(t *testing.T) {
	raw := `public (active)
  target: default
  icmp-block-inversion: no
  interfaces: eth0 eth1
  sources: 
  services: ssh dhcpv6-client
  ports: 8080/tcp 8000-8010/udp
  protocols: 
  masquerade: no
  forward-ports: 
  source-ports: 
  icmp-blocks: 
  rich rules: 
	rule family="ipv4" source address="10.0.0.0/8" port port="9090" protocol="tcp" accept
	rule family="ipv4" service name="https" drop
`
	r := ParseRules(Firewalld, raw)
	if !r.Parsed {
		t.Fatalf("rules did not parse: %+v", r)
	}
	rows := r.Rows()
	if len(rows) != 8 {
		t.Fatalf("rows = %d, want 8 (2 interfaces, 2 services, 2 ports, 2 rich rules): %+v", len(rows), rows)
	}
	want := []struct {
		kind   RuleKind
		action string
		target string
		source string
		note   string
	}{
		{KindInterface, "accept", "eth0", "", "interfaces"},
		{KindInterface, "accept", "eth1", "", "interfaces"},
		{KindService, "accept", "ssh", "", "services"},
		{KindService, "accept", "dhcpv6-client", "", "services"},
		{KindPort, "accept", "8080/tcp", "", "ports"},
		{KindPort, "accept", "8000-8010/udp", "", "ports"},
		{KindRich, "accept", "9090/tcp", "10.0.0.0/8", "rich rules"},
		{KindRich, "drop", "https", "", "rich rules"},
	}
	for i, w := range want {
		got := rows[i]
		if got.Kind != w.kind || got.Action != w.action || got.Target != w.target ||
			got.Source != w.source || got.Note != w.note {
			t.Errorf("row %d = %+v, want %+v", i, got, w)
		}
		if !got.Deletable || got.Why != "" {
			t.Errorf("row %d (%s) should be deletable: %+v", i, got.Describe(), got)
		}
		if strings.TrimSpace(got.Text) == "" {
			t.Errorf("row %d has no original text", i)
		}
	}
	// The port row keeps the host's own line as its original text.
	if got := rows[4].Text; got != "ports: 8080/tcp 8000-8010/udp" {
		t.Errorf("port row text = %q", got)
	}
	// A rich rule's text is the rule itself, verbatim.
	if got := rows[6].Text; !strings.Contains(got, `port port="9090"`) {
		t.Errorf("rich rule text = %q", got)
	}
}

// A zone whose target is DROP or REJECT shows that verdict as the entries'
// action; the default/ACCEPT targets accept.
func TestRulesRowsFirewalldZoneTarget(t *testing.T) {
	for _, tc := range []struct {
		target string
		want   string
	}{
		{"default", "accept"},
		{"ACCEPT", "accept"},
		{"DROP", "drop"},
		{"%%REJECT%%", "reject"},
	} {
		r := ParseRules(Firewalld, "public (active)\n  target: "+tc.target+"\n  ports: 80/tcp\n")
		rows := r.Rows()
		if len(rows) != 1 || rows[0].Action != tc.want {
			t.Errorf("target %q: rows = %+v, want action %q", tc.target, rows, tc.want)
		}
	}
}

// `ufw status` rows become rows of the table; the ones a ufw delete can spell
// back are deletable, the rest say why.
func TestRulesRowsUfw(t *testing.T) {
	raw := `Status: active
Logging: on (low)
Default: deny (incoming), allow (outgoing), disabled (routed)

To                         Action      From
--                         ------      ----
22/tcp                     ALLOW IN    Anywhere
80,443/tcp                 ALLOW IN    Anywhere
8000:8010/tcp              DENY IN     Anywhere
22/tcp (OpenSSH)           ALLOW IN    Anywhere
8080/tcp                   ALLOW IN    10.0.0.0/8
Anywhere                   DENY IN     203.0.113.5
22/tcp (v6)                ALLOW IN    Anywhere (v6)
Outgoing                   ALLOW FWD   Anywhere
Anywhere on eth0           ALLOW IN    Anywhere
`
	r := ParseRules(Ufw, raw)
	if !r.Parsed {
		t.Fatalf("ufw rules did not parse: %+v", r)
	}
	rows := r.Rows()
	if len(rows) != 9 {
		t.Fatalf("rows = %d, want 9: %+v", len(rows), rows)
	}
	type want struct {
		action, target, source string
		deletable              bool
		why                    string
	}
	wants := []want{
		{"ALLOW IN", "22/tcp", "Anywhere", true, ""},
		{"ALLOW IN", "80,443/tcp", "Anywhere", true, ""},
		{"DENY IN", "8000:8010/tcp", "Anywhere", true, ""},
		{"ALLOW IN", "22/tcp (OpenSSH)", "Anywhere", true, ""},
		{"ALLOW IN", "8080/tcp", "10.0.0.0/8", true, ""},
		{"DENY IN", "Anywhere", "203.0.113.5", true, ""},
		{"ALLOW IN", "22/tcp (v6)", "Anywhere (v6)", true, ""},
		{"ALLOW FWD", "Outgoing", "Anywhere", false, WhyForwardRule},
		{"ALLOW IN", "Anywhere on eth0", "Anywhere", false, WhyUnparsedRule},
	}
	for i, w := range wants {
		got := rows[i]
		if got.Kind != KindUfw || got.Action != w.action || got.Target != w.target || got.Source != w.source {
			t.Errorf("row %d = %+v, want %+v", i, got, w)
		}
		if got.Deletable != w.deletable || got.Why != w.why {
			t.Errorf("row %d (%s): deletable %v why %q, want %v %q", i, got.Describe(), got.Deletable, got.Why, w.deletable, w.why)
		}
		if got.Text == "" {
			t.Errorf("row %d has no original text", i)
		}
	}
	if got := rows[0].Text; got != "22/tcp                     ALLOW IN    Anywhere" {
		t.Errorf("ufw row text = %q, want the host's own line", got)
	}
}

// nftables and iptables have no table rows: their output is shown verbatim and
// this version never writes them.
func TestRulesRowsReadOnlyBackendsHaveNoRows(t *testing.T) {
	nft := ParseRules(Nftables, "table ip filter {\n\tchain input {\n\t\ttcp dport 22 accept\n\t}\n}\n")
	if !nft.Parsed {
		t.Fatalf("nft rules did not parse: %+v", nft)
	}
	if rows := nft.Rows(); len(rows) != 0 {
		t.Fatalf("nftables rows = %+v, want none", rows)
	}
	ipt := ParseRules(Iptables, "-P INPUT ACCEPT\n-A INPUT -p tcp --dport 22 -j ACCEPT\n")
	if rows := ipt.Rows(); len(rows) != 0 {
		t.Fatalf("iptables rows = %+v, want none", rows)
	}
	if rows := (Rules{Backend: Firewalld}).Rows(); len(rows) != 0 {
		t.Fatalf("an unparsed ruleset rows = %+v, want none", rows)
	}
}

// Deleting a firewalld rule: every kind builds the exact firewall-cmd
// commands, permanent with a --reload and temporary without, and nothing is
// sent from this package.
func TestDeletePlanFirewalld(t *testing.T) {
	raw := `public (active)
  target: default
  interfaces: eth0
  services: ssh
  ports: 8080/tcp 8000-8010/udp
  rich rules:
	rule family="ipv4" source address="10.0.0.0/8" port port="9090" protocol="tcp" accept
`
	r := ParseRules(Firewalld, raw)
	rows := r.Rows()

	cases := []struct {
		row       Rule
		permanent bool
		want      []string
	}{
		{rows[0], true, []string{"firewall-cmd --permanent --remove-interface='eth0'", "firewall-cmd --reload"}},
		{rows[0], false, []string{"firewall-cmd --remove-interface='eth0'"}},
		{rows[1], true, []string{"firewall-cmd --permanent --remove-service='ssh'", "firewall-cmd --reload"}},
		{rows[2], true, []string{"firewall-cmd --permanent --remove-port='8080/tcp'", "firewall-cmd --reload"}},
		{rows[3], false, []string{"firewall-cmd --remove-port='8000-8010/udp'"}},
		{rows[4], true, []string{
			`firewall-cmd --permanent --remove-rich-rule='rule family="ipv4" source address="10.0.0.0/8" port port="9090" protocol="tcp" accept'`,
			"firewall-cmd --reload",
		}},
	}
	for _, tc := range cases {
		plan, err := DeletePlan(Firewalld, tc.row, tc.permanent)
		if err != nil {
			t.Fatalf("%s (permanent=%v): %v", tc.row.Describe(), tc.permanent, err)
		}
		if plan.Action != Delete || plan.Backend != Firewalld || plan.Permanent != tc.permanent {
			t.Errorf("%s: plan = %+v", tc.row.Describe(), plan)
		}
		if strings.Join(plan.Commands, " && ") != strings.Join(tc.want, " && ") {
			t.Errorf("%s (permanent=%v) commands = %q, want %q", tc.row.Describe(), tc.permanent, plan.Commands, tc.want)
		}
		if plan.Script() != strings.Join(tc.want, " && ") {
			t.Errorf("%s: Script() = %q", tc.row.Describe(), plan.Script())
		}
	}
}

// Deleting a ufw rule: by its port spec, its from-address, or the full
// "proto/from/to any port" spec; the direction is kept when it is out.
func TestDeletePlanUfw(t *testing.T) {
	raw := `Status: active

To                         Action      From
--                         ------      ----
22/tcp                     ALLOW IN    Anywhere
8000:8010/tcp              DENY IN     Anywhere
22/tcp (OpenSSH)           ALLOW IN    Anywhere
8080/tcp                   ALLOW IN    10.0.0.0/8
22/tcp                     LIMIT IN    10.0.0.0/8
25/tcp                     DENY OUT    Anywhere
Anywhere                   DENY IN     203.0.113.5
22/tcp (v6)                ALLOW IN    Anywhere (v6)
`
	r := ParseRules(Ufw, raw)
	rows := r.Rows()
	wants := []string{
		"ufw delete allow '22/tcp'",
		"ufw delete deny '8000:8010/tcp'",
		"ufw delete allow '22/tcp'",
		"ufw delete allow 'proto tcp from 10.0.0.0/8 to any port 8080'",
		"ufw delete limit 'proto tcp from 10.0.0.0/8 to any port 22'",
		"ufw delete deny out '25/tcp'",
		"ufw delete deny 'from 203.0.113.5'",
		"ufw delete allow '22/tcp'",
	}
	if len(rows) != len(wants) {
		t.Fatalf("rows = %d, want %d: %+v", len(rows), len(wants), rows)
	}
	for i, want := range wants {
		if !rows[i].Deletable {
			t.Fatalf("row %d (%s) is not deletable: why=%q", i, rows[i].Describe(), rows[i].Why)
		}
		plan, err := DeletePlan(Ufw, rows[i], true)
		if err != nil {
			t.Fatalf("row %d (%s): %v", i, rows[i].Describe(), err)
		}
		if len(plan.Commands) != 1 || plan.Commands[0] != want {
			t.Errorf("row %d commands = %q, want [%q]", i, plan.Commands, want)
		}
		if plan.Action != Delete {
			t.Errorf("row %d action = %q, want delete", i, plan.Action)
		}
		// ufw has no runtime/permanent split: permanent makes no difference.
		other, err := DeletePlan(Ufw, rows[i], false)
		if err != nil || strings.Join(other.Commands, " ") != plan.Commands[0] {
			t.Errorf("row %d with permanent=false: %v %q", i, err, other.Commands)
		}
	}
}

// A row this version cannot delete, and every row of a read-only backend, is
// refused with a *DeleteError naming the reason — the window never builds a
// command out of a rule it cannot express.
func TestDeletePlanRefusals(t *testing.T) {
	// ufw forward rules and shapes we cannot spell back.
	ufw := ParseRules(Ufw, "Status: active\n\nTo     Action      From\n--     ------      ----\nOutgoing  ALLOW FWD  Anywhere\nAnywhere on eth0  ALLOW IN  Anywhere\n")
	rows := ufw.Rows()
	if len(rows) != 2 {
		t.Fatalf("ufw rows = %+v", rows)
	}
	for _, row := range rows {
		if row.Deletable {
			t.Fatalf("%s should not be deletable", row.Describe())
		}
		if _, err := DeletePlan(Ufw, row, true); err == nil {
			t.Fatalf("%s: DeletePlan built a plan for a read-only row", row.Describe())
		} else if de, ok := err.(*DeleteError); !ok || de.Reason != DeleteReasonRule {
			t.Fatalf("%s: err = %v, want *DeleteError(%s)", row.Describe(), err, DeleteReasonRule)
		}
	}

	// The read-only backends never get a plan, even for a hand-built row.
	for _, backend := range []string{Nftables, Iptables} {
		row := Rule{Kind: KindPort, Target: "22/tcp", Deletable: true, port: "22/tcp"}
		_, err := DeletePlan(backend, row, true)
		de, ok := err.(*DeleteError)
		if !ok || de.Reason != DeleteReasonBackend {
			t.Fatalf("%s: err = %v, want *DeleteError(%s)", backend, err, DeleteReasonBackend)
		}
	}

	// A row that claims to be deletable but carries no identity, and a
	// tampered ufw spec, are both refused by the validation in DeletePlan.
	if _, err := DeletePlan(Firewalld, Rule{Kind: KindPort, Deletable: true, port: "not-a-port"}, true); err == nil {
		t.Fatal("a bad port spec built a plan")
	}
	if _, err := DeletePlan(Firewalld, Rule{Kind: KindRich, Deletable: true, rich: "rule\nfirewall-cmd --reload"}, true); err == nil {
		t.Fatal("a rich rule with a newline built a plan")
	}
	if _, err := DeletePlan(Ufw, Rule{Kind: KindUfw, Deletable: true, ufwVerb: "allow", ufwSpec: "22/tcp; rm -rf /"}, true); err == nil {
		t.Fatal("an injected ufw spec built a plan")
	}
	if _, err := DeletePlan(Firewalld, Rule{Kind: KindUfw, Deletable: true}, true); err == nil {
		t.Fatal("a ufw row passed as a firewalld rule built a plan")
	}
}

// The ufw delete spells a dual-stack row once (the (v6) marker is dropped) and
// deletes an app-profile rule by the port spec ufw printed beside the profile.
func TestUfwDeleteSpellings(t *testing.T) {
	for _, tc := range []struct {
		rule UfwRule
		verb string
		dir  string
		spec string
		why  string
	}{
		{UfwRule{To: "22/tcp", Action: "ALLOW IN", From: "Anywhere"}, "allow", "", "22/tcp", ""},
		{UfwRule{To: "22/tcp (v6)", Action: "ALLOW IN", From: "Anywhere (v6)"}, "allow", "", "22/tcp", ""},
		{UfwRule{To: "25/tcp", Action: "DENY OUT", From: "Anywhere"}, "deny", "out", "25/tcp", ""},
		{UfwRule{To: "53/udp", Action: "REJECT IN", From: "10.0.0.0/8"}, "reject", "", "proto udp from 10.0.0.0/8 to any port 53", ""},
		{UfwRule{To: "Anywhere", Action: "DENY IN", From: "203.0.113.5"}, "deny", "", "from 203.0.113.5", ""},
		{UfwRule{To: "8000:8010/tcp", Action: "ALLOW IN", From: "10.0.0.0/8"}, "", "", "", WhyUnparsedRule},
		{UfwRule{To: "80,443/tcp", Action: "ALLOW IN", From: "10.0.0.0/8"}, "", "", "", WhyUnparsedRule},
		{UfwRule{To: "Anywhere", Action: "ALLOW IN", From: "Anywhere"}, "", "", "", WhyUnparsedRule},
		{UfwRule{To: "Anywhere", Action: "ALLOW IN", From: "somehost.example"}, "", "", "", WhyUnparsedRule},
		{UfwRule{To: "22/tcp", Action: "ALLOW FWD", From: "Anywhere"}, "", "", "", WhyForwardRule},
		{UfwRule{To: "OpenSSH", Action: "ALLOW IN", From: "Anywhere"}, "", "", "", WhyUnparsedRule},
	} {
		verb, dir, spec, why := ufwDelete(tc.rule)
		if verb != tc.verb || dir != tc.dir || spec != tc.spec || why != tc.why {
			t.Errorf("ufwDelete(%+v) = %q, %q, %q, %q; want %q, %q, %q, %q",
				tc.rule, verb, dir, spec, why, tc.verb, tc.dir, tc.spec, tc.why)
		}
	}
}
