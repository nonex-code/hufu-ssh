package cronjobs

import (
	"encoding/base64"
	"errors"
	"strings"
	"testing"

	"github.com/nonex-code/hufu-ssh/internal/shellast"
)

// sampleCrontab is a real `crontab -l` answer: Debian's comments and
// NAME=value settings, tab-separated fields, a multi-word command, a weekday
// name, a month name and an @reboot line.
const sampleCrontab = `# Edit this file to introduce tasks to be run by cron.
#
# m h  dom mon dow   command
SHELL=/bin/bash
PATH=/usr/local/sbin:/usr/local/bin:/sbin:/bin:/usr/sbin:/usr/bin
MAILTO=deploy
17 *	* * *	cd / && run-parts --report /etc/cron.hourly
25 6	* * *	test -x /usr/sbin/anacron || ( cd / && run-parts --report /etc/cron.daily )
47 6	* * 7	/usr/local/bin/weekly-report --mail ops@example.com
0 3 * * * /usr/local/bin/backup.sh --dest /srv/backup
*/5 * * * * echo "tick" >> /tmp/tick.log
@reboot /usr/local/bin/warmup
30 2 1 jan * /usr/bin/monthly-check --quiet
`

func TestParseCrontabRealOutput(t *testing.T) {
	c := ParseCrontab(sampleCrontab)
	if len(c.Lines) != 13 {
		t.Fatalf("lines = %d, want 13: %q", len(c.Lines), c.Lines)
	}
	if len(c.Entries) != 7 {
		t.Fatalf("entries = %d, want 7: %+v", len(c.Entries), c.Entries)
	}
	// Comments and NAME=value settings are not entries but stay in Lines.
	if c.Entries[0].Line != 6 {
		t.Fatalf("first entry line = %d, want 6", c.Entries[0].Line)
	}
	first := c.Entries[0]
	if first.Minute != "17" || first.Hour != "*" || first.Dom != "*" || first.Month != "*" || first.Dow != "*" {
		t.Fatalf("first entry fields = %+v", first)
	}
	if first.Command != "cd / && run-parts --report /etc/cron.hourly" {
		t.Fatalf("first command = %q", first.Command)
	}
	// Spaces inside the command survive.
	if got := c.Entries[1].Command; got != "test -x /usr/sbin/anacron || ( cd / && run-parts --report /etc/cron.daily )" {
		t.Fatalf("second command = %q", got)
	}
	if d := c.Entries[2]; d.Dow != "7" || d.Command != "/usr/local/bin/weekly-report --mail ops@example.com" {
		t.Fatalf("weekly row = %+v", d)
	}
	if m := c.Entries[6]; m.Minute != "30" || m.Hour != "2" || m.Dom != "1" || m.Month != "jan" || m.Dow != "*" {
		t.Fatalf("monthly row = %+v", m)
	}
	// @reboot keeps its keyword in the first field and has no other time fields.
	rb := c.Entries[5]
	if rb.Minute != "@reboot" || rb.Hour != "" || rb.Dom != "" || rb.Month != "" || rb.Dow != "" {
		t.Fatalf("@reboot row = %+v", rb)
	}
	if rb.Command != "/usr/local/bin/warmup" {
		t.Fatalf("@reboot command = %q", rb.Command)
	}
	// The text round-trips byte for byte, comments and tabs included.
	if got := c.Text(); got != sampleCrontab {
		t.Fatalf("Text() round trip changed the crontab:\n%q\nwant\n%q", got, sampleCrontab)
	}
}

