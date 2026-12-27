package facts

import (
	"sort"
	"strconv"
	"strings"
)

// fwLineLimit is how many lines the collector keeps of the firewall block
// (`head -50` in commands.go). A block that reaches the limit may have been
// cut before the allow rule of a port, so nothing is derived from it: a
// missing rule would look like an unfirewalled port.
const fwLineLimit = 50

// portProto is one port a firewall model allows.
type portProto struct {
	port  int
	proto string // "tcp" or "udp"
}

type fwRange struct {
	lo, hi int
	proto  string // "tcp", "udp" or "" for any protocol
}

// fwModel is what a firewall block was understood to allow. It is only built
// from syntax the parser recognises: a rule it cannot read makes the whole
// block undecidable (nil model), never a silent "not allowed".
type fwModel struct {
	all    bool
	allTCP bool
	allUDP bool
	ports  map[portProto]bool
	ranges []fwRange
}

func newFWModel() *fwModel { return &fwModel{ports: map[portProto]bool{}} }

func (m *fwModel) addPort(port int, proto string) {
	if port <= 0 || port > 65535 {
		return
	}
	m.ports[portProto{port: port, proto: proto}] = true
}

// allows answers whether the firewall lets an inbound connection to port/proto
// through. A rule without a protocol allows either; a port with no matching
// ACCEPT rule is not allowed.
func (m *fwModel) allows(port int, proto string) bool {
	if m.all {
		return true
	}
	if proto == "tcp" && m.allTCP {
		return true
	}
	if proto == "udp" && m.allUDP {
		return true
	}
	if m.ports[portProto{port: port, proto: proto}] || m.ports[portProto{port: port, proto: ""}] {
		return true
	}
	for _, r := range m.ranges {
		if r.proto != "" && r.proto != proto {
			continue
		}
		if port >= r.lo && port <= r.hi {
			return true
		}
	}
	return false
}

// fwServices are the port names a firewall tool may print instead of a
// number. A name outside this table makes the block undecidable instead of
// guessed: a custom service definition on the host may open any port.
var fwServices = map[string][]portProto{
	"ssh":           {{22, "tcp"}},
	"http":          {{80, "tcp"}},
	"https":         {{443, "tcp"}},
	"domain":        {{53, "tcp"}, {53, "udp"}},
	"dns":           {{53, "tcp"}, {53, "udp"}},
	"ntp":           {{123, "udp"}},
	"smtp":          {{25, "tcp"}},
	"ftp":           {{21, "tcp"}},
	"cockpit":       {{9090, "tcp"}},
	"mysql":         {{3306, "tcp"}},
	"postgresql":    {{5432, "tcp"}},
	"dhcpv6-client": {{546, "udp"}},
}

// deriveNetPorts cross-checks the listening sockets and sshd's configured
// port against the firewall block. Both derived fields stay nil (so a check
// reading them is SKIP) when either side is missing or the firewall block
// cannot be read with confidence; they are present, possibly empty, as soon
// as both questions were answered -- the same rule UsersFact follows, so a
// compliant host reaches PASS instead of a permanent SKIP.
func deriveNetPorts(f *Facts) {
	if len(f.Net.Firewall) == 0 || len(f.Net.Firewall) >= fwLineLimit {
		return
	}
	model := parseFirewallPorts(f.Net.Firewall)
	if model == nil {
		return
	}
	if len(f.Net.Listening) > 0 {
		var bad []int
		for _, port := range listeningPorts(f.Net.Listening) {
			if !model.allows(port, "tcp") {
				bad = append(bad, port)
			}
		}
		f.Net.Unfirewalled = portStrings(bad)
	}
	if ports := sshdPorts(f.SSHd.Effective); len(ports) > 0 {
		var bad []int
		for _, port := range ports {
			if !model.allows(port, "tcp") {
				bad = append(bad, port)
			}
		}
		f.Net.SSHUnfirewalled = portStrings(bad)
	}
}

// portStrings renders a sorted, de-duplicated "<port>/tcp" list. It always
// returns a non-nil slice: an empty array is how a compliant host passes
// `.count == 0` instead of disappearing into a SKIP.
func portStrings(ports []int) []string {
	out := []string{}
	if len(ports) == 0 {
		return out
	}
	sort.Ints(ports)
	last := -1
	for _, p := range ports {
		if p == last {
			continue
		}
		last = p
		out = append(out, strconv.Itoa(p)+"/tcp")
	}
	return out
}

