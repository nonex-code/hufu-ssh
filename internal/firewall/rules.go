package firewall

import (
	"regexp"
	"strconv"
	"strings"
)

// This file is the management half of the 防火墙 tab: it turns a parsed ruleset
// into the rows of the rules table (one row per rule, with the rule's own text
// and whether this version can delete it) and builds the plan-first delete
// commands for the two backends that may be changed (firewalld and ufw).
//
// It is language-free like the rest of the package: a row carries the host's
// own words and reason codes, and the window words the codes.
//
// Which rules can be deleted is decided here, not in the window:
//
//   - firewalld: a port (8080/tcp, 8000-8010/udp), a service (ssh), an
//     interface (eth0) and a rich rule (removed by its verbatim text) are all
//     expressible with firewall-cmd's own --remove-* switches, so they are
//     deletable.
//   - ufw: a rule printed by `ufw status` whose To/From/Action we can spell
//     back into a ufw rule spec is deletable (see ufwDelete); a forward (FWD)
//     rule or a shape this version cannot spell back is listed read-only.
//   - nftables and iptables: never writable, so they have no rows at all — the
//     window shows their output verbatim and offers no button.

// RuleKind names what one row of a rules table is, in the backend's own
// language: one entry of a firewalld zone, or one row of `ufw status`.
type RuleKind string

const (
	KindPort      RuleKind = "port"      // firewalld ports: 8080/tcp, 8000-8010/udp
	KindService   RuleKind = "service"   // firewalld services: ssh
	KindInterface RuleKind = "interface" // firewalld interfaces: eth0
	KindRich      RuleKind = "rich"      // one firewalld rich rule
	KindUfw       RuleKind = "ufw"       // one row of `ufw status`
)

// Why a rule row is offered read-only (Rule.Why). The window turns each code
// into its own sentence; the package never writes prose.
const (
	WhyReadOnlyBackend = "read_only_backend" // this version never writes this backend
	WhyUnparsedRule    = "unparsed_rule"     // a shape this version cannot spell back into a rule spec
	WhyForwardRule     = "forward_rule"      // a ufw FWD (route) rule
)

// Rule is one row of a backend's rules table: the four columns the window
// shows (动作 / 端口或目标 / 来源 / 备注), the rule's own text verbatim for the
// open row's 原文 block, whether this version can build a delete plan for it,
// and — when it cannot — the reason code.
//
// The unexported fields are the identity DeletePlan rebuilds the command from.
// The window only carries the row back to DeletePlan; it never builds a
// command out of it itself.
type Rule struct {
	Kind   RuleKind
	Action string // 动作: "accept" / "drop" / "reject" (firewalld) or "ALLOW IN" … (ufw)
	Target string // 端口或目标: "8080/tcp", "ssh", "eth0", the ufw To column
	Source string // 来源: a rich rule's source address, the ufw From column, "" when any
	Note   string // 备注: the host's own field name (firewalld) or the rule number (ufw)
	Text   string // 原文: the host's own line(s) for this rule
	// Deletable reports whether DeletePlan can express this rule; Why says
	// why not when it cannot.
	Deletable bool
	Why       string

	// The identity DeletePlan validates again.
	port    string // firewalld port spec (validated by ValidateTarget)
	service string // firewalld service name
	iface   string // firewalld interface name
	rich    string // firewalld rich rule, verbatim
	ufwVerb string // ufw: allow | deny | reject | limit
	ufwDir  string // ufw: "" (in) or "out"
	ufwSpec string // ufw: the rule spec after the verb, validated
}

// Rows lists a backend's rules as the rows of a table, one per entry:
// firewalld's interfaces, services, ports and rich rules (in that order), and
// every row of `ufw status`. A rule a delete cannot express is still listed,
// with Deletable false and Why set. nftables and iptables have no rows: their
// output is a language this version only shows verbatim.
func (r Rules) Rows() []Rule {
	if !r.Parsed {
		return nil
	}
	switch r.Backend {
	case Firewalld:
		return firewalldRows(r)
	case Ufw:
		return ufwRows(r)
	}
	return nil
}

