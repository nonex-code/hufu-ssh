// Package cronjobs is the pure side of the 运维 window's 定时任务 tab: it reads
// what `crontab -l` and `systemctl list-timers` answer, validates the fields a
// human types, and builds the shell commands that replace the crontab or act on
// a timer. Nothing here touches a host: the GUI sends these strings over one
// OpExec and hands the answers back.
//
// Everything here is a pure function so the parsing and the command building
// can be tested against real `crontab -l` and `systemctl list-timers` output.
package cronjobs

import (
	"encoding/base64"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// ListCrontabCommand reads the user's crontab. Exit 0 is its text; a non-zero
// exit whose output says "no crontab" means the user has none (see ParseRead).
const ListCrontabCommand = "crontab -l"

// ListTimersCommand lists every systemd timer, loaded or not, on one page.
const ListTimersCommand = "systemctl list-timers --all --no-pager"

// ── validation ─────────────────────────────────────────────────────────────

// Field names one form field of a crontab entry. The value is what a
// FieldError carries, so the GUI can name the field in the user's language.
type Field string

const (
	FieldMinute  Field = "minute"
	FieldHour    Field = "hour"
	FieldDom     Field = "dom"
	FieldMonth   Field = "month"
	FieldDow     Field = "dow"
	FieldCommand Field = "command"
)

// Reason says why a field was refused. This package holds no UI text: the GUI
// turns the reason into a sentence in the user's language.
type Reason string

const (
	ReasonEmpty   Reason = "empty"
	ReasonChars   Reason = "chars"
	ReasonRange   Reason = "range"
	ReasonOrder   Reason = "order"
	ReasonStep    Reason = "step"
	ReasonNewline Reason = "newline"
	ReasonNUL     Reason = "nul"
)

// FieldError is one rejected form field. Min and Max are set for ReasonRange.
type FieldError struct {
	Field  Field
	Value  string
	Reason Reason
	Min    int
	Max    int
}

func (e *FieldError) Error() string {
	switch e.Reason {
	case ReasonEmpty:
		return fmt.Sprintf("%s must not be empty", e.Field)
	case ReasonChars:
		return fmt.Sprintf("%s %q contains an invalid character", e.Field, e.Value)
	case ReasonRange:
		return fmt.Sprintf("%s %q is outside %d-%d", e.Field, e.Value, e.Min, e.Max)
	case ReasonOrder:
		return fmt.Sprintf("%s %q starts after it ends", e.Field, e.Value)
	case ReasonStep:
		return fmt.Sprintf("%s %q has an invalid step", e.Field, e.Value)
	case ReasonNewline:
		return fmt.Sprintf("%s contains a line break", e.Field)
	case ReasonNUL:
		return fmt.Sprintf("%s contains a NUL byte", e.Field)
	}
	return fmt.Sprintf("%s %q is invalid", e.Field, e.Value)
}

var (
	monthNames = map[string]int{
		"jan": 1, "feb": 2, "mar": 3, "apr": 4, "may": 5, "jun": 6,
		"jul": 7, "aug": 8, "sep": 9, "oct": 10, "nov": 11, "dec": 12,
	}
	dowNames = map[string]int{
		"sun": 0, "mon": 1, "tue": 2, "wed": 3, "thu": 4, "fri": 5, "sat": 6,
	}
)

// fieldSpec is the accepted range of one time field and, for month and day of
// week, the names cron also accepts.
func fieldSpec(k Field) (lo, hi int, names map[string]int) {
	switch k {
	case FieldMinute:
		return 0, 59, nil
	case FieldHour:
		return 0, 23, nil
	case FieldDom:
		return 1, 31, nil
	case FieldMonth:
		return 1, 12, monthNames
	case FieldDow:
		return 0, 7, dowNames
	}
	return 0, -1, nil
}

// ValidateField checks one of the five time fields: a comma-separated list of
// "*", "n", "n-m", each optionally followed by "/step", where n and m are in
// the field's range (month and day-of-week also accept their names).
func ValidateField(k Field, raw string) error {
	lo, hi, names := fieldSpec(k)
	if hi < lo {
		return &FieldError{Field: k, Value: raw, Reason: ReasonChars}
	}
	v := strings.TrimSpace(raw)
	if v == "" {
		return &FieldError{Field: k, Value: raw, Reason: ReasonEmpty}
	}
	for _, item := range strings.Split(v, ",") {
		if item == "" {
			return &FieldError{Field: k, Value: raw, Reason: ReasonChars}
		}
		base, step, hasStep := strings.Cut(item, "/")
		if hasStep {
			if !allDigits(step) {
				return &FieldError{Field: k, Value: item, Reason: ReasonStep}
			}
			n, err := strconv.Atoi(step)
			if err != nil || n < 1 || n > hi {
				return &FieldError{Field: k, Value: item, Reason: ReasonStep}
			}
			if base == "" {
				return &FieldError{Field: k, Value: item, Reason: ReasonChars}
			}
		}
		if base == "*" {
			continue
		}
		if a, b, isRange := strings.Cut(base, "-"); isRange {
			va, err := fieldValue(k, a, lo, hi, names)
			if err != nil {
				return err
			}
			vb, err := fieldValue(k, b, lo, hi, names)
			if err != nil {
				return err
			}
			if va > vb {
				return &FieldError{Field: k, Value: item, Reason: ReasonOrder}
			}
			continue
		}
		if _, err := fieldValue(k, base, lo, hi, names); err != nil {
			return err
		}
	}
	return nil
}

// fieldValue resolves one value token: a number in [lo, hi] or, when the field
// has names, a three-letter name.
func fieldValue(k Field, tok string, lo, hi int, names map[string]int) (int, error) {
	if names != nil {
		if n, ok := names[strings.ToLower(tok)]; ok {
			return n, nil
		}
	}
	if !allDigits(tok) || len(tok) > 4 {
		return 0, &FieldError{Field: k, Value: tok, Reason: ReasonChars}
	}
	n, err := strconv.Atoi(tok)
	if err != nil {
		return 0, &FieldError{Field: k, Value: tok, Reason: ReasonChars}
	}
	if n < lo || n > hi {
		return 0, &FieldError{Field: k, Value: tok, Reason: ReasonRange, Min: lo, Max: hi}
	}
	return n, nil
}

// ValidateSchedule checks all five time fields in order.
func ValidateSchedule(minute, hour, dom, month, dow string) error {
	for _, f := range []struct {
		k Field
		v string
	}{
		{FieldMinute, minute},
		{FieldHour, hour},
		{FieldDom, dom},
		{FieldMonth, month},
		{FieldDow, dow},
	} {
		if err := ValidateField(f.k, f.v); err != nil {
			return err
		}
	}
	return nil
}

// ValidateCommand checks the command of one entry: it must carry something and
// cannot hold a line break or a NUL byte, because a crontab line is one line
// and the text is written back verbatim. It returns the trimmed command.
func ValidateCommand(raw string) (string, error) {
	if strings.ContainsRune(raw, '\x00') {
		return "", &FieldError{Field: FieldCommand, Reason: ReasonNUL}
	}
	if strings.ContainsAny(raw, "\n\r") {
		return "", &FieldError{Field: FieldCommand, Reason: ReasonNewline}
	}
	cmd := strings.TrimSpace(raw)
	if cmd == "" {
		return "", &FieldError{Field: FieldCommand, Reason: ReasonEmpty}
	}
	return cmd, nil
}

func allDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// ── crontab parsing and editing ────────────────────────────────────────────

// Entry is one crontab line that carries a schedule: the five time fields and
// the command. A special line (@reboot, @daily, …) keeps its keyword in Minute
// and leaves the other four fields empty.
type Entry struct {
	// Line is the index of the entry in Crontab.Lines.
	Line    int
	Minute  string
	Hour    string
	Dom     string
	Month   string
	Dow     string
	Command string
}

// Crontab is a crontab split into its verbatim lines plus the entries inside
// them. Comments, blank lines and NAME=value settings are kept in Lines so a
// write back never drops a setting the human put there.
type Crontab struct {
	Lines   []string
	Entries []Entry
}

// ParseCrontab splits `crontab -l` output into lines and entries. A line that
// is not an entry (a comment, a blank line, NAME=value, or something this
// parser cannot read) stays in Lines untouched and is simply not listed as an
// entry: reading a host's crontab never fails on an odd line.
func ParseCrontab(text string) Crontab {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	if text == "" {
		return Crontab{}
	}
	lines := strings.Split(text, "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return Crontab{Lines: lines, Entries: entriesOf(lines)}
}

// Text joins the lines back into a file, with the trailing newline cron - and
// every editor expect. An empty crontab is the empty string.
func (c Crontab) Text() string {
	if len(c.Lines) == 0 {
		return ""
	}
	return strings.Join(c.Lines, "\n") + "\n"
}

// Add validates the six fields and appends the entry as the last line. A
// refused field leaves the crontab untouched.
func (c *Crontab) Add(minute, hour, dom, month, dow, command string) error {
	if err := ValidateSchedule(minute, hour, dom, month, dow); err != nil {
		return err
	}
	cmd, err := ValidateCommand(command)
	if err != nil {
		return err
	}
	line := strings.Join([]string{
		strings.TrimSpace(minute), strings.TrimSpace(hour), strings.TrimSpace(dom),
		strings.TrimSpace(month), strings.TrimSpace(dow), cmd,
	}, " ")
	lines := make([]string, 0, len(c.Lines)+1)
	lines = append(lines, c.Lines...)
	lines = append(lines, line)
	c.Lines = lines
	c.Entries = entriesOf(lines)
	return nil
}

// Delete removes the i-th entry's line (0-based index into Entries). Every
// other line — comments and NAME=value settings included — is left in place.
func (c *Crontab) Delete(i int) error {
	if i < 0 || i >= len(c.Entries) {
		return fmt.Errorf("no crontab entry at index %d", i)
	}
	line := c.Entries[i].Line
	lines := make([]string, 0, len(c.Lines)-1)
	lines = append(lines, c.Lines[:line]...)
	lines = append(lines, c.Lines[line+1:]...)
	c.Lines = lines
	c.Entries = entriesOf(lines)
	return nil
}

func entriesOf(lines []string) []Entry {
	var out []Entry
	for i, raw := range lines {
		if e, ok := parseEntryLine(i, raw); ok {
			out = append(out, e)
		}
	}
	return out
}

func parseEntryLine(i int, raw string) (Entry, bool) {
	line := strings.TrimSpace(raw)
	if line == "" || strings.HasPrefix(line, "#") {
		return Entry{}, false
	}
	if isEnvAssignment(line) {
		return Entry{}, false
	}
	if strings.HasPrefix(line, "@") {
		kw, rest := cutToken(line)
		if !isSpecial(kw) || strings.TrimSpace(rest) == "" {
			return Entry{}, false
		}
		return Entry{Line: i, Minute: kw, Command: strings.TrimSpace(rest)}, true
	}
	fields, cmd, ok := splitCronLine(line)
	if !ok {
		return Entry{}, false
	}
	return Entry{
		Line: i, Minute: fields[0], Hour: fields[1], Dom: fields[2],
		Month: fields[3], Dow: fields[4], Command: cmd,
	}, true
}

// splitCronLine cuts the five time fields off a cron line and returns what is
// left as the command, so spaces inside the command survive.
func splitCronLine(line string) ([5]string, string, bool) {
	var fields [5]string
	rest := strings.TrimLeft(line, " \t")
	for i := 0; i < 5; i++ {
		tok, after := cutToken(rest)
		if tok == "" {
			return fields, "", false
		}
		fields[i] = tok
		rest = strings.TrimLeft(after, " \t")
	}
	if rest == "" {
		return fields, "", false
	}
	return fields, rest, true
}

// cutToken returns the first whitespace-delimited token and the rest.
func cutToken(s string) (string, string) {
	s = strings.TrimLeft(s, " \t")
	i := strings.IndexAny(s, " \t")
	if i < 0 {
		return s, ""
	}
	return s[:i], s[i:]
}

func isEnvAssignment(line string) bool {
	i := strings.IndexByte(line, '=')
	if i <= 0 {
		return false
	}
	name := line[:i]
	for j := 0; j < len(name); j++ {
		ch := name[j]
		ok := ch == '_' || (ch >= 'A' && ch <= 'Z') || (ch >= 'a' && ch <= 'z') ||
			(j > 0 && ch >= '0' && ch <= '9')
		if !ok {
			return false
		}
	}
	return true
}

func isSpecial(kw string) bool {
	switch kw {
	case "@reboot", "@yearly", "@annually", "@monthly", "@weekly", "@daily", "@midnight", "@hourly":
		return true
	}
	return false
}

// ── reading and writing the crontab ────────────────────────────────────────

// ParseRead interprets one `crontab -l` answer in the shape the exec seam
// delivers it: the output and the error of the call. No error is the crontab's
// text; a failed call whose text says "no crontab" (cron prints "no crontab for
// <user>" on stderr and exits 1) means the user has none yet — an empty
// crontab, not a failure. Any other error is returned unchanged, so the caller
// can show the exit status and the host's own words it carries.
func ParseRead(stdout string, err error) (Crontab, bool, error) {
	if err == nil {
		return ParseCrontab(stdout), false, nil
	}
	if IsNoCrontab(err.Error()) {
		return Crontab{}, true, nil
	}
	return Crontab{}, false, err
}

// IsNoCrontab reports whether a failed `crontab -l` means only that the user
// has no crontab. The text may be the raw stderr or the seam's own description
// of the failure ("exit 1: no crontab for deploy").
func IsNoCrontab(text string) bool {
	return strings.Contains(strings.ToLower(text), "no crontab")
}

// WriteCommand is the one shell script that replaces the whole crontab: the
// new file travels base64 encoded inside single quotes, so a command line
// holding quotes, $, backticks or a newline is never parsed by the remote
// shell. Base64 uses only [A-Za-z0-9+/=], which cannot end the quoted word.
func WriteCommand(text string) string {
	enc := base64.StdEncoding.EncodeToString([]byte(text))
	return "printf %s '" + enc + "' | base64 -d | crontab -"
}

// ShellQuote wraps one already validated argument in single quotes for a POSIX
// shell: a value can never break out and become a second command.
func ShellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// ── systemd timers ─────────────────────────────────────────────────────────

// Timer is one row of `systemctl list-timers --all --no-pager`.
type Timer struct {
	Next      string
	Left      string
	Last      string
	Passed    string
	Unit      string
	Activates string
}

var dateTokenRe = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)

// ParseTimers reads `systemctl list-timers --all --no-pager` output into rows.
// The time columns are free-form ("Mon 2024-06-03 06:00:00 UTC", "2h 3min
// left", "42min ago", "n/a") and their widths depend on the host, so a row is
// recognised by its .timer unit name and the columns are found by shape: the
// header, the "N timers listed." footer and anything else without a timer unit
// are skipped.
func ParseTimers(text string) []Timer {
	var out []Timer
	text = strings.ReplaceAll(text, "\r\n", "\n")
	for _, line := range strings.Split(text, "\n") {
		if t, ok := parseTimerLine(line); ok {
			out = append(out, t)
		}
	}
	return out
}

func parseTimerLine(line string) (Timer, bool) {
	fields := strings.Fields(line)
	if len(fields) < 4 {
		return Timer{}, false
	}
	unitIdx := -1
	for i := 1; i < len(fields); i++ {
		if strings.HasSuffix(fields[i], ".timer") {
			unitIdx = i
			break
		}
	}
	if unitIdx < 1 {
		return Timer{}, false
	}
	t := Timer{Unit: fields[unitIdx]}
	if unitIdx+1 < len(fields) {
		t.Activates = strings.Join(fields[unitIdx+1:], " ")
	}
	rest := fields[:unitIdx]
	// NEXT: "n/a" or the date "Mon 2024-06-03 06:00:00 UTC".
	switch {
	case rest[0] == "n/a":
		t.Next = "n/a"
		rest = rest[1:]
	case len(rest) >= 3 && dateTokenRe.MatchString(rest[1]) && strings.Contains(rest[2], ":"):
		end := 3
		if end < len(rest) && !looksLikeDuration(rest[end]) {
			end++ // the timezone token
		}
		t.Next = strings.Join(rest[:end], " ")
		rest = rest[end:]
	default:
		t.Next = rest[0]
		rest = rest[1:]
	}
	// LAST is the rightmost date-shaped column; PASSED follows it. Without a
	// date the last two tokens are LAST ("n/a") and PASSED.
	for k := len(rest) - 2; k >= 1; k-- {
		if !dateTokenRe.MatchString(rest[k]) || !strings.Contains(rest[k+1], ":") {
			continue
		}
		end := k + 2
		if k+2 < len(rest) && !looksLikeDuration(rest[k+2]) {
			end++ // the timezone token
		}
		t.Last = strings.Join(rest[k-1:end], " ")
		t.Left = strings.Join(rest[:k-1], " ")
		t.Passed = strings.Join(rest[end:], " ")
		return t, true
	}
	switch {
	case len(rest) >= 2:
		t.Last = rest[len(rest)-2]
		t.Passed = rest[len(rest)-1]
		t.Left = strings.Join(rest[:len(rest)-2], " ")
	default:
		t.Left = strings.Join(rest, " ")
	}
	return t, true
}

// looksLikeDuration reports whether a token is a relative time ("5h", "3min",
// "42s", "ago", "n/a") rather than a timezone name ("UTC", "CEST").
func looksLikeDuration(tok string) bool {
	if tok == "ago" || tok == "n/a" {
		return true
	}
	for i := 0; i < len(tok); i++ {
		if tok[i] >= '0' && tok[i] <= '9' {
			return true
		}
	}
	return false
}

var unitNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.@:\\-]*$`)

// ValidateUnit checks a systemd unit name before it is quoted into a command:
// letters, digits and the unit alphabet only, with at least one dot and a
// length every host accepts.
func ValidateUnit(unit string) error {
	if unit == "" || len(unit) > 256 || !strings.Contains(unit, ".") || !unitNameRe.MatchString(unit) {
		return fmt.Errorf("invalid unit name %q", unit)
	}
	return nil
}

// TimerCommand builds the script for one systemd action on one unit. The unit
// is validated first and then quoted, so a name read from the host's own
// output can never smuggle a second command.
func TimerCommand(action, unit string) (string, error) {
	switch action {
	case "start", "stop", "enable", "disable":
	default:
		return "", fmt.Errorf("unknown timer action %q", action)
	}
	if err := ValidateUnit(unit); err != nil {
		return "", err
	}
	return "systemctl " + action + " " + ShellQuote(unit), nil
}
