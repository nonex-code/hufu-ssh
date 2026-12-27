// Package systemd is the pure half of the 服务 sub view: the systemctl /
// journalctl commands it builds, the unit-name whitelist a name has to pass
// before it is ever quoted into a command, and the parsers for the output.
// No I/O and no GUI, so the exact command line, the whitelist and every
// parsing tolerance can be pinned by a unit test.
package systemd

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// markerGlyphs are what systemd prefixes a failed unit with when --plain is
// not given: ● in current versions, a handful of others in older ones.
const markerGlyphs = "●○*•×"

// ListCommand reads every service unit, active or not: --all includes the
// inactive ones, --no-pager keeps a pager from waiting on a tty, --plain drops
// the ● marker and the ellipsis, --no-legend drops the header / legend /
// footer. ParseList still tolerates all of what those two flags remove, for a
// host whose systemctl is older than the flags.
const ListCommand = "systemctl list-units --type=service --all --no-pager --plain --no-legend"

// JournalLines is how many journal lines the sub view reads per unit.
const JournalLines = 200

// maxUnitLen caps a unit name. The longest real unit name is far below it;
// the cap keeps a pasted blob from reaching the remote shell at all.
const maxUnitLen = 256

// unitRe is the whitelist a unit name must match: letters, digits and the
// punctuation systemd itself uses in unit names (@ for template instances,
// . for the type suffix, _ - : for the rest). Everything else — a space, a
// quote, a semicolon, a newline, a NUL — is refused before a command is built,
// so shellQuote is a second belt, not the only one.
var unitRe = regexp.MustCompile(`^[A-Za-z0-9@._:-]+$`)

// ValidateUnit reports why a unit name cannot be sent to systemctl; nil means
// it may be quoted into a command.
func ValidateUnit(unit string) error {
	if unit == "" {
		return fmt.Errorf("unit name is empty")
	}
	if len(unit) > maxUnitLen {
		return fmt.Errorf("unit name is too long (%d > %d)", len(unit), maxUnitLen)
	}
	if strings.ContainsAny(unit, "\x00\r\n") {
		return fmt.Errorf("unit name contains a control character (NUL or newline): %q", unit)
	}
	if strings.ContainsAny(unit, " \t") {
		return fmt.Errorf("unit name contains whitespace: %q", unit)
	}
	if strings.HasPrefix(unit, "-") {
		// A leading dash would reach systemctl as an option, not as a unit.
		return fmt.Errorf("unit name must not start with '-': %q", unit)
	}
	if !unitRe.MatchString(unit) {
		return fmt.Errorf("unit name has a character outside the whitelist [A-Za-z0-9@._:-]: %q", unit)
	}
	if !strings.Contains(unit, ".") || strings.HasPrefix(unit, ".") || strings.HasSuffix(unit, ".") {
		return fmt.Errorf("unit name needs a type suffix such as .service: %q", unit)
	}
	return nil
}

// IsServiceUnit reports whether the name is a .service unit. Only those may be
// changed from the sub view: timers, sockets, mounts and targets are listed
// read-only.
func IsServiceUnit(unit string) bool {
	return len(unit) > len(".service") && strings.HasSuffix(unit, ".service")
}

// criticalUnits names the machine's own core services: the ones whose stop or
// disable takes the host — or the very session the operator is working through
// — away. They are read-only in the 服务 sub view (no buttons, the reason on
// screen) and WriteCommand refuses them too, so a caller that gets past the
// view is still blocked.
//
// The keys are base names without the .service suffix:
//
//   - ssh, sshd: the session itself. Stopping sshd ends the SSH connection the
//     operator is typing into, and the host cannot be reached again.
//   - network, networking, NetworkManager, systemd-networkd, systemd-resolved:
//     the network stack. Without it the host is unreachable and no further
//     command arrives; resolved is the DNS every name lookup goes through.
//   - systemd-logind, systemd-journald, systemd-udevd, systemd-timesyncd: the
//     systemd core. logind owns the login sessions (including sudo), journald
//     is the only record of what happened, udevd owns the devices and
//     timesyncd the clock.
//   - dbus, dbus-broker: the message bus every service and session talks over.
//   - firewalld, ufw, nftables, iptables: the host firewall. Disabling it
//     opens the box up while the operator believes it is protected.
//   - auditd: the audit trail.
var criticalUnits = map[string]bool{
	"ssh": true, "sshd": true,
	"network": true, "networking": true, "networkmanager": true,
	"systemd-networkd": true, "systemd-resolved": true,
	"systemd-logind": true, "systemd-journald": true,
	"systemd-udevd": true, "systemd-timesyncd": true,
	"dbus": true, "dbus-broker": true,
	"firewalld": true, "ufw": true, "nftables": true, "iptables": true,
	"auditd": true,
}

