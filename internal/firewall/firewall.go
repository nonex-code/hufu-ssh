// Package firewall holds the pure parts of the 运维 window's 防火墙 tab: the one
// read-only probe script and its parser, the per-backend read commands and
// their parsers, and the validated command builder for the two backends this
// version may change (firewalld and ufw). Nothing here touches a host or the
// disk: internal/gui sends these strings as one proto.OpExec and renders what
// these functions parse.
//
// nftables and iptables are read-only here on purpose: their syntax is a whole
// language and a rewritten table cuts the operator off the host. Starting and
// stopping the firewall services belongs to the 服务 tab, not this one.
//
// internal/facts collects a firewall snapshot inside its own CollectCommand
// only (it exports no reusable probe, and it reports neither tool availability
// nor unit state), so this tab has its own probe script and its own marker
// prefix; internal/facts is left untouched.
package firewall

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// The backends this tab knows, in the order the window lists them.
const (
	Firewalld = "firewalld"
	Ufw       = "ufw"
	Nftables  = "nftables"
	Iptables  = "iptables"
)

// Backends is the display order of every backend the tab knows.
var Backends = []string{Firewalld, Ufw, Nftables, Iptables}

// Protocols are the protocol names a port rule accepts.
var Protocols = []string{"tcp", "udp", "sctp", "dccp"}

// DefaultProto is what the form starts with.
const DefaultProto = "tcp"

// Marker prefixes each section of ProbeCommand. It is deliberately different
// from internal/facts' Marker ("## hufu-facts:") and internal/health's prefix:
// no parser may ever read another collector's output.
const Marker = "## hufu-fw:"

// The tool states the probe reports besides "answered": a tool that could not
// say whether it runs, and why.
const (
	StatePermission = "permission"
	StateError      = "error"
)

// ProbeCommand is one read-only script that says which firewall tools this
// host has and whether each of them is in effect. Every section prints
// key=value lines:
//
//	installed=1|0
//	rc=<exit code of the tool's own read command>
//	out=<first line of that command's output, stdout and stderr merged>
//	lines=<how many lines the read printed>      (nftables)
//	rules=<how many -A rules the read printed>   (iptables)
//	service=<systemctl is-active <unit>>         (when systemctl answers)
//
// The script never runs a changing command and never needs root; a tool that
// refuses a non-root reader prints its refusal, which becomes Note so the
// window can show the tool's own words.
const ProbeCommand = `printf '## hufu-fw:firewalld\n'
if command -v firewall-cmd >/dev/null 2>&1; then printf 'installed=1\n'; out=$(firewall-cmd --state 2>&1); rc=$?; printf 'rc=%s\n' "$rc"; printf 'out=%s\n' "$(printf '%s\n' "$out" | head -n 1)"; printf 'service=%s\n' "$(systemctl is-active firewalld 2>/dev/null)"; else printf 'installed=0\n'; fi
printf '## hufu-fw:ufw\n'
if command -v ufw >/dev/null 2>&1; then printf 'installed=1\n'; out=$(ufw status 2>&1); rc=$?; printf 'rc=%s\n' "$rc"; printf 'out=%s\n' "$(printf '%s\n' "$out" | head -n 1)"; printf 'service=%s\n' "$(systemctl is-active ufw 2>/dev/null)"; else printf 'installed=0\n'; fi
printf '## hufu-fw:nftables\n'
if command -v nft >/dev/null 2>&1; then printf 'installed=1\n'; out=$(nft list ruleset 2>&1); rc=$?; printf 'rc=%s\n' "$rc"; printf 'out=%s\n' "$(printf '%s\n' "$out" | head -n 1)"; printf 'lines=%s\n' "$(printf '%s\n' "$out" | grep -c . || true)"; printf 'service=%s\n' "$(systemctl is-active nftables 2>/dev/null)"; else printf 'installed=0\n'; fi
printf '## hufu-fw:iptables\n'
if command -v iptables >/dev/null 2>&1; then printf 'installed=1\n'; out=$(iptables -S 2>&1); rc=$?; printf 'rc=%s\n' "$rc"; printf 'out=%s\n' "$(printf '%s\n' "$out" | head -n 1)"; printf 'rules=%s\n' "$(printf '%s\n' "$out" | grep -c '^-A ' || true)"; else printf 'installed=0\n'; fi
printf '## hufu-fw:end\n'
`