// listeningPorts reads the local ports out of the `ss -lntup` rows: TCP
// sockets in LISTEN state that are reachable from off the host. A socket
// bound only to loopback needs no firewall rule, so it is left out.
func listeningPorts(rows []string) []int {
	var out []int
	for _, row := range rows {
		f := strings.Fields(row)
		if len(f) < 5 {
			continue
		}
		if !strings.HasPrefix(f[0], "tcp") || !strings.EqualFold(f[1], "LISTEN") {
			continue
		}
		host, port, ok := splitLocalAddr(f[4])
		if !ok || isLoopbackHost(host) {
			continue
		}
		out = append(out, port)
	}
	return out
}

// splitLocalAddr splits an `ss` Local Address:Port field. IPv6 sockets are
// printed as "[::]:22" and an interface suffix ("%lo") may follow the
// address; both are stripped.
func splitLocalAddr(s string) (host string, port int, ok bool) {
	i := strings.LastIndexByte(s, ':')
	if i < 0 {
		return "", 0, false
	}
	host = strings.Trim(s[:i], "[]")
	if j := strings.IndexByte(host, '%'); j >= 0 {
		host = host[:j]
	}
	p, err := strconv.Atoi(s[i+1:])
	if err != nil || p <= 0 || p > 65535 {
		return "", 0, false
	}
	return host, p, true
}

func isLoopbackHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	h = strings.TrimPrefix(h, "::ffff:")
	return h == "::1" || h == "localhost" || strings.HasPrefix(h, "127.")
}

// sshdPorts reads the ports `sshd -T` reported. parseSSHd lower-cases the key
// and joins repeated lines with ", ", so a host with two Port directives
// yields both numbers here.
func sshdPorts(effective map[string]string) []int {
	raw := strings.TrimSpace(effective["port"])
	if raw == "" {
		return nil
	}
	var out []int
	for _, tok := range strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == ' ' || r == '\t'
	}) {
		if p, err := strconv.Atoi(tok); err == nil && p > 0 && p <= 65535 {
			out = append(out, p)
		}
	}
	return out
}

// parseFirewallPorts reads the firewall block the collector got from whichever
// tool answered first (`nft`, `iptables -S`, `firewall-cmd --list-all`). It
// returns nil when the block is not in one of those formats or when an ACCEPT
// rule cannot be attributed to a port.
func parseFirewallPorts(lines []string) *fwModel {
	for _, raw := range lines {
		t := strings.TrimSpace(raw)
		if strings.HasPrefix(t, "-A ") || strings.HasPrefix(t, "-P ") || strings.HasPrefix(t, "-N ") {
			return parseIPTables(lines)
		}
		low := strings.ToLower(t)
		for _, p := range []string{"target:", "ports:", "services:", "rich rules:"} {
			if strings.HasPrefix(low, p) {
				return parseFirewalld(lines)
			}
		}
		if strings.HasSuffix(low, "(active)") {
			return parseFirewalld(lines)
		}
	}
	for _, raw := range lines {
		t := strings.TrimSpace(raw)
		if strings.HasPrefix(t, "table ") || strings.HasPrefix(t, "chain ") {
			return parseNFT(lines)
		}
	}
	return nil
}

// parseIPTables reads `iptables -S`. Rules are followed from the INPUT chain
// through jumped-to user chains. Rule order (a DROP before an ACCEPT) and a
// source/interface match are not simulated: a rule that accepts the port
// counts as allowing it.
func parseIPTables(lines []string) *fwModel {
	chains := map[string][]string{}
	policy := ""
	for _, raw := range lines {
		t := strings.TrimSpace(raw)
		fields := strings.Fields(t)
		if len(fields) == 0 {
			continue
		}
		switch fields[0] {
		case "-P":
			if len(fields) >= 3 && fields[1] == "INPUT" {
				policy = strings.ToUpper(fields[2])
			}
		case "-A":
			if len(fields) >= 2 {
				chains[fields[1]] = append(chains[fields[1]], t)
			}
		}
	}
	if policy == "" {
		// `iptables -S` always prints `-P INPUT`; without it the block does
		// not say what the default policy is, so nothing is decided.
		return nil
	}
	m := newFWModel()
	if policy == "ACCEPT" {
		m.all = true
		return m
	}
	seen := map[string]bool{}
	var walk func(chain string) bool
	walk = func(chain string) bool {
		if seen[chain] {
			return true
		}
		seen[chain] = true
		for _, rule := range chains[chain] {
			fields := strings.Fields(rule)
			target := flagValue(fields, "-j", "--jump")
			switch {
			case target == "ACCEPT":
				if !applyIPTablesAccept(m, fields) {
					return false
				}
			case target == "" || iptablesBuiltinTarget[target]:
				// DROP/REJECT/LOG/... do not allow a port.
			default:
				if _, ok := chains[target]; ok && !walk(target) {
					return false
				}
			}
		}
		return true
	}
	if !walk("INPUT") {
		return nil
	}
	return m
}