func TestParseCrontabTolerance(t *testing.T) {
	// CRLF input is read the same and written back as plain LF.
	crlf := strings.ReplaceAll(sampleCrontab, "\n", "\r\n")
	c := ParseCrontab(crlf)
	if len(c.Entries) != 7 {
		t.Fatalf("CRLF entries = %d, want 7", len(c.Entries))
	}
	if strings.Contains(c.Text(), "\r") {
		t.Fatal("Text() kept a carriage return")
	}
	// A line this parser cannot read is kept verbatim, not dropped and not an
	// error: reading a host's crontab never fails on an odd line.
	odd := "0 3 * * * /bin/ok\nthis line is not cron\n"
	c = ParseCrontab(odd)
	if len(c.Entries) != 1 || len(c.Lines) != 2 {
		t.Fatalf("odd line: entries = %d lines = %d", len(c.Entries), len(c.Lines))
	}
	if c.Text() != odd {
		t.Fatalf("odd line lost: %q", c.Text())
	}
	if left := ParseCrontab(""); len(left.Lines) != 0 || len(left.Entries) != 0 || left.Text() != "" {
		t.Fatalf("empty crontab = %+v text %q", left, left.Text())
	}
	// A line with only the five fields and no command is not an entry either.
	if c := ParseCrontab("0 3 * * *\n"); len(c.Entries) != 0 {
		t.Fatalf("commandless line parsed as entry: %+v", c.Entries)
	}
}

func TestCrontabAddAndDelete(t *testing.T) {
	c := ParseCrontab(sampleCrontab)

	if err := c.Add("0", "4", "*", "*", "1-5", " /usr/bin/cleanup --all "); err != nil {
		t.Fatalf("Add: %v", err)
	}
	if len(c.Entries) != 8 || len(c.Lines) != 14 {
		t.Fatalf("after Add: entries = %d lines = %d", len(c.Entries), len(c.Lines))
	}
	last := c.Entries[7]
	if last.Minute != "0" || last.Hour != "4" || last.Dow != "1-5" || last.Command != "/usr/bin/cleanup --all" {
		t.Fatalf("added entry = %+v", last)
	}
	if c.Lines[13] != "0 4 * * 1-5 /usr/bin/cleanup --all" {
		t.Fatalf("added line = %q", c.Lines[13])
	}
	if !strings.Contains(c.Text(), "SHELL=/bin/bash") || !strings.Contains(c.Text(), "MAILTO=deploy") {
		t.Fatal("Add dropped an env setting")
	}

	// A refused field leaves the crontab untouched.
	before := c.Text()
	err := c.Add("99", "4", "*", "*", "*", "/bin/true")
	var fe *FieldError
	if !errors.As(err, &fe) || fe.Field != FieldMinute || fe.Reason != ReasonRange || fe.Min != 0 || fe.Max != 59 {
		t.Fatalf("Add(99) error = %v", err)
	}
	if c.Text() != before {
		t.Fatal("a refused entry changed the crontab")
	}
	if err := c.Add("0", "4", "*", "*", "*", "a\nb"); err == nil {
		t.Fatal("a command with a newline was accepted")
	}
	if c.Text() != before {
		t.Fatal("a refused command changed the crontab")
	}

	// Deleting removes exactly that entry's line: comments, env settings and
	// the other entries survive, and the following entries re-index.
	if err := c.Delete(1); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if len(c.Entries) != 7 {
		t.Fatalf("after Delete: entries = %d, want 7", len(c.Entries))
	}
	text := c.Text()
	if strings.Contains(text, "anacron") {
		t.Fatalf("the deleted entry is still there: %q", text)
	}
	for _, keep := range []string{"SHELL=/bin/bash", "MAILTO=deploy", "# m h  dom mon dow   command", "/usr/local/bin/backup.sh"} {
		if !strings.Contains(text, keep) {
			t.Fatalf("Delete lost %q: %q", keep, text)
		}
	}
	if c.Entries[1].Line != 7 || c.Entries[1].Command != "/usr/local/bin/weekly-report --mail ops@example.com" {
		t.Fatalf("entries were not re-indexed: %+v", c.Entries[1])
	}

	// An index that is not there is an error and changes nothing.
	before = c.Text()
	if err := c.Delete(7); err == nil {
		t.Fatal("Delete(7) succeeded on a 7-entry crontab")
	}
	if err := c.Delete(-1); err == nil {
		t.Fatal("Delete(-1) succeeded")
	}
	if c.Text() != before {
		t.Fatal("a refused delete changed the crontab")
	}

	// An @reboot line can be deleted like any other entry.
	c = ParseCrontab("@reboot /bin/true\n")
	if err := c.Delete(0); err != nil {
		t.Fatalf("Delete(@reboot): %v", err)
	}
	if c.Text() != "" {
		t.Fatalf("after deleting the only line: %q", c.Text())
	}

	// Empty crontab: adding the first entry works.
	var empty Crontab
	if err := empty.Add("0", "4", "*", "*", "*", "/bin/true"); err != nil {
		t.Fatalf("Add to empty: %v", err)
	}
	if got := empty.Text(); got != "0 4 * * * /bin/true\n" {
		t.Fatalf("empty+add text = %q", got)
	}
}