func firewalldRows(r Rules) []Rule {
	action := firewalldZoneAction(r.Target)
	var rows []Rule
	for _, name := range r.Interfaces {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		row := Rule{
			Kind: KindInterface, Action: action, Target: name, Note: "interfaces",
			Text: firewalldFieldLine(r.Raw, "interfaces", name), iface: name,
		}
		if validName(name) {
			row.Deletable = true
		} else {
			row.Why = WhyUnparsedRule
		}
		rows = append(rows, row)
	}
	for _, name := range r.Services {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		row := Rule{
			Kind: KindService, Action: action, Target: name, Note: "services",
			Text: firewalldFieldLine(r.Raw, "services", name), service: name,
		}
		if validName(name) {
			row.Deletable = true
		} else {
			row.Why = WhyUnparsedRule
		}
		rows = append(rows, row)
	}
	for _, spec := range r.Ports {
		spec = strings.TrimSpace(spec)
		if spec == "" {
			continue
		}
		row := Rule{
			Kind: KindPort, Action: action, Target: spec, Note: "ports",
			Text: firewalldFieldLine(r.Raw, "ports", spec), port: spec,
		}
		if _, err := parsePortSpec(spec); err == nil {
			row.Deletable = true
		} else {
			row.Why = WhyUnparsedRule
		}
		rows = append(rows, row)
	}
	for _, text := range r.RichRules {
		text = strings.TrimSpace(text)
		if text == "" {
			continue
		}
		row := Rule{
			Kind: KindRich, Action: richAction(text), Target: richTarget(text),
			Source: richSource(text), Note: "rich rules", Text: text, rich: text,
		}
		if !strings.ContainsAny(text, "\r\n") {
			row.Deletable = true
		} else {
			row.Why = WhyUnparsedRule
		}
		rows = append(rows, row)
	}
	return rows
}

// ufwRows lists the parsed rows of `ufw status`: the number in 备注, To in 目标,
// Action in 动作 and From in 来源, with the host's own line as 原文. Which ones
// can be deleted is decided by ufwDelete.
func ufwRows(r Rules) []Rule {
	rows := make([]Rule, 0, len(r.UfwRules))
	for _, u := range r.UfwRules {
		row := Rule{
			Kind: KindUfw, Action: u.Action, Target: u.To, Source: u.From,
			Text: ufwRawLine(r.Raw, u),
		}
		if u.Number > 0 {
			row.Note = strconv.Itoa(u.Number)
		}
		verb, dir, spec, why := ufwDelete(u)
		if why != "" {
			row.Why = why
		} else {
			row.Deletable = true
			row.ufwVerb, row.ufwDir, row.ufwSpec = verb, dir, spec
		}
		rows = append(rows, row)
	}
	return rows
}

// firewalldZoneAction is the action a zone entry effectively carries: the
// zone's target when it names one of the three verdicts, accept otherwise
// (target: default and ACCEPT both accept).
func firewalldZoneAction(target string) string {
	switch strings.ToUpper(strings.TrimSpace(target)) {
	case "DROP":
		return "drop"
	case "REJECT", "%%REJECT%%":
		return "reject"
	}
	return "accept"
}

// firewalldFieldLine finds the line of `firewall-cmd --list-all` that carries
// one entry of a field ("ports: 8080/tcp 9090/udp" for 8080/tcp), so the open
// row shows the host's own line; an entry that cannot be found is shown alone.
func firewalldFieldLine(raw, field, entry string) string {
	for _, line := range strings.Split(raw, "\n") {
		t := strings.TrimSpace(strings.TrimRight(line, "\r"))
		key, val, ok := strings.Cut(t, ":")
		if !ok || strings.TrimSpace(key) != field {
			continue
		}
		for _, f := range strings.Fields(val) {
			if f == entry {
				return t
			}
		}
	}
	return entry
}

// ufwRawLine finds the line of `ufw status` that parsed to rule, so the open
// row shows the host's own words; a rule that cannot be matched back is spelled
// from its three columns.
func ufwRawLine(raw string, rule UfwRule) string {
	for _, line := range strings.Split(raw, "\n") {
		t := strings.TrimSpace(strings.TrimRight(line, "\r"))
		if t == "" {
			continue
		}
		m := ufwRowRe.FindStringSubmatch(t)
		if m == nil {
			continue
		}
		got := UfwRule{To: strings.TrimSpace(m[2]), Action: m[3] + " " + m[4], From: strings.TrimSpace(m[5])}
		if m[1] != "" {
			got.Number, _ = strconv.Atoi(m[1])
		}
		if got == rule {
			return t
		}
	}
	return strings.Join([]string{rule.To, rule.Action, rule.From}, " ")
}