var iptablesBuiltinTarget = map[string]bool{
	"DROP": true, "REJECT": true, "RETURN": true, "LOG": true,
	"MARK": true, "MASQUERADE": true, "DNAT": true, "SNAT": true,
	"REDIRECT": true, "NFQUEUE": true, "QUEUE": true, "CT": true,
	"NOTRACK": true, "CLASSIFY": true, "TCPMSS": true, "ULOG": true,
	"CONNMARK": true, "SECMARK": true, "TTL": true, "TOS": true,
}

func flagValue(fields []string, names ...string) string {
	for i := 0; i+1 < len(fields); i++ {
		for _, n := range names {
			if fields[i] == n {
				return fields[i+1]
			}
		}
	}
	return ""
}

func applyIPTablesAccept(m *fwModel, fields []string) bool {
	proto := ""
	var specs []string
	for i := 0; i+1 < len(fields); i++ {
		switch fields[i] {
		case "-p", "--protocol":
			proto = normalizeProto(fields[i+1])
		case "--dport", "--destination-port":
			specs = append(specs, splitPortList(fields[i+1])...)
		case "--dports", "--destination-ports":
			specs = append(specs, splitPortList(fields[i+1])...)
		case "--state", "--ctstate":
			if isEstablishedState(fields[i+1]) {
				return true // established traffic does not open a port
			}
		case "-i", "--in-interface":
			if fields[i+1] == "lo" {
				return true // loopback never needs a firewall rule
			}
		case "-s", "--source":
			if isLoopbackHost(fields[i+1]) {
				return true
			}
		}
	}
	if proto != "" && proto != "tcp" && proto != "udp" {
		return true // icmp and other protocols open no TCP/UDP port
	}
	if len(specs) == 0 {
		switch proto {
		case "tcp":
			m.allTCP = true
		case "udp":
			m.allUDP = true
		default:
			m.all = true
		}
		return true
	}
	for _, spec := range specs {
		if !applyPortSpec(m, spec, proto) {
			return false
		}
	}
	return true
}

func isEstablishedState(s string) bool {
	u := strings.ToUpper(s)
	return strings.Contains(u, "ESTABLISHED") || strings.Contains(u, "RELATED")
}

func normalizeProto(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "tcp", "6":
		return "tcp"
	case "udp", "17":
		return "udp"
	case "all", "":
		return ""
	default:
		return strings.ToLower(strings.TrimSpace(s))
	}
}

// applyPortSpec adds one port, range or service name to the model. It reports
// false when the spec names a service it cannot resolve.
func applyPortSpec(m *fwModel, spec, proto string) bool {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return true
	}
	if p, pr, ok := strings.Cut(spec, "/"); ok {
		spec = p
		if proto == "" {
			proto = normalizeProto(pr)
		}
	}
	spec = strings.TrimSpace(spec)
	if lo, hi, ok := parsePortRange(spec); ok {
		m.ranges = append(m.ranges, fwRange{lo: lo, hi: hi, proto: proto})
		return true
	}
	if p, err := strconv.Atoi(spec); err == nil {
		if p <= 0 || p > 65535 {
			return false
		}
		m.addPort(p, proto)
		return true
	}
	svc, ok := fwServices[strings.ToLower(spec)]
	if !ok {
		return false
	}
	for _, pp := range svc {
		if proto == "" || proto == pp.proto {
			m.addPort(pp.port, pp.proto)
		}
	}
	return true
}

func parsePortRange(spec string) (lo, hi int, ok bool) {
	for _, sep := range []string{":", "-"} {
		l, h, found := strings.Cut(spec, sep)
		if !found {
			continue
		}
		a, err1 := strconv.Atoi(l)
		b, err2 := strconv.Atoi(h)
		if err1 != nil || err2 != nil || a <= 0 || b < a || b > 65535 {
			return 0, 0, false
		}
		return a, b, true
	}
	return 0, 0, false
}

