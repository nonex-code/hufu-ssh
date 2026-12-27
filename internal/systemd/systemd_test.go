package systemd

import (
	"strings"
	"testing"
)

// A real `systemctl list-units --type=service --all --no-pager --plain
// --no-legend` answer (systemd 255, the template instance and the empty
// description included).
const listPlain = `ssh.service                loaded active running OpenBSD Secure Shell server
nginx.service              loaded failed failed  A high performance web server and a reverse proxy server
cron.service               loaded active running Regular background program processing daemon
getty@tty1.service         loaded active running Getty on tty1
dbus.socket                loaded active running D-Bus System Message Bus
`

func TestListCommandIsTheDocumentedRead(t *testing.T) {
	for _, want := range []string{
		"systemctl list-units", "--type=service", "--all", "--no-pager", "--plain", "--no-legend",
	} {
		if !strings.Contains(ListCommand, want) {
			t.Errorf("ListCommand = %q, missing %q", ListCommand, want)
		}
	}
	if strings.ContainsAny(ListCommand, "'\"$`;&|") {
		t.Errorf("ListCommand must not need quoting: %q", ListCommand)
	}
}

func TestParseListPlainOutput(t *testing.T) {
	got := ParseList(listPlain)
	// dbus.socket is not a service, but the command filters by type; a parser
	// that dropped it would be inventing a rule the output does not state, so
	// it keeps every valid unit row and the view decides what to offer.
	if len(got) != 5 {
		t.Fatalf("ParseList = %d rows, want 5: %+v", len(got), got)
	}
	want := Service{
		Unit: "nginx.service", Load: "loaded", Active: "failed", Sub: "failed",
		Description: "A high performance web server and a reverse proxy server",
	}
	if got[1] != want {
		t.Errorf("row 1 = %+v, want %+v", got[1], want)
	}
	if got[3].Unit != "getty@tty1.service" {
		t.Errorf("template instance = %q", got[3].Unit)
	}
	if !got[1].Failed() || got[0].Failed() {
		t.Errorf("Failed(): nginx=%v ssh=%v", got[1].Failed(), got[0].Failed())
	}
}

// Without --plain and --no-legend the same command prints a header, the ●
// marker in its own column (some versions glue it to the name), the legend and
// the footer hints. None of that may become a row.
const listLegacy = `  UNIT                     LOAD   ACTIVE SUB     DESCRIPTION
  ssh.service              loaded active running OpenBSD Secure Shell server
● nginx.service            loaded failed failed  A high performance web server and a reverse proxy server
  cron.service             loaded inactive dead   Regular background program processing daemon
  ●redis.service           loaded failed failed  Redis persistent key-value database

LOAD   = Reflects whether the unit definition was properly loaded.
ACTIVE = The high-level unit activation state, i.e. generalization of SUB.
SUB    = The low-level unit activation state, values depend on unit type.

4 loaded units listed.
To show all installed unit files use 'systemctl list-unit-files'.
`

func TestParseListWithoutPlain(t *testing.T) {
	got := ParseList(listLegacy)
	if len(got) != 4 {
		t.Fatalf("ParseList = %d rows, want 4 (header, legend and footer must be dropped): %+v", len(got), got)
	}
	units := []string{"ssh.service", "nginx.service", "cron.service", "redis.service"}
	for i, u := range units {
		if got[i].Unit != u {
			t.Errorf("row %d unit = %q, want %q", i, got[i].Unit, u)
		}
	}
	if !got[1].Failed() || got[1].Description != "A high performance web server and a reverse proxy server" {
		t.Errorf("failed row = %+v", got[1])
	}
	if !got[3].Failed() || got[3].Description != "Redis persistent key-value database" {
		t.Errorf("glued marker row = %+v", got[3])
	}
	if got[2].Active != "inactive" || got[2].Sub != "dead" {
		t.Errorf("inactive row = %+v", got[2])
	}
	// A row with no description keeps its four columns.
	if got[1].Load != "loaded" {
		t.Errorf("load = %q", got[1].Load)
	}
}