// The words a firewalld rich rule can end a clause with.
var richActions = []string{"accept", "reject", "drop", "mark", "limit", "log", "audit"}

var (
	richPortRe    = regexp.MustCompile(`\bport\s+port="([^"]+)"\s+protocol="([^"]+)"`)
	richServiceRe = regexp.MustCompile(`\bservice\s+name="([^"]+)"`)
	richSourceRe  = regexp.MustCompile(`\bsource\s+(?:address|ipset|mac)="([^"]+)"`)
	richActionRe  = regexp.MustCompile(`\b(` + strings.Join(richActions, "|") + `)\b`)
)

// richAction is the verdict a rich rule names (accept / drop / reject / mark /
// limit / log / audit), or "" when the rule holds none of them.
func richAction(text string) string {
	if m := richActionRe.FindStringSubmatch(strings.ToLower(text)); m != nil {
		return m[1]
	}
	return ""
}

// richTarget is what a rich rule is about, in the rules table's shape: the
// port pair ("8080/tcp"), the service name, or "" when the rule targets
// something this version does not summarise (the open row shows the text).
func richTarget(text string) string {
	if m := richPortRe.FindStringSubmatch(text); m != nil {
		return m[1] + "/" + m[2]
	}
	if m := richServiceRe.FindStringSubmatch(text); m != nil {
		return m[1]
	}
	return ""
}

// richSource is the source a rich rule restricts to (an address, an ipset name
// or a MAC), or "" when it restricts none.
func richSource(text string) string {
	if m := richSourceRe.FindStringSubmatch(text); m != nil {
		return m[1]
	}
	return ""
}

// ── deleting a rule ─────────────────────────────────────────────────────────

// Why a delete plan was refused (the window words these codes).
const (
	DeleteReasonBackend = "delete_backend" // this version does not write the backend
	DeleteReasonRule    = "delete_rule"    // the rule cannot be expressed as a delete
)

// DeleteError says that one rule row cannot be turned into a delete plan, with
// the reason code and the rule's target for the window to name.
type DeleteError struct {
	Reason string
	Detail string
}

func (e *DeleteError) Error() string { return e.Reason + ": " + e.Detail }