func splitPortList(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool {
		return r == ',' || r == ' ' || r == '\t'
	})
}

// parseFirewalld reads `firewall-cmd --list-all`. Services are resolved with
// the small table above; a service name outside it (a custom service may open
// any port) leaves the block undecided.
func parseFirewalld(lines []string) *fwModel {
	m := newFWModel()
	decided := false
	inRich := false
	for _, raw := range lines {
		t := strings.TrimSpace(raw)
		if t == "" {
			continue
		}
		low := strings.ToLower(t)
		switch {
		case strings.HasPrefix(low, "target:"):
			decided = true
			inRich = false
			if strings.EqualFold(strings.TrimSpace(t[len("target:"):]), "ACCEPT") {
				m.all = true
			}
		case strings.HasPrefix(low, "ports:"):
			decided = true
			inRich = false
			for _, tok := range strings.Fields(t[len("ports:"):]) {
				if !applyFirewalldPort(m, tok) {
					return nil
				}
			}
		case strings.HasPrefix(low, "services:"):
			decided = true
			inRich = false
			for _, name := range strings.Fields(t[len("services:"):]) {
				if !applyServiceName(m, name) {
					return nil
				}
			}
		case strings.HasPrefix(low, "rich rules:"):
			decided = true
			inRich = true
			if rest := strings.TrimSpace(t[len("rich rules:"):]); rest != "" {
				if !applyRichRule(m, rest) {
					return nil
				}
			}
		default:
			if inRich && !applyRichRule(m, t) {
				return nil
			}
		}
	}
	if !decided {
		return nil
	}
	return m
}

func applyFirewalldPort(m *fwModel, tok string) bool {
	portStr, protoStr, ok := strings.Cut(tok, "/")
	if !ok {
		return false
	}
	proto := normalizeProto(protoStr)
	if proto != "tcp" && proto != "udp" {
		return true // a protocol other than tcp/udp opens no TCP port
	}
	return applyPortSpec(m, portStr, proto)
}

func applyServiceName(m *fwModel, name string) bool {
	svc, ok := fwServices[strings.ToLower(name)]
	if !ok {
		return false
	}
	for _, pp := range svc {
		m.addPort(pp.port, pp.proto)
	}
	return true
}

func applyRichRule(m *fwModel, rule string) bool {
	if !hasToken(rule, "accept") {
		return true // reject/drop/log rules do not allow a port
	}
	if i := strings.Index(rule, `service name="`); i >= 0 {
		rest := rule[i+len(`service name="`):]
		j := strings.IndexByte(rest, '"')
		if j < 0 {
			return false
		}
		return applyServiceName(m, rest[:j])
	}
	if portStr := quotedAttr(rule, `port="`); portStr != "" {
		proto := normalizeProto(quotedAttr(rule, `protocol="`))
		if proto != "" && proto != "tcp" && proto != "udp" {
			return true
		}
		return applyPortSpec(m, portStr, proto)
	}
	// An accept rule that names neither a port nor a service accepts every
	// port for its match (for example a source address); that is not a claim
	// about one port, so the block is left undecided.
	return false
}

func quotedAttr(s, key string) string {
	i := strings.Index(s, key)
	if i < 0 {
		return ""
	}
	rest := s[i+len(key):]
	j := strings.IndexByte(rest, '"')
	if j < 0 {
		return ""
	}
	return rest[:j]
}

type nftChain struct {
	hookInput    bool
	policyAccept *bool
	rules        []string
}