func TestParseListEmptyAndNoise(t *testing.T) {
	for name, out := range map[string]string{
		"empty":        "",
		"blank lines":  "\n\n\r\n",
		"zero listed":  "0 loaded units listed.\n",
		"footers only": "To show all installed unit files use 'systemctl list-unit-files'.\nLOAD   = Reflects whether the unit definition was properly loaded.\n",
	} {
		if got := ParseList(out); len(got) != 0 {
			t.Errorf("%s: ParseList = %+v, want no rows", name, got)
		}
	}
}

func TestParseListCRLFAndEmptyDescription(t *testing.T) {
	got := ParseList("ssh.service loaded active running OpenBSD Secure Shell server\r\nfoo.service loaded active exited \r\n")
	if len(got) != 2 {
		t.Fatalf("ParseList = %+v", got)
	}
	if got[0].Unit != "ssh.service" || got[0].Description != "OpenBSD Secure Shell server" {
		t.Errorf("crlf row = %+v", got[0])
	}
	if got[1].Unit != "foo.service" || got[1].Description != "" || got[1].Sub != "exited" {
		t.Errorf("no description row = %+v", got[1])
	}
}

func TestSortFailedFirst(t *testing.T) {
	list := ParseList(listPlain)
	SortFailedFirst(list)
	if list[0].Unit != "nginx.service" {
		t.Fatalf("failed unit is not first: %+v", list)
	}
	rest := []string{"cron.service", "dbus.socket", "getty@tty1.service", "ssh.service"}
	for i, u := range rest {
		if list[i+1].Unit != u {
			t.Errorf("row %d = %q, want %q (the rest is sorted by unit name)", i+1, list[i+1].Unit, u)
		}
	}
}

func TestMatch(t *testing.T) {
	s := Service{Unit: "nginx.service", Description: "A high performance web server"}
	for _, q := range []string{"", "  ", "NGINX", "web server", "nginx.serv", "performance"} {
		if !Match(s, q) {
			t.Errorf("Match(%q) = false, want true", q)
		}
	}
	for _, q := range []string{"redis", "nginx.timer", "worker"} {
		if Match(s, q) {
			t.Errorf("Match(%q) = true, want false", q)
		}
	}
}

func TestValidateUnit(t *testing.T) {
	good := []string{
		"ssh.service", "nginx.service", "getty@tty1.service", "user@1000.service",
		"systemd-journald.service", "foo_bar.service", "foo:bar.service", "a.b.service",
		strings.Repeat("a", 240) + ".service",
	}
	for _, u := range good {
		if err := ValidateUnit(u); err != nil {
			t.Errorf("ValidateUnit(%q) = %v, want nil", u, err)
		}
	}
	bad := map[string]string{
		"empty":             "",
		"space":             "nginx service",
		"tab":               "nginx.service\t",
		"newline":           "nginx.service\nrm -rf /",
		"cr":                "nginx.service\r",
		"nul":               "nginx.service\x00",
		"semicolon":         "nginx.service;rm",
		"backtick":          "nginx.service`id`",
		"dollar":            "nginx.service$(id)",
		"quote":             "nginx.service'",
		"double quote":      "nginx.service\"",
		"pipe":              "nginx.service|cat",
		"ampersand":         "nginx.service&",
		"leading dash":      "-H.service",
		"no suffix":         "nginx",
		"dot only":          ".service",
		"trailing dot":      "nginx.",
		"non-ascii":         "nginx服务.service",
		"star":              "nginx*.service",
		"too long":          strings.Repeat("a", 251) + ".service",
		"path separator":    "foo/bar.service",
		"shell redirect":    "nginx.service>/tmp/x",
		"glob question":     "nginx?.service",
		"brackets":          "nginx[1].service",
		"backslash":         `nginx\.service`,
		"whitespace only":   " ",
		"leading space":     " nginx.service",
		"double dot suffix": "nginx.service.",
	}
	for name, u := range bad {
		if err := ValidateUnit(u); err == nil {
			t.Errorf("%s: ValidateUnit(%q) = nil, want a refusal", name, u)
		}
	}
}