func TestValidateField(t *testing.T) {
	valid := []struct {
		field Field
		value string
	}{
		{FieldMinute, "0"},
		{FieldMinute, "59"},
		{FieldMinute, "*"},
		{FieldMinute, "*/5"},
		{FieldMinute, "1,2,3"},
		{FieldMinute, "10-20"},
		{FieldMinute, "0-59/15"},
		{FieldMinute, "5/15"},
		{FieldHour, "0"},
		{FieldHour, "23"},
		{FieldHour, "0-23/2"},
		{FieldDom, "1"},
		{FieldDom, "31"},
		{FieldDom, "*/7"},
		{FieldMonth, "1"},
		{FieldMonth, "12"},
		{FieldMonth, "jan"},
		{FieldMonth, "JAN-DEC"},
		{FieldMonth, "1,6,12"},
		{FieldDow, "0"},
		{FieldDow, "7"},
		{FieldDow, "1-5"},
		{FieldDow, "mon"},
		{FieldDow, "MON-FRI"},
		{FieldDow, "Sun,Wed,7"},
	}
	for _, tc := range valid {
		if err := ValidateField(tc.field, tc.value); err != nil {
			t.Errorf("ValidateField(%s, %q) = %v, want nil", tc.field, tc.value, err)
		}
	}

	invalid := []struct {
		field  Field
		value  string
		reason Reason
	}{
		{FieldMinute, "", ReasonEmpty},
		{FieldMinute, "   ", ReasonEmpty},
		{FieldMinute, "60", ReasonRange},
		{FieldMinute, "-1", ReasonChars},
		{FieldMinute, "abc", ReasonChars},
		{FieldMinute, "1-", ReasonChars},
		{FieldMinute, "-5", ReasonChars},
		{FieldMinute, "1--2", ReasonChars},
		{FieldMinute, "1,", ReasonChars},
		{FieldMinute, ",1", ReasonChars},
		{FieldMinute, "1,,2", ReasonChars},
		{FieldMinute, "*/0", ReasonStep},
		{FieldMinute, "*/x", ReasonStep},
		{FieldMinute, "*/", ReasonStep},
		{FieldMinute, "/5", ReasonChars},
		{FieldMinute, "1/2/3", ReasonStep},
		{FieldMinute, "30-10", ReasonOrder},
		{FieldMinute, "5 10", ReasonChars},
		{FieldHour, "24", ReasonRange},
		{FieldDom, "0", ReasonRange},
		{FieldDom, "32", ReasonRange},
		{FieldMonth, "0", ReasonRange},
		{FieldMonth, "13", ReasonRange},
		{FieldMonth, "jan-dex", ReasonChars},
		{FieldMonth, "monday", ReasonChars},
		{FieldDow, "8", ReasonRange},
		{FieldDow, "funday", ReasonChars},
		{FieldMinute, "１", ReasonChars}, // a full-width digit is not a digit
	}
	for _, tc := range invalid {
		err := ValidateField(tc.field, tc.value)
		var fe *FieldError
		if !errors.As(err, &fe) {
			t.Errorf("ValidateField(%s, %q) = %v, want a *FieldError", tc.field, tc.value, err)
			continue
		}
		if fe.Field != tc.field || fe.Reason != tc.reason {
			t.Errorf("ValidateField(%s, %q) = field %s reason %s, want %s %s",
				tc.field, tc.value, fe.Field, fe.Reason, tc.field, tc.reason)
		}
	}
}