// criticalBase normalises a unit name to the base name criticalUnits is written
// in: no surrounding space, lower case, no .service suffix and no @instance, so
// "sshd@1.service" and "SSHD.SERVICE" both come out as "sshd". systemctl
// prints the unit file's own spelling, so the lookup must not depend on it.
func criticalBase(unit string) string {
	name := strings.ToLower(strings.TrimSpace(unit))
	name = strings.TrimSuffix(name, ".service")
	if i := strings.Index(name, "@"); i >= 0 {
		name = name[:i]
	}
	return name
}

// IsCritical reports whether the unit is one of the critical system services
// (criticalUnits) this application never changes. An unknown unit is not
// critical: the list is a denylist, so a new service keeps its actions.
func IsCritical(unit string) bool {
	return criticalUnits[criticalBase(unit)]
}

// shellQuote wraps one argument in single quotes for a POSIX shell: a value
// from a caller can never break out and become a second command. Same rule as
// internal/safeops and internal/container (the literal escape sequence is kept
// out of this comment because gofmt rewrites two adjacent single quotes in a
// doc comment into a curly quote).
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// Service is one row of `systemctl list-units --type=service`: the four state
// columns systemctl prints and the description after them.
type Service struct {
	Unit        string
	Load        string
	Active      string
	Sub         string
	Description string
}

// Failed reports whether systemd has the unit in the failed state.
func (s Service) Failed() bool {
	return s.Active == "failed" || s.Sub == "failed"
}

// ParseList reads the output of ListCommand (or of the same command on a
// systemctl without those flags). It tolerates what systemd versions print
// around the rows: a header line, the ● failed marker (with --plain missing it
// is its own column — sometimes glued to the unit name), the legend block and
// the footer hints, CRLF line endings, and an empty list ("0 loaded units
// listed." or no output at all). The columns themselves are always UNIT LOAD
// ACTIVE SUB DESCRIPTION; a line whose first column is not a valid unit name
// is one of the non-row lines and is dropped.
func ParseList(out string) []Service {
	var list []Service
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimRight(line, "\r")
		f := strings.Fields(line)
		if len(f) == 0 {
			continue
		}
		// Without --plain a failed unit carries a marker glyph, either as its
		// own column or glued to the unit name.
		unit := strings.TrimLeft(f[0], markerGlyphs)
		if unit == "" {
			f = f[1:]
			if len(f) < 4 {
				continue
			}
			unit = f[0]
		}
		if len(f) < 4 || ValidateUnit(unit) != nil {
			continue // a header ("UNIT LOAD ACTIVE SUB DESCRIPTION"), a hint, "..."
		}
		list = append(list, Service{
			Unit:        unit,
			Load:        f[1],
			Active:      f[2],
			Sub:         f[3],
			Description: strings.Join(f[4:], " "),
		})
	}
	return list
}

// SortFailedFirst orders the list for the table: failed units first, then by
// unit name, so a failed unit is at the top whatever the in-page filter.
func SortFailedFirst(list []Service) {
	sort.SliceStable(list, func(i, j int) bool {
		fi, fj := list[i].Failed(), list[j].Failed()
		if fi != fj {
			return fi
		}
		return list[i].Unit < list[j].Unit
	})
}

// Match reports whether a service passes the in-page filter: the query is
// matched case-insensitively against the unit name and its description.
func Match(s Service, query string) bool {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return true
	}
	return strings.Contains(strings.ToLower(s.Unit), q) ||
		strings.Contains(strings.ToLower(s.Description), q)
}