// DeletePlan validates one rule row and builds the exact commands that delete
// it — the same plan-first shape as BuildPlan: nothing is sent here, and the
// caller shows the commands and asks 确认 before running them.
//
// Only firewalld and ufw may be changed in this version; a row of another
// backend or a row that does not say Deletable is refused with a *DeleteError.
//
// firewalld (permanent is the same switch BuildPlan takes; a permanent change
// is followed by --reload):
//
//	port      firewall-cmd --permanent --remove-port='8080/tcp'
//	service   firewall-cmd --permanent --remove-service='ssh'
//	interface firewall-cmd --permanent --remove-interface='eth0'
//	rich      firewall-cmd --permanent --remove-rich-rule='<the rule, verbatim>'
//
// ufw (always persistent: ufw has no runtime/permanent split):
//
//	ufw delete allow '22/tcp'
//	ufw delete deny 'from 203.0.113.5'
//	ufw delete allow 'proto tcp from 10.0.0.0/8 to any port 22'
func DeletePlan(backend string, rule Rule, permanent bool) (Plan, error) {
	if !Writable(backend) {
		return Plan{}, &DeleteError{Reason: DeleteReasonBackend, Detail: backend}
	}
	if !rule.Deletable {
		return Plan{}, &DeleteError{Reason: DeleteReasonRule, Detail: rule.Target}
	}
	p := Plan{Backend: backend, Action: Delete, Permanent: permanent, Rule: rule}
	switch backend {
	case Firewalld:
		if rule.Kind != KindPort && rule.Kind != KindService && rule.Kind != KindInterface && rule.Kind != KindRich {
			return Plan{}, &DeleteError{Reason: DeleteReasonRule, Detail: rule.Target}
		}
		var flag, arg string
		switch rule.Kind {
		case KindPort:
			t, err := parsePortSpec(rule.port)
			if err != nil {
				return Plan{}, &DeleteError{Reason: DeleteReasonRule, Detail: rule.port}
			}
			flag, arg = "--remove-port=", t.Spec()
		case KindService:
			if !validName(rule.service) {
				return Plan{}, &DeleteError{Reason: DeleteReasonRule, Detail: rule.service}
			}
			flag, arg = "--remove-service=", rule.service
		case KindInterface:
			if !validName(rule.iface) {
				return Plan{}, &DeleteError{Reason: DeleteReasonRule, Detail: rule.iface}
			}
			flag, arg = "--remove-interface=", rule.iface
		case KindRich:
			if strings.TrimSpace(rule.rich) == "" || strings.ContainsAny(rule.rich, "\r\n") {
				return Plan{}, &DeleteError{Reason: DeleteReasonRule, Detail: rule.rich}
			}
			flag, arg = "--remove-rich-rule=", rule.rich
		}
		prefix := "firewall-cmd "
		if permanent {
			prefix = "firewall-cmd --permanent "
		}
		p.Commands = []string{prefix + flag + shellQuote(arg)}
		if permanent {
			p.Commands = append(p.Commands, "firewall-cmd --reload")
		}
		return p, nil
	case Ufw:
		if rule.Kind != KindUfw || rule.ufwVerb == "" || rule.ufwSpec == "" {
			return Plan{}, &DeleteError{Reason: DeleteReasonRule, Detail: rule.Target}
		}
		// The spec is validated when the row is built and again here, so a
		// row assembled by hand still cannot smuggle a second argument.
		if !ufwSpecRe.MatchString(rule.ufwSpec) {
			return Plan{}, &DeleteError{Reason: DeleteReasonRule, Detail: rule.ufwSpec}
		}
		verb := rule.ufwVerb
		if rule.ufwDir == "out" {
			verb += " out"
		}
		p.Commands = []string{"ufw delete " + verb + " " + shellQuote(rule.ufwSpec)}
		return p, nil
	}
	return Plan{}, &DeleteError{Reason: DeleteReasonBackend, Detail: backend}
}

// validName accepts what firewall-cmd takes for a service or an interface
// name: letters, digits and the punctuation those names use.
func validName(s string) bool {
	if s == "" || len(s) > 64 {
		return false
	}
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == '_' || r == '-' || r == '.' || r == ':' || r == '@':
		default:
			return false
		}
	}
	return true
}

// parsePortSpec reads one entry of a firewalld zone's ports list ("8080/tcp"
// or "8000-8010/udp") back into a validated Target.
func parsePortSpec(spec string) (Target, error) {
	port, proto, ok := strings.Cut(strings.TrimSpace(spec), "/")
	if !ok {
		return Target{}, &TargetError{Reason: ReasonPortSyntax, Detail: spec}
	}
	return ValidateTarget(port, proto)
}

// ufwSpecRe is what a ufw rule spec after the verb may look like: the port
// form ("22/tcp", "8000:8010/tcp", "80,443/tcp", "8080"), "from <address>",
// "from <address> to any port <port> [proto <proto>]", "proto <proto> from
// <address> to any port <port>". Addresses are IPs or CIDRs only, so a row can
// never carry a shell word or a second command into the ufw line.
var ufwSpecRe = regexp.MustCompile(
	`^(?:` +
		`[0-9]+(?:[:,][0-9]+)*(?:/(?:tcp|udp|sctp|dccp))?` + // 22/tcp, 8000:8010/tcp, 80,443/tcp, 8080
		`|from [0-9a-fA-F.:]+(?:/[0-9]+)?` + // from 203.0.113.5, from 10.0.0.0/8
		`(?: to any port [0-9]+(?: proto (?:tcp|udp|sctp|dccp))?)?` + //   to any port 22 proto tcp
		`|proto (?:tcp|udp|sctp|dccp) from [0-9a-fA-F.:]+(?:/[0-9]+)? to any port [0-9]+` + // proto tcp from X to any port 22
		`)$`)