func TestValidateScheduleAndCommand(t *testing.T) {
	if err := ValidateSchedule("0", "3", "*", "*", "*"); err != nil {
		t.Fatalf("valid schedule: %v", err)
	}
	// The first refused field is the one reported.
	err := ValidateSchedule("0", "25", "32", "*", "*")
	var fe *FieldError
	if !errors.As(err, &fe) || fe.Field != FieldHour {
		t.Fatalf("ValidateSchedule = %v, want the hour", err)
	}

	if cmd, err := ValidateCommand("  /bin/echo hi; ls  "); err != nil || cmd != "/bin/echo hi; ls" {
		t.Fatalf("ValidateCommand = %q, %v", cmd, err)
	}
	cases := []struct {
		raw    string
		reason Reason
	}{
		{"", ReasonEmpty},
		{" \t ", ReasonEmpty},
		{"echo a\necho b", ReasonNewline},
		{"echo a\recho b", ReasonNewline},
		{"echo a\x00b", ReasonNUL},
	}
	for _, tc := range cases {
		_, err := ValidateCommand(tc.raw)
		var fe *FieldError
		if !errors.As(err, &fe) || fe.Field != FieldCommand || fe.Reason != tc.reason {
			t.Errorf("ValidateCommand(%q) = %v, want %s", tc.raw, err, tc.reason)
		}
	}
}

func TestParseRead(t *testing.T) {
	c, none, err := ParseRead(sampleCrontab, nil)
	if err != nil || none || len(c.Entries) != 7 {
		t.Fatalf("no error: entries = %d none = %v err = %v", len(c.Entries), none, err)
	}

	// A failed read that says "no crontab" is an empty crontab, not a failure —
	// whether the seam hands back the raw stderr or its own "exit N: ..." line.
	for _, msg := range []string{
		"exit 1: no crontab for deploy",
		"exit 1: No crontab for deploy",
		"crontab: no crontab for root",
		"exit 1: crontab: no crontab for deploy\nmore text",
	} {
		c, none, err := ParseRead("", errors.New(msg))
		if err != nil || !none || len(c.Entries) != 0 {
			t.Errorf("ParseRead(%q) = entries %d none %v err %v, want an empty crontab",
				msg, len(c.Entries), none, err)
		}
	}

	// Anything else comes back unchanged, so the page can show the exit status
	// and the host's own words the error carries.
	for _, msg := range []string{
		"exit 1: crontab: permission denied",
		"exit 127: bash: crontab: command not found",
		"exit 2: crontab: failed",
		"host prod is not connected",
	} {
		orig := errors.New(msg)
		_, none, err := ParseRead("ignored when the read failed", orig)
		if none || err == nil || err.Error() != msg {
			t.Errorf("ParseRead(%q) = none %v err %v, want the error back unchanged", msg, none, err)
		}
		if !strings.Contains(err.Error(), "exit") && strings.HasPrefix(msg, "exit") {
			t.Errorf("ParseRead lost the exit code: %v", err)
		}
	}

	// A successful read whose *content* mentions "no crontab" is still a
	// crontab (a comment, a command), never an empty one.
	body := "# no crontab was here\n0 3 * * * /bin/true\n"
	if c, none, err := ParseRead(body, nil); err != nil || none || len(c.Entries) != 1 {
		t.Errorf("content mentioning no crontab: entries %d none %v err %v", len(c.Entries), none, err)
	}
}

func TestIsNoCrontab(t *testing.T) {
	for _, s := range []string{
		"no crontab for deploy",
		"exit 1: No crontab for root",
		"crontab: no crontab for alice\n",
	} {
		if !IsNoCrontab(s) {
			t.Errorf("IsNoCrontab(%q) = false, want true", s)
		}
	}
	for _, s := range []string{
		"",
		"exit 1: crontab: permission denied",
		"exit 127: command not found",
		"host is not connected",
	} {
		if IsNoCrontab(s) {
			t.Errorf("IsNoCrontab(%q) = true, want false", s)
		}
	}
}