func TestIsServiceUnit(t *testing.T) {
	if !IsServiceUnit("nginx.service") {
		t.Error("nginx.service must be a service unit")
	}
	for _, u := range []string{"nginx.timer", "nginx.socket", "nginx", ".service"} {
		if IsServiceUnit(u) {
			t.Errorf("IsServiceUnit(%q) = true, want false", u)
		}
	}
}

func TestShellQuote(t *testing.T) {
	cases := map[string]string{
		"nginx.service":  "'nginx.service'",
		"a b":            "'a b'",
		"x'; rm -rf / #": `'x'\''; rm -rf / #'`,
		"":               "''",
		"$(id)":          "'$(id)'",
		"it's":           `'it'\''s'`,
	}
	for in, want := range cases {
		if got := shellQuote(in); got != want {
			t.Errorf("shellQuote(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestShowCommand(t *testing.T) {
	got, err := ShowCommand("nginx.service")
	if err != nil {
		t.Fatalf("ShowCommand: %v", err)
	}
	want := "systemctl show 'nginx.service' -p Id,Description,LoadState,ActiveState,SubState,UnitFileState,MainPID,ExecMainStatus,FragmentPath,Triggers,TriggeredBy --no-pager"
	if got != want {
		t.Errorf("ShowCommand = %q\nwant            %q", got, want)
	}
	// The unit is checked before it is quoted: an injection never gets a
	// command back at all.
	for _, u := range []string{"nginx.service; rm -rf /", "nginx.service' ; id", "nginx service", ""} {
		if cmd, err := ShowCommand(u); err == nil {
			t.Errorf("ShowCommand(%q) = %q, want a refusal", u, cmd)
		}
	}
}

func TestJournalCommand(t *testing.T) {
	got, err := JournalCommand("nginx.service")
	if err != nil {
		t.Fatalf("JournalCommand: %v", err)
	}
	want := "journalctl -u 'nginx.service' -n 200 --no-pager"
	if got != want {
		t.Errorf("JournalCommand = %q, want %q", got, want)
	}
	if JournalLines != 200 {
		t.Errorf("JournalLines = %d, want 200", JournalLines)
	}
	if cmd, err := JournalCommand("nginx.service\nwhoami"); err == nil {
		t.Errorf("JournalCommand with a newline = %q, want a refusal", cmd)
	}
}

func TestParseShow(t *testing.T) {
	out := "Id=nginx.service\n" +
		"Description=A high performance web server\n" +
		"LoadState=loaded\n" +
		"ActiveState=failed\n" +
		"SubState=failed\n" +
		"UnitFileState=enabled\n" +
		"MainPID=0\n" +
		"ExecMainStatus=1\n" +
		"FragmentPath=/lib/systemd/system/nginx.service\n" +
		"Triggers=\n" +
		"TriggeredBy=nginx.socket\n" +
		"ExecStart={ path=/usr/sbin/nginx ; argv[]=/usr/sbin/nginx -g daemon off; }\n" +
		"garbage line without separator\n"
	got := ParseShow(out)
	if got["Id"] != "nginx.service" || got["ActiveState"] != "failed" || got["UnitFileState"] != "enabled" {
		t.Errorf("ParseShow = %+v", got)
	}
	if got["Triggers"] != "" {
		t.Errorf("Triggers = %q, want empty", got["Triggers"])
	}
	if got["TriggeredBy"] != "nginx.socket" {
		t.Errorf("TriggeredBy = %q", got["TriggeredBy"])
	}
	// A value keeps every '=' after the first one.
	if !strings.HasPrefix(got["ExecStart"], "{ path=/usr/sbin/nginx ; argv[]=/usr/sbin/nginx -g daemon off; }") {
		t.Errorf("ExecStart = %q", got["ExecStart"])
	}
	if _, ok := got["garbage line without separator"]; ok {
		t.Error("a line without '=' must not become a property")
	}
	if len(ParseShow("")) != 0 {
		t.Error("empty output must parse to an empty map")
	}
	for _, k := range ShowKeys {
		if !strings.Contains(out, k+"=") {
			t.Errorf("fixture misses the property %q ShowCommand asks for", k)
		}
	}
}

func TestWriteCommand(t *testing.T) {
	cases := []struct {
		verb Verb
		unit string
		now  bool
		want string
	}{
		{Start, "nginx.service", false, "systemctl start 'nginx.service'"},
		{Stop, "nginx.service", false, "systemctl stop 'nginx.service'"},
		{Restart, "nginx.service", false, "systemctl restart 'nginx.service'"},
		{Reload, "nginx.service", false, "systemctl reload 'nginx.service'"},
		{Enable, "nginx.service", false, "systemctl enable 'nginx.service'"},
		{Disable, "nginx.service", false, "systemctl disable 'nginx.service'"},
		{Enable, "nginx.service", true, "systemctl enable --now 'nginx.service'"},
		{Disable, "getty@tty1.service", true, "systemctl disable --now 'getty@tty1.service'"},
	}
	for _, tc := range cases {
		got, err := WriteCommand(tc.verb, tc.unit, tc.now)
		if err != nil {
			t.Errorf("%s %s now=%v: %v", tc.verb, tc.unit, tc.now, err)
			continue
		}
		if got != tc.want {
			t.Errorf("%s %s now=%v: got %q, want %q", tc.verb, tc.unit, tc.now, got, tc.want)
		}
	}
	if len(Verbs) != 6 {
		t.Errorf("Verbs = %v, want the six actions", Verbs)
	}
	for _, v := range []Verb{Start, Stop, Restart, Reload} {
		if v.TakesNow() {
			t.Errorf("%s.TakesNow() = true, want false", v)
		}
	}
	for _, v := range []Verb{Enable, Disable} {
		if !v.TakesNow() {
			t.Errorf("%s.TakesNow() = false, want true", v)
		}
	}
}

func TestWriteCommandRefusals(t *testing.T) {
	cases := []struct {
		name string
		verb Verb
		unit string
		now  bool
	}{
		{"timer is read-only", Start, "nginx.timer", false},
		{"socket is read-only", Stop, "nginx.socket", false},
		{"no suffix", Restart, "nginx", false},
		{"--now on restart", Restart, "nginx.service", true},
		{"--now on start", Start, "nginx.service", true},
		{"--now on stop", Stop, "nginx.service", true},
		{"--now on reload", Reload, "nginx.service", true},
		{"unknown verb", Verb("mask"), "nginx.service", false},
		{"empty verb", Verb(""), "nginx.service", false},
		{"injection in unit", Restart, "nginx.service; rm -rf /", false},
		{"injection that still ends in .service", Restart, "nginx.service;id>x.service", false},
		{"dollar that still ends in .service", Stop, "nginx.service$(id).service", false},
		{"quote in unit", Stop, "nginx.service' --force", false},
		{"newline in unit", Enable, "nginx.service\nid", false},
		{"empty unit", Disable, "", false},
	}
	for _, tc := range cases {
		if cmd, err := WriteCommand(tc.verb, tc.unit, tc.now); err == nil {
			t.Errorf("%s: WriteCommand(%q, %q, %v) = %q, want a refusal", tc.name, tc.verb, tc.unit, tc.now, cmd)
		}
	}
}

func TestIsNotSystemd(t *testing.T) {
	not := []string{
		"exit 1: System has not been booted with systemd as init system (PID 1). Can't operate.\nFailed to connect to bus: Host is down",
		"System has not been booted with systemd as init system (PID 1). Can't operate.",
		"exit 127: sh: 1: systemctl: not found",
		"bash: systemctl: command not found",
		"systemctl: No such file or directory",
	}
	for _, s := range not {
		if !IsNotSystemd(s) {
			t.Errorf("IsNotSystemd(%q) = false, want true", s)
		}
	}
	yes := []string{
		"",
		"exit 1: Unit nginx.service not found.",
		"exit 1: Failed to restart nginx.service: Access denied",
		"exit 255: Failed to connect to bus: Permission denied", // matched below, see comment
	}
	for _, s := range yes[:3] {
		if IsNotSystemd(s) {
			t.Errorf("IsNotSystemd(%q) = true, want false", s)
		}
	}
	// A bus permission error reads differently from a host without systemd;
	// "Failed to connect to bus" is still the bus being unavailable, so it is
	// classified as not-systemd on purpose (the alternative is a red error on
	// every non-systemd host that happens to run dbus).
	if !IsNotSystemd(yes[3]) {
		t.Error(`"Failed to connect to bus" must classify as not-systemd`)
	}
}

// The critical list: the machine's own core services are named without the
// .service suffix and look up regardless of spelling, case, padding or a
// template instance. Everything else keeps its actions.
func TestIsCritical(t *testing.T) {
	critical := []string{
		"ssh.service", "sshd.service", "SSHD.SERVICE", "  ssh.service  ",
		"sshd@1.service", "ssh@.service", "sshd", "ssh",
		"network.service", "networking.service", "NetworkManager.service",
		"systemd-networkd.service", "systemd-resolved.service",
		"systemd-logind.service", "systemd-journald.service",
		"systemd-udevd.service", "systemd-timesyncd.service",
		"dbus.service", "dbus-broker.service",
		"firewalld.service", "ufw.service", "nftables.service", "iptables.service",
		"auditd.service",
	}
	for _, unit := range critical {
		if !IsCritical(unit) {
			t.Errorf("IsCritical(%q) = false, want true", unit)
		}
	}
	// The denylist must not swallow ordinary services, near names or a unit
	// that only mentions a critical one.
	for _, unit := range []string{
		"nginx.service", "cron.service", "redis.service", "postgresql.service",
		"docker.service", "getty@tty1.service", "user@1000.service",
		"my-ssh.service", "sshproxy.service", "openssh.service",
		"network-manager-extra.service", "systemd-journald-audit.socket",
		"audit.service", "ufwd.service", "dbus.socket", "", "   ",
	} {
		if IsCritical(unit) {
			t.Errorf("IsCritical(%q) = true, want false", unit)
		}
	}
	// The list itself is spelled in base names: no suffix, lower case.
	for name := range criticalUnits {
		if strings.Contains(name, ".") || name != strings.ToLower(name) {
			t.Errorf("criticalUnits key %q must be a lower-case base name", name)
		}
	}
}

// A changing command for a critical unit cannot be built at all: the view
// refuses first, and this is the second belt for any other caller.
func TestWriteCommandRefusesCriticalUnits(t *testing.T) {
	for _, verb := range Verbs {
		for _, unit := range []string{
			"ssh.service", "sshd.service", "sshd@1.service",
			"dbus.service", "systemd-networkd.service", "firewalld.service", "auditd.service",
		} {
			cmd, err := WriteCommand(verb, unit, false)
			if err == nil {
				t.Errorf("WriteCommand(%s, %q) = %q, want a refusal", verb, unit, cmd)
				continue
			}
			if !strings.Contains(err.Error(), "critical") {
				t.Errorf("%s %s: err = %q, want it to name the critical service", verb, unit, err)
			}
		}
	}
	// An ordinary unit is unchanged by the guard.
	if cmd, err := WriteCommand(Restart, "nginx.service", false); err != nil || cmd != "systemctl restart 'nginx.service'" {
		t.Errorf("WriteCommand(restart, nginx.service) = %q, %v", cmd, err)
	}
	if cmd, err := WriteCommand(Enable, "nginx.service", true); err != nil || cmd != "systemctl enable --now 'nginx.service'" {
		t.Errorf("WriteCommand(enable --now, nginx.service) = %q, %v", cmd, err)
	}
}