// Tool is one backend's probe answer.
type Tool struct {
	Name      string
	Installed bool
	// Active reports the backend is in force: firewalld's firewall-cmd --state
	// said running (or its unit is active), ufw's status said active, or the
	// kernel really holds rules nftables/iptables printed. For nftables and
	// iptables there is no daemon to ask; an empty ruleset is not "running".
	Active bool
	// State is "" when the tool answered, StatePermission when it refused a
	// non-root reader, StateError when its read failed for another reason.
	State string
	// Service is `systemctl is-active` of its unit, when there is one.
	Service string
	// Note is the first line of the tool's own output, verbatim.
	Note string
}

// Probe is the whole answer of ProbeCommand.
type Probe struct {
	Tools []Tool
	// Effective is the backend in force, or "" when none is.
	Effective string
}

// Tool returns one backend's probe answer.
func (p Probe) Tool(name string) (Tool, bool) {
	for _, t := range p.Tools {
		if t.Name == name {
			return t, true
		}
	}
	return Tool{}, false
}

// Installed lists the tools the host has, in display order.
func (p Probe) Installed() []Tool {
	out := make([]Tool, 0, len(p.Tools))
	for _, t := range p.Tools {
		if t.Installed {
			out = append(out, t)
		}
	}
	return out
}

// splitSections cuts the probe answer at its "## hufu-fw:<name>" markers. It is
// an independent implementation of the idea internal/facts' splitSections
// follows, with this package's own prefix.
func splitSections(out string) map[string][]string {
	m := map[string][]string{}
	cur := ""
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimRight(line, "\r")
		if strings.HasPrefix(line, Marker) {
			cur = strings.TrimSpace(line[len(Marker):])
			if _, ok := m[cur]; !ok {
				m[cur] = nil
			}
			continue
		}
		if cur == "" || strings.TrimSpace(line) == "" {
			continue
		}
		m[cur] = append(m[cur], line)
	}
	return m
}