// The written script must never contain the crontab's own text: the whole file
// travels base64 encoded, so no command line can inject a shell construct into
// the remote shell.
func TestWriteCommandIsBase64OnlyAndStatic(t *testing.T) {
	nasty := "0 3 * * * echo pwn; rm -rf / #\n" +
		"* * * * * echo `id` $(id) ${HOME} 'sq' \"dq\" | tee /tmp/x\n"
	cmd := WriteCommand(nasty)
	if !strings.HasPrefix(cmd, "printf %s '") || !strings.HasSuffix(cmd, "' | base64 -d | crontab -") {
		t.Fatalf("WriteCommand = %q", cmd)
	}
	for _, leak := range []string{"rm -rf", "$(", "`", "${", "echo pwn", "'sq'", "\"dq\""} {
		if strings.Contains(cmd, leak) {
			t.Fatalf("the script carries %q verbatim: %q", leak, cmd)
		}
	}
	b64 := strings.TrimSuffix(strings.TrimPrefix(cmd, "printf %s '"), "' | base64 -d | crontab -")
	raw, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		t.Fatalf("the payload is not plain base64: %v (%q)", err, b64)
	}
	if string(raw) != nasty {
		t.Fatalf("decoded payload = %q, want %q", string(raw), nasty)
	}
	if raw := WriteCommand(""); raw != "printf %s '' | base64 -d | crontab -" {
		t.Fatalf("WriteCommand(\"\") = %q", raw)
	}

	// The daemon's shell layer parses every exec: a non-empty policy makes it
	// extract each concrete command. Nothing here is dynamic and nothing hits
	// a rule, and every run is a literal command with literal arguments.
	v, _, _ := shellast.Decide(cmd, &shellast.Policy{Review: []shellast.Rule{{Cmd: "never-matches"}}})
	if v != shellast.VerdictAllow {
		t.Fatalf("shellast verdict on the write script = %v, want allow", v)
	}
	// A rule that matches every run hands the runs back, so their shape can be
	// checked: three static commands (printf, base64, crontab), none dynamic.
	_, _, all := shellast.Decide(cmd, &shellast.Policy{Review: []shellast.Rule{{}}})
	if len(all) != 3 {
		t.Fatalf("shellast saw %d runs in the write script, want 3 (printf, base64, crontab): %+v", len(all), all)
	}
	for _, r := range all {
		if r.Dynamic {
			t.Fatalf("the write script has a dynamic run: %+v", r)
		}
	}
}

func TestParseTimersRealOutput(t *testing.T) {
	// Real `systemctl list-timers --all --no-pager` shape: a header, aligned
	// rows with dates ("Mon 2024-06-03 06:00:00 UTC"), relative times with two
	// units, a "left" suffix, "n/a" rows, a blank line and the footer.
	text := `NEXT                        LEFT          LAST                        PASSED       UNIT                         ACTIVATES
Mon 2024-06-03 06:00:00 UTC 5h 12min      Mon 2024-06-03 00:00:00 UTC 42min ago    logrotate.timer              logrotate.service
Mon 2024-06-03 00:30:00 UTC 12min 10s left Sun 2024-06-02 00:30:00 UTC 5h 30min ago systemd-tmpfiles-clean.timer systemd-tmpfiles-clean.service
n/a                         n/a           n/a                         n/a          fstrim.timer                 fstrim.service

3 timers listed.
Pass --all to see loaded but inactive timers, too.
`
	got := ParseTimers(text)
	if len(got) != 3 {
		t.Fatalf("timers = %d, want 3: %+v", len(got), got)
	}
	want := []Timer{
		{
			Next: "Mon 2024-06-03 06:00:00 UTC", Left: "5h 12min",
			Last: "Mon 2024-06-03 00:00:00 UTC", Passed: "42min ago",
			Unit: "logrotate.timer", Activates: "logrotate.service",
		},
		{
			Next: "Mon 2024-06-03 00:30:00 UTC", Left: "12min 10s left",
			Last: "Sun 2024-06-02 00:30:00 UTC", Passed: "5h 30min ago",
			Unit: "systemd-tmpfiles-clean.timer", Activates: "systemd-tmpfiles-clean.service",
		},
		{
			Next: "n/a", Left: "n/a", Last: "n/a", Passed: "n/a",
			Unit: "fstrim.timer", Activates: "fstrim.service",
		},
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("timer[%d] = %+v\nwant %+v", i, got[i], want[i])
		}
	}

	// Nothing but a header, the zero footer, or blank output: no rows, no
	// panic.
	for _, empty := range []string{
		"",
		"NEXT LEFT LAST PASSED UNIT ACTIVATES\n",
		"0 timers listed.\n",
		"No timers listed.\n",
	} {
		if rows := ParseTimers(empty); len(rows) != 0 {
			t.Errorf("ParseTimers(%q) = %+v, want no rows", empty, rows)
		}
	}

	// Tabs and irregular spacing are fine: the columns are found by shape.
	tabs := "NEXT\tLEFT\tLAST\tPASSED\tUNIT\tACTIVATES\n" +
		"Mon 2024-06-03 06:00:00 UTC\t5h\tMon 2024-06-03 00:00:00 UTC\t42min ago\tfoo.timer\tfoo.service\n"
	if rows := ParseTimers(tabs); len(rows) != 1 || rows[0].Unit != "foo.timer" || rows[0].Left != "5h" {
		t.Fatalf("tabbed output = %+v", rows)
	}
}