// ufwAddressRe is what "an address" is for the ufw rows: an IPv4/IPv6 address
// or a CIDR, and nothing else (a hostname is left read-only: ufw status may
// print one, and expanding it here would not be the rule the host holds).
var ufwAddressRe = regexp.MustCompile(`^[0-9a-fA-F.:]+(?:/[0-9]+)?$`)

// ufwPortRe is the port form a ufw status To column may have: one port, a
// comma list or a colon range, optionally with a protocol.
var ufwPortRe = regexp.MustCompile(`^[0-9]+(?:[:,][0-9]+)*(?:/(?:tcp|udp|sctp|dccp))?$`)

// ufwDelete turns one parsed `ufw status` row into what `ufw delete` takes
// after the verb: the verb (allow / deny / reject / limit), the direction
// ("out" or "" for the default in), the spec, or a Why code when this version
// cannot spell the row back into a rule spec.
//
// `ufw status` prints a dual-stack rule twice, once per family; the "(v6)"
// markers are dropped, and the delete removes the rule for both families (that
// is what ufw delete by spec does). An app profile shown in parentheses
// ("22/tcp (OpenSSH)") is deleted by its port spec, which is how ufw matches a
// rule back.
func ufwDelete(u UfwRule) (verb, dir, spec, why string) {
	fields := strings.Fields(strings.ToUpper(strings.TrimSpace(u.Action)))
	if len(fields) < 2 {
		return "", "", "", WhyUnparsedRule
	}
	switch strings.ToLower(fields[0]) {
	case "allow", "deny", "reject", "limit":
		verb = strings.ToLower(fields[0])
	default:
		return "", "", "", WhyUnparsedRule
	}
	switch fields[1] {
	case "IN":
	case "OUT":
		dir = "out"
	case "FWD":
		return "", "", "", WhyForwardRule
	default:
		return "", "", "", WhyUnparsedRule
	}

	to := stripV6(u.To)
	from := stripV6(u.From)
	if to == "" || from == "" {
		return "", "", "", WhyUnparsedRule
	}
	base, _, _ := strings.Cut(to, " (") // an app profile in parentheses is dropped: the port spec is what ufw matches back
	base = strings.TrimSpace(base)

	fromAny := strings.EqualFold(from, "Anywhere")
	toAny := strings.EqualFold(base, "Anywhere")

	// A rule to any destination ("Anywhere  DENY IN  203.0.113.5"): the whole
	// restriction is the source address.
	if toAny {
		if fromAny || !ufwAddressRe.MatchString(from) {
			return "", "", "", WhyUnparsedRule
		}
		return verb, dir, "from " + from, ""
	}

	// A rule to a port (or an app profile whose port spec ufw printed beside
	// the profile name): the To column is already in ufw's own port syntax,
	// and ufw matches an app-profile rule back by its port spec.
	portSpec := base
	if !ufwPortRe.MatchString(portSpec) {
		return "", "", "", WhyUnparsedRule
	}
	if fromAny {
		return verb, dir, portSpec, ""
	}
	// A source-restricted port rule: ufw spells it "proto tcp from X to any
	// port 22", which needs one port and one protocol — a comma list or a
	// range with a source is left read-only rather than guessed at.
	if !ufwAddressRe.MatchString(from) {
		return "", "", "", WhyUnparsedRule
	}
	portPart, proto, hasProto := strings.Cut(portSpec, "/")
	if strings.ContainsAny(portPart, ":,") {
		return "", "", "", WhyUnparsedRule
	}
	if hasProto {
		return verb, dir, "proto " + proto + " from " + from + " to any port " + portPart, ""
	}
	return verb, dir, "from " + from + " to any port " + portPart, ""
}

// stripV6 drops the "(v6)" marker `ufw status` prints beside an IPv6 rule.
func stripV6(s string) string {
	s = strings.TrimSpace(s)
	s = strings.TrimSpace(strings.TrimSuffix(s, "(v6)"))
	return s
}

// Describe is a short, language-free rendering of a rule row for error
// messages and tests: "<kind>: <target>".
func (r Rule) Describe() string {
	if r.Target == "" {
		return string(r.Kind)
	}
	return string(r.Kind) + ": " + r.Target
}