// parseNFT reads `nft list ruleset`. A ruleset without a chain hooked to
// input (for example a docker nat table alone) says nothing about which INPUT
// traffic is allowed, so it is left undecided.
func parseNFT(lines []string) *fwModel {
	chains := map[string]*nftChain{}
	var order []string
	var cur *nftChain
	entryDepth, depth := 0, 0
	for _, raw := range lines {
		t := strings.TrimSpace(raw)
		if t == "" {
			continue
		}
		opens := strings.Count(t, "{")
		closes := strings.Count(t, "}")
		if cur == nil {
			if fields := strings.Fields(t); len(fields) >= 2 && fields[0] == "chain" && opens > 0 {
				name := strings.Trim(fields[1], `"`)
				cur = chains[name]
				if cur == nil {
					cur = &nftChain{}
					chains[name] = cur
					order = append(order, name)
				}
				entryDepth = depth
				depth += opens - closes
				if depth <= entryDepth {
					cur = nil
				}
				continue
			}
			depth += opens - closes
			continue
		}
		if hasToken(t, "hook") && hasToken(t, "input") {
			cur.hookInput = true
		}
		if hasToken(t, "policy") {
			switch {
			case hasToken(t, "accept"):
				v := true
				cur.policyAccept = &v
			case hasToken(t, "drop"):
				v := false
				cur.policyAccept = &v
			}
		}
		if !strings.HasPrefix(t, "type ") && !hasToken(t, "policy") && !hasToken(t, "hook") {
			cur.rules = append(cur.rules, t)
		}
		depth += opens - closes
		if depth <= entryDepth {
			cur = nil
		}
	}
	var input []string
	for _, name := range order {
		if chains[name].hookInput {
			input = append(input, name)
		}
	}
	if len(input) == 0 {
		return nil
	}
	m := newFWModel()
	seen := map[string]bool{}
	var walk func(name string) bool
	walk = func(name string) bool {
		if seen[name] {
			return true
		}
		seen[name] = true
		c := chains[name]
		if c == nil {
			return true
		}
		for _, rule := range c.rules {
			if hasToken(rule, "accept") {
				if !applyNFTAccept(m, rule) {
					return false
				}
				continue
			}
			fields := strings.Fields(rule)
			for i := 0; i+1 < len(fields); i++ {
				if fields[i] == "jump" || fields[i] == "goto" {
					if !walk(strings.Trim(fields[i+1], `"`)) {
						return false
					}
				}
			}
		}
		return true
	}
	for _, name := range input {
		c := chains[name]
		// nft's policy is accept when the chain names none.
		if c.policyAccept == nil || *c.policyAccept {
			m.all = true
			continue
		}
		if !walk(name) {
			return nil
		}
	}
	return m
}

func applyNFTAccept(m *fwModel, rule string) bool {
	// Stateful, loopback and ICMP accepts open no TCP port.
	if hasToken(rule, "established") || hasToken(rule, "related") || hasToken(rule, "invalid") {
		return true
	}
	if strings.Contains(rule, `iif "lo"`) || strings.Contains(rule, "iif lo") || strings.Contains(rule, `iifname "lo"`) {
		return true
	}
	if hasToken(rule, "oif") || hasToken(rule, "oifname") {
		return true
	}
	if hasToken(rule, "icmp") || hasToken(rule, "icmpv6") || hasToken(rule, "igmp") {
		return true
	}
	fields := strings.Fields(rule)
	proto := ""
	for _, f := range fields {
		switch trimPunct(f) {
		case "tcp":
			proto = "tcp"
		case "udp":
			proto = "udp"
		}
	}
	if idx := indexToken(fields, "dport"); idx >= 0 && idx+1 < len(fields) {
		var specs []string
		if strings.HasPrefix(fields[idx+1], "{") {
			for _, tok := range fields[idx+1:] {
				tok = strings.TrimPrefix(tok, "{")
				closing := strings.HasSuffix(tok, "}")
				tok = strings.TrimSuffix(tok, "}")
				specs = append(specs, splitPortList(tok)...)
				if closing {
					break
				}
			}
		} else {
			specs = append(specs, splitPortList(fields[idx+1])...)
		}
		if len(specs) == 0 {
			return false
		}
		for _, spec := range specs {
			if !applyPortSpec(m, spec, proto) {
				return false
			}
		}
		return true
	}
	// No dport: only a protocol-wide or catch-all accept is understood.
	for _, f := range fields {
		switch trimPunct(f) {
		case "accept", "counter", "meta", "l4proto", "ip", "protocol", "tcp", "udp":
		default:
			return false
		}
	}
	switch proto {
	case "tcp":
		m.allTCP = true
	case "udp":
		m.allUDP = true
	default:
		m.all = true
	}
	return true
}

func indexToken(fields []string, word string) int {
	for i, f := range fields {
		if trimPunct(f) == word {
			return i
		}
	}
	return -1
}

func trimPunct(s string) string {
	return strings.Trim(s, "{};,()")
}

func hasToken(s, word string) bool {
	for _, f := range strings.FieldsFunc(s, func(r rune) bool {
		return r == ' ' || r == '\t' || r == ';' || r == '{' || r == '}' ||
			r == ',' || r == '(' || r == ')'
	}) {
		if f == word {
			return true
		}
	}
	return false
}