func TestValidateUnitAndTimerCommand(t *testing.T) {
	valid := []string{
		"logrotate.timer",
		"systemd-tmpfiles-clean.timer",
		"foo@bar.service",
		"a.b-c_d.service",
		"snapd.snap-repair.service",
		"multi-user.target",
	}
	for _, u := range valid {
		if err := ValidateUnit(u); err != nil {
			t.Errorf("ValidateUnit(%q) = %v, want nil", u, err)
		}
	}
	invalid := []string{
		"",
		"no-dot",
		".hidden",
		"foo;rm -rf /",
		"$(id).service",
		"foo bar.service",
		"foo/bar.service",
		"foo`id`.service",
		"foo.service\nrm -rf /",
		"foo.service;id",
		strings.Repeat("a", 260) + ".timer",
	}
	for _, u := range invalid {
		if err := ValidateUnit(u); err == nil {
			t.Errorf("ValidateUnit(%q) = nil, want an error", u)
		}
	}

	for _, action := range []string{"start", "stop", "enable", "disable"} {
		cmd, err := TimerCommand(action, "logrotate.timer")
		if err != nil {
			t.Fatalf("TimerCommand(%s): %v", action, err)
		}
		want := "systemctl " + action + " 'logrotate.timer'"
		if cmd != want {
			t.Errorf("TimerCommand(%s) = %q, want %q", action, cmd, want)
		}
	}
	// The service a timer activates is started the same way.
	if cmd, err := TimerCommand("start", "logrotate.service"); err != nil || cmd != "systemctl start 'logrotate.service'" {
		t.Errorf("TimerCommand(start, service) = %q, %v", cmd, err)
	}
	// No unquoted unit ever reaches the command line.
	if cmd, err := TimerCommand("start", "foo.timer; rm -rf /"); err == nil || cmd != "" {
		t.Errorf("TimerCommand(injection) = %q, %v, want a refusal", cmd, err)
	}
	if cmd, err := TimerCommand("mask", "logrotate.timer"); err == nil || cmd != "" {
		t.Errorf("TimerCommand(mask) = %q, %v, want a refusal", cmd, err)
	}
	if cmd, err := TimerCommand("start", ""); err == nil || cmd != "" {
		t.Errorf("TimerCommand(empty unit) = %q, %v, want a refusal", cmd, err)
	}
}

func TestShellQuote(t *testing.T) {
	cases := map[string]string{
		"abc":          "'abc'",
		"a b":          "'a b'",
		"it's":         `'it'\''s'`,
		"$(id)":        "'$(id)'",
		"a;rm -rf /":   "'a;rm -rf /'",
		"back`tick`":   "'back`tick`'",
		"tab\tnewline": "'tab\tnewline'",
	}
	for in, want := range cases {
		if got := ShellQuote(in); got != want {
			t.Errorf("ShellQuote(%q) = %q, want %q", in, got, want)
		}
	}
}