// ShowKeys is the property set ShowCommand asks for, in the order the summary
// card lists them.
var ShowKeys = []string{
	"Id", "Description", "LoadState", "ActiveState", "SubState", "UnitFileState",
	"MainPID", "ExecMainStatus", "FragmentPath", "Triggers", "TriggeredBy",
}

// ShowCommand builds the read-only `systemctl show` of one unit: the properties
// ShowKeys names, in one call.
func ShowCommand(unit string) (string, error) {
	if err := ValidateUnit(unit); err != nil {
		return "", err
	}
	return "systemctl show " + shellQuote(unit) + " -p " + strings.Join(ShowKeys, ",") + " --no-pager", nil
}

// ParseShow reads `systemctl show`'s Key=Value lines into a map. A line without
// '=' is skipped; a key that appears twice keeps the last value.
func ParseShow(out string) map[string]string {
	props := make(map[string]string)
	for _, line := range strings.Split(out, "\n") {
		k, v, ok := strings.Cut(strings.TrimRight(line, "\r"), "=")
		if !ok || k == "" {
			continue
		}
		props[k] = v
	}
	return props
}

// JournalCommand builds the read-only journal read of one unit. journalctl only
// reads, so nothing here asks for approval.
func JournalCommand(unit string) (string, error) {
	if err := ValidateUnit(unit); err != nil {
		return "", err
	}
	return "journalctl -u " + shellQuote(unit) + " -n " + strconv.Itoa(JournalLines) + " --no-pager", nil
}

// Verb is one of the six changing systemctl verbs the sub view offers.
type Verb string

const (
	Start   Verb = "start"
	Stop    Verb = "stop"
	Restart Verb = "restart"
	Reload  Verb = "reload"
	Enable  Verb = "enable"
	Disable Verb = "disable"
)

// Verbs is the action list in display order.
var Verbs = []Verb{Start, Stop, Restart, Reload, Enable, Disable}

// TakesNow reports whether --now applies to this verb: enable and disable have
// it, the others have no --now option.
func (v Verb) TakesNow() bool { return v == Enable || v == Disable }

// WriteCommand builds `systemctl <verb> [--now] <unit>` for one changing
// action. The caller shows this exact line and waits for 确认 before sending it
// with RequireApproval; nothing here executes anything.
func WriteCommand(verb Verb, unit string, now bool) (string, error) {
	if err := ValidateUnit(unit); err != nil {
		return "", err
	}
	if !IsServiceUnit(unit) {
		return "", fmt.Errorf("only .service units can be changed: %q", unit)
	}
	// A critical system service is refused here as well as in the view: this
	// is the function that builds the command, so nothing that calls it — now
	// or later — can build a stop for sshd.
	if IsCritical(unit) {
		return "", fmt.Errorf("refusing to change a critical system service: %q", unit)
	}
	switch verb {
	case Start, Stop, Restart, Reload, Enable, Disable:
	default:
		return "", fmt.Errorf("unsupported systemctl verb %q", verb)
	}
	if now && !verb.TakesNow() {
		return "", fmt.Errorf("--now only applies to enable / disable, not %s", verb)
	}
	cmd := "systemctl " + string(verb)
	if now {
		cmd += " --now"
	}
	return cmd + " " + shellQuote(unit), nil
}

// notSystemdText are the answers a host without systemd gives instead of a
// unit list: systemd present but not PID 1 (containers, WSL, sysvinit) or no
// systemctl binary at all (the shell's not-found message, 127).
var notSystemdText = []string{
	"System has not been booted with systemd",
	"Failed to connect to bus",
	"systemctl: command not found",
	"systemctl: not found",
	"systemctl: No such file or directory",
}

// IsNotSystemd reports whether text is a host's "there is no systemd here"
// answer. The sub view shows that as an explanation of the host, not as an
// error.
func IsNotSystemd(text string) bool {
	for _, s := range notSystemdText {
		if strings.Contains(text, s) {
			return true
		}
	}
	return false
}