// ParseProbe turns the probe script's output into a Probe. It never fails: a
// section that is missing reads as "not installed", and whatever the tool
// printed is kept in Note so the window can show the refusal verbatim.
func ParseProbe(out string) Probe {
	sections := splitSections(out)
	p := Probe{Tools: make([]Tool, 0, len(Backends))}
	for _, name := range Backends {
		t := Tool{Name: name}
		kv := map[string]string{}
		for _, line := range sections[name] {
			k, v, ok := strings.Cut(strings.TrimSpace(line), "=")
			if !ok {
				continue
			}
			kv[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
		t.Installed = kv["installed"] == "1"
		t.Service = kv["service"]
		if t.Installed {
			t.Note = kv["out"]
			rc, _ := strconv.Atoi(kv["rc"])
			low := strings.ToLower(t.Note)
			switch name {
			case Firewalld:
				switch {
				case permissionDenied(low):
					t.State = StatePermission
				case strings.Contains(low, "not running"):
					// firewall-cmd --state's own "inactive" answer, exit 252.
				case strings.EqualFold(strings.TrimSpace(t.Note), "running"):
					t.Active = true
				case t.Service == "active":
					// No readable --state (an old firewalld, a non-root
					// reader): the unit state is the next best evidence.
					t.Active = true
				case rc != 0:
					t.State = StateError
				}
			case Ufw:
				switch {
				case permissionDenied(low):
					t.State = StatePermission
				case strings.Contains(low, "status: active"):
					t.Active = true
				case strings.Contains(low, "status: inactive"):
				case rc != 0:
					t.State = StateError
				}
			case Nftables:
				switch {
				case permissionDenied(low):
					t.State = StatePermission
				case rc != 0:
					t.State = StateError
				default:
					n, _ := strconv.Atoi(kv["lines"])
					t.Active = n > 0
				}
			case Iptables:
				switch {
				case permissionDenied(low):
					t.State = StatePermission
				case rc != 0:
					t.State = StateError
				default:
					n, _ := strconv.Atoi(kv["rules"])
					t.Active = n > 0
				}
			}
		}
		p.Tools = append(p.Tools, t)
	}
	p.Effective = effective(p.Tools)
	return p
}

// permissionDenied spots the ways the four tools refuse a non-root reader.
func permissionDenied(low string) bool {
	for _, s := range []string{
		"permission denied", "operation not permitted", "not permitted",
		"need to be root", "must be root", "not authorized", "authorization",
	} {
		if strings.Contains(low, s) {
			return true
		}
	}
	return false
}

// effective picks the backend in force, most specific first: a running
// firewalld owns the ruleset through its own backend even though nft or
// iptables can still show the kernel tables underneath it; ufw likewise; then
// the kernel tables themselves, nftables before iptables because iptables may
// be the nft shim showing the same rules.
func effective(tools []Tool) string {
	active := func(name string) bool {
		for _, t := range tools {
			if t.Name == name {
				return t.Installed && t.Active
			}
		}
		return false
	}
	switch {
	case active(Firewalld):
		return Firewalld
	case active(Ufw):
		return Ufw
	case active(Nftables):
		return Nftables
	case active(Iptables):
		return Iptables
	}
	return ""
}

// ReadCommand is the one read-only command that lists a backend's rules.
func ReadCommand(backend string) string {
	switch backend {
	case Firewalld:
		return "firewall-cmd --list-all"
	case Ufw:
		return "ufw status verbose"
	case Nftables:
		return "nft list ruleset"
	case Iptables:
		return "iptables -S"
	}
	return ""
}

// Writable reports whether this version offers port edits for a backend.
func Writable(backend string) bool {
	return backend == Firewalld || backend == Ufw
}

// UfwRule is one row of `ufw status verbose` or `ufw status numbered`.
type UfwRule struct {
	Number int // 0 when the command printed no numbering
	To     string
	Action string // "ALLOW IN", "DENY OUT", ...
	From   string
}

// Policy is one `-P <chain> <target>` line of iptables -S.
type Policy struct {
	Chain  string
	Target string
}

// Chain is one chain of an nftables table with the rules inside it.
type Chain struct {
	Name  string
	Rules []string
}

// Table is one `table <family> <name> { ... }` block of `nft list ruleset`.
type Table struct {
	Name   string // "ip filter"
	Chains []Chain
}

// Rules is one backend's parsed answer to its read command, together with the
// raw text. Parsed is false when the parser could not recognise the output: the
// window then shows Raw verbatim instead of guessing.
type Rules struct {
	Backend string
	Raw     string
	Parsed  bool

	// firewalld --list-all
	Zone       string
	ZoneActive bool
	Target     string
	Interfaces []string
	Services   []string
	Ports      []string
	RichRules  []string

	// ufw status verbose / numbered
	Status     string // "active" | "inactive" | ""
	DefaultIn  string
	DefaultOut string
	UfwRules   []UfwRule

	// nftables list ruleset
	Tables []Table

	// iptables -S
	Policies []Policy
	Chains   []string // the -A lines, verbatim
}

// ParseRules parses one backend's read output. It never fails: an output the
// parser does not recognise comes back with Parsed false and Raw kept, so the
// window can show the text and say so.
func ParseRules(backend, out string) Rules {
	r := Rules{Backend: backend, Raw: out}
	switch backend {
	case Firewalld:
		parseFirewalld(out, &r)
	case Ufw:
		parseUfw(out, &r)
	case Nftables:
		parseNft(out, &r)
	case Iptables:
		parseIptables(out, &r)
	}
	return r
}

var (
	fwZoneRe = regexp.MustCompile(`^(\S+)\s+\((active|inactive)\)$`)
	fwKVRe   = regexp.MustCompile(`^[ \t]+([a-z][a-z -]*):[ \t]*(.*)$`)
	// A ufw rule row: an optional "[ 1] " number, the To column, the action
	// ("ALLOW IN", "DENY OUT", ...) and the From column. Columns are padded
	// with runs of spaces, so the action word pair is the anchor.
	ufwRowRe = regexp.MustCompile(`^(?:\[\s*(\d+)\]\s*)?(.+?)\s+(ALLOW|DENY|REJECT|LIMIT)\s+(IN|OUT|FWD)(?:\s+(.*))?$`)
)

func parseFirewalld(out string, r *Rules) {
	inRich := false
	for _, raw := range strings.Split(out, "\n") {
		line := strings.TrimRight(raw, "\r")
		t := strings.TrimSpace(line)
		if t == "" {
			continue
		}
		if m := fwZoneRe.FindStringSubmatch(t); m != nil {
			r.Zone = m[1]
			r.ZoneActive = m[2] == "active"
			r.Parsed = true
			inRich = false
			continue
		}
		if m := fwKVRe.FindStringSubmatch(line); m != nil {
			key, val := m[1], strings.TrimSpace(m[2])
			inRich = false
			switch key {
			case "target":
				r.Target = val
			case "interfaces":
				r.Interfaces = strings.Fields(val)
			case "services":
				r.Services = strings.Fields(val)
			case "ports":
				r.Ports = strings.Fields(val)
			case "rich rules":
				inRich = true
				if val != "" {
					r.RichRules = append(r.RichRules, val)
				}
			}
			continue
		}
		// A continuation of the rich rules block: firewall-cmd prints each
		// rule on its own, more deeply indented line.
		if inRich {
			r.RichRules = append(r.RichRules, t)
		}
	}
}

func parseUfw(out string, r *Rules) {
	for _, raw := range strings.Split(out, "\n") {
		t := strings.TrimSpace(strings.TrimRight(raw, "\r"))
		if t == "" {
			continue
		}
		switch {
		case strings.HasPrefix(t, "Status:"):
			r.Status = strings.ToLower(strings.TrimSpace(strings.TrimPrefix(t, "Status:")))
			r.Parsed = true
		case strings.HasPrefix(t, "Default:"):
			for _, part := range strings.Split(strings.TrimPrefix(t, "Default:"), ",") {
				part = strings.TrimSpace(part)
				word := strings.ToLower(firstField(part))
				switch {
				case strings.Contains(part, "incoming"):
					r.DefaultIn = word
				case strings.Contains(part, "outgoing"):
					r.DefaultOut = word
				}
			}
		}
		m := ufwRowRe.FindStringSubmatch(t)
		if m == nil {
			continue
		}
		rule := UfwRule{To: strings.TrimSpace(m[2]), Action: m[3] + " " + m[4], From: strings.TrimSpace(m[5])}
		if m[1] != "" {
			rule.Number, _ = strconv.Atoi(m[1])
		}
		r.UfwRules = append(r.UfwRules, rule)
		r.Parsed = true
	}
}

// firstField is the first whitespace-separated word of s, or "".
func firstField(s string) string {
	if f := strings.Fields(s); len(f) > 0 {
		return f[0]
	}
	return ""
}

func parseNft(out string, r *Rules) {
	// The block stack: "table", "chain" or "other" (a set, map, ... block),
	// so a set inside a table cannot close the table early.
	var stack []string
	for _, raw := range strings.Split(out, "\n") {
		t := strings.TrimSpace(strings.TrimRight(raw, "\r"))
		if t == "" {
			continue
		}
		switch {
		case t == "}":
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		case strings.HasSuffix(t, "{"):
			header := strings.TrimSpace(strings.TrimSuffix(t, "{"))
			switch {
			case len(stack) == 0 && strings.HasPrefix(header, "table "):
				name := strings.TrimSpace(strings.TrimPrefix(header, "table "))
				r.Tables = append(r.Tables, Table{Name: name})
				stack = append(stack, "table")
				r.Parsed = true
			case len(stack) == 1 && stack[0] == "table" && strings.HasPrefix(header, "chain "):
				name := strings.TrimSpace(strings.TrimPrefix(header, "chain "))
				cur := &r.Tables[len(r.Tables)-1]
				cur.Chains = append(cur.Chains, Chain{Name: name})
				stack = append(stack, "chain")
				r.Parsed = true
			default:
				stack = append(stack, "other")
			}
		default:
			if len(stack) >= 2 && stack[len(stack)-1] == "chain" {
				cur := &r.Tables[len(r.Tables)-1]
				ch := &cur.Chains[len(cur.Chains)-1]
				ch.Rules = append(ch.Rules, t)
				r.Parsed = true
			}
		}
	}
}

func parseIptables(out string, r *Rules) {
	for _, raw := range strings.Split(out, "\n") {
		t := strings.TrimSpace(strings.TrimRight(raw, "\r"))
		switch {
		case strings.HasPrefix(t, "-P "):
			f := strings.Fields(t)
			if len(f) >= 3 {
				r.Policies = append(r.Policies, Policy{Chain: f[1], Target: f[2]})
				r.Parsed = true
			}
		case strings.HasPrefix(t, "-A "):
			r.Chains = append(r.Chains, t)
			r.Parsed = true
		}
	}
}

// ── writes ──────────────────────────────────────────────────────────────────

// Action is what a write does to one port rule.
type Action string

const (
	Open   Action = "open"
	Close  Action = "close"
	Delete Action = "delete" // remove one existing rule (DeletePlan)
)

// Target is a validated port (or a-b range) and protocol.
type Target struct {
	Port  string // "8080" or "8000-8010"
	Proto string // tcp | udp | sctp | dccp
}

// Spec is the target the way firewalld spells it: 8080/tcp, 8000-8010/udp.
func (t Target) Spec() string { return t.Port + "/" + t.Proto }

// ufwSpec is the target the way ufw spells it: a port range uses a colon
// (ufw(8): "1000:2000/tcp"), never a dash.
func (t Target) ufwSpec() string {
	return strings.ReplaceAll(t.Port, "-", ":") + "/" + t.Proto
}

// Why a target was refused. The window maps these to its own words, so the
// package itself stays language-free.
const (
	ReasonPortSyntax = "port_syntax"
	ReasonPortRange  = "port_range"
	ReasonProto      = "proto"
)

// TargetError says a port or protocol was refused, with the offending value.
type TargetError struct {
	Reason string
	Detail string
}

func (e *TargetError) Error() string { return e.Reason + ": " + e.Detail }

// ValidateTarget checks a port (1..65535, or a range a-b with a<=b) and a
// protocol (tcp/udp/sctp/dccp) and returns the normalised pair.
func ValidateTarget(port, proto string) (Target, error) {
	port = strings.TrimSpace(port)
	p := strings.ToLower(strings.TrimSpace(proto))
	if !protocols[p] {
		return Target{}, &TargetError{Reason: ReasonProto, Detail: proto}
	}
	if lo, hi, isRange := strings.Cut(port, "-"); isRange {
		if !allDigits(lo) || !allDigits(hi) {
			return Target{}, &TargetError{Reason: ReasonPortSyntax, Detail: port}
		}
		a, _ := strconv.Atoi(lo)
		b, _ := strconv.Atoi(hi)
		if a < 1 || b > 65535 || a > b {
			return Target{}, &TargetError{Reason: ReasonPortRange, Detail: port}
		}
		return Target{Port: strconv.Itoa(a) + "-" + strconv.Itoa(b), Proto: p}, nil
	}
	if !allDigits(port) {
		return Target{}, &TargetError{Reason: ReasonPortSyntax, Detail: port}
	}
	n, _ := strconv.Atoi(port)
	if n < 1 || n > 65535 {
		return Target{}, &TargetError{Reason: ReasonPortRange, Detail: port}
	}
	return Target{Port: strconv.Itoa(n), Proto: p}, nil
}

var protocols = map[string]bool{"tcp": true, "udp": true, "sctp": true, "dccp": true}

// allDigits reports s is a non-empty run of ASCII digits: Atoi alone would
// accept "+80" and "-1".
func allDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// shellQuote wraps one argument in single quotes for a POSIX shell, the rule
// safeops.shellQuote (unexported there) follows. Every argument here is
// validated first; the quoting is the second layer.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// Plan is one validated change: the exact shell commands the window shows in
// its confirmation strip and sends verbatim in one OpExec.
//
// An Open or Close plan carries the port Target it was built from; a Delete
// plan (DeletePlan) carries the Rule row it removes instead and leaves Target
// zero.
type Plan struct {
	Backend   string
	Action    Action
	Target    Target
	Permanent bool
	Commands  []string
	Rule      Rule
}

// Script is the whole change as one shell line, what the confirm strip shows.
func (p Plan) Script() string { return strings.Join(p.Commands, " && ") }

// BuildPlan validates the port and protocol and builds the exact commands for
// one change. Only firewalld and ufw may be changed in this version: nftables
// and iptables return an error, and the window never offers them a write form.
//
// firewalld: `firewall-cmd [--permanent] --add-port=<port>/<proto>` (or
// --remove-port); a permanent change is followed by `firewall-cmd --reload` to
// activate it. ufw: matches the rule by name rather than by its row number,
// because the numbers shift with every rule change.
func BuildPlan(backend string, action Action, port, proto string, permanent bool) (Plan, error) {
	target, err := ValidateTarget(port, proto)
	if err != nil {
		return Plan{}, err
	}
	if action != Open && action != Close {
		return Plan{}, fmt.Errorf("unknown firewall action %q", action)
	}
	p := Plan{Backend: backend, Action: action, Target: target}
	switch backend {
	case Firewalld:
		p.Permanent = permanent
		flag := "--add-port="
		if action == Close {
			flag = "--remove-port="
		}
		prefix := "firewall-cmd "
		if permanent {
			prefix = "firewall-cmd --permanent "
		}
		p.Commands = []string{prefix + flag + shellQuote(target.Spec())}
		if permanent {
			p.Commands = append(p.Commands, "firewall-cmd --reload")
		}
	case Ufw:
		verb := "allow"
		if action == Close {
			verb = "delete allow"
		}
		p.Commands = []string{"ufw " + verb + " " + shellQuote(target.ufwSpec())}
	default:
		return Plan{}, fmt.Errorf("write is not available for %q in this version", backend)
	}
	return p, nil
}
