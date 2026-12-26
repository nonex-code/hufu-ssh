package health

import (
	"fmt"
	"os/exec"
	"reflect"
	"strings"
	"testing"
	"time"
)

// sysUnit is what systemd prints for one unit: `systemctl show -p LoadState`
// and `systemctl is-active`.
type sysUnit struct {
	LoadState   string
	ActiveState string
}

// systemctlStub renders a shell function that answers the two calls the
// collector makes exactly the way systemctl does, including the behaviour
// issue #21 is about: `is-active` prints "inactive" (exit 3) for a unit the
// host does not have, so is-active alone cannot tell "not installed" from
// "not running".
func systemctlStub(units map[string]sysUnit) string {
	var b strings.Builder
	b.WriteString("systemctl() {\n")
	b.WriteString("  if [ \"$1\" = show ]; then\n")
	b.WriteString("    case \"$4\" in\n")
	for name, u := range units {
		fmt.Fprintf(&b, "      '%s') printf 'LoadState=%%s\\n' '%s' ;;\n", name, u.LoadState)
	}
	b.WriteString("      *) printf 'LoadState=not-found\\n' ;;\n")
	b.WriteString("    esac\n    return 0\n  fi\n")
	b.WriteString("  if [ \"$1\" = is-active ]; then\n")
	b.WriteString("    case \"$2\" in\n")
	for name, u := range units {
		fmt.Fprintf(&b, "      '%s') printf '%%s\\n' '%s' ;;\n", name, u.ActiveState)
	}
	b.WriteString("      *) printf 'inactive\\n'; return 3 ;;\n")
	b.WriteString("    esac\n    return 0\n  fi\n")
	b.WriteString("  return 1\n}\n")
	return b.String()
}

// servicesBlock extracts the services block of a collection command, so a
// test runs the exact shell the remote host gets.
func servicesBlock(t *testing.T, cmd string) string {
	t.Helper()
	start := strings.Index(cmd, `printf '## hufu:services\n'`)
	if start < 0 {
		t.Fatal("the collection command has no services block")
	}
	rest := cmd[start:]
	end := strings.Index(rest, `printf '## hufu:netdev\n'`)
	if end < 0 {
		t.Fatal("the services block does not end at the netdev marker")
	}
	return rest[:end]
}

// TestServicesProbeTellsAbsentUnitFromDown runs the collector's services block
// under a POSIX shell against a stub systemctl whose answers are systemd's.
// The recorded host shapes of issue #21:
//
//	openEuler 24.03: sshd=active, ssh.socket absent, ssh unit absent
//	Debian 12:       ssh=active, sshd unit absent
//	Ubuntu 23+:      ssh.socket=active, ssh.service inactive
//	container:       no systemd at all
//
// The probe must report unknown for a unit the host does not have, inactive
// only for a unit that exists and is down; the alerter must stay quiet in
// every healthy case and must fire when the daemon really is down.
func TestServicesProbeTellsAbsentUnitFromDown(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no POSIX sh available to run the collection block against a stub systemctl")
	}
	block := servicesBlock(t, CollectCommand)

	cases := []struct {
		name   string
		units  map[string]sysUnit
		noSysd bool // no systemctl on the host
		want   []string
		alert  string // expected AlertService target, "" = no alert
	}{
		{
			name:  "openEuler sshd active, no ssh unit",
			units: map[string]sysUnit{"sshd": {"loaded", "active"}},
			want:  []string{"sshd=active", "ssh=unknown"},
		},
		{
			name:  "Debian ssh active, no sshd unit",
			units: map[string]sysUnit{"ssh": {"loaded", "active"}},
			want:  []string{"sshd=unknown", "ssh=active"},
		},
		{
			name:  "socket-activated ssh",
			units: map[string]sysUnit{"ssh": {"loaded", "inactive"}, "ssh.socket": {"loaded", "active"}},
			want:  []string{"sshd=unknown", "ssh=inactive", "ssh.socket=active"},
		},
		{
			name:   "container without systemd",
			noSysd: true,
			want:   []string{"sshd=unknown", "ssh=unknown"},
		},
		{
			name:  "host knows neither unit",
			units: map[string]sysUnit{},
			want:  []string{"sshd=unknown", "ssh=unknown"},
		},
		{
			name:  "openEuler sshd really down",
			units: map[string]sysUnit{"sshd": {"loaded", "inactive"}},
			want:  []string{"sshd=inactive", "ssh=unknown"},
			alert: "sshd",
		},
		{
			name:  "both units really down",
			units: map[string]sysUnit{"sshd": {"loaded", "inactive"}, "ssh": {"loaded", "inactive"}},
			want:  []string{"sshd=inactive", "ssh=inactive"},
			alert: "sshd",
		},
		{
			name:  "failed unit",
			units: map[string]sysUnit{"sshd": {"loaded", "failed"}},
			want:  []string{"sshd=failed", "ssh=unknown"},
			alert: "sshd",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := runServicesProbe(t, sh, block, tc.units, tc.noSysd)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("collected %v, want %v", got, tc.want)
			}

			s := Sample{Time: time.Unix(1700000000, 0), MemTotalKB: 1000, Services: parseServices(got)}
			a := NewAlerter(time.Minute, DefaultServices)
			var targets []string
			for _, al := range a.Evaluate(s, StateConnected, "test") {
				if al.Kind == AlertService {
					targets = append(targets, al.Target)
				}
			}
			switch {
			case tc.alert == "" && len(targets) != 0:
				t.Fatalf("false alert for services %v: %v", got, targets)
			case tc.alert != "" && (len(targets) != 1 || targets[0] != tc.alert):
				t.Fatalf("alerts = %v, want one on %q (services %v)", targets, tc.alert, got)
			}
		})
	}
}

// runServicesProbe executes one services block under sh against the stub
// systemctl and returns the name=state lines it printed.
func runServicesProbe(t *testing.T, sh, block string, units map[string]sysUnit, noSysd bool) []string {
	t.Helper()
	cmd := exec.Command(sh, "-c", systemctlStub(units)+block)
	if noSysd {
		// An empty PATH makes systemctl unfindable, like a container without
		// systemd; the block's 2>/dev/null keeps the noise off the output.
		cmd.Env = []string{"PATH=" + t.TempDir()}
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("sh failed: %v\n%s", err, out)
	}
	var got []string
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		got = append(got, line)
	}
	return got
}

// TestServicesProbeUsesConfiguredList covers the custom HealthSettings
// services list: the probe follows the configured names (plus their .socket)
// and says nothing about sshd/ssh the user did not ask for.
func TestServicesProbeUsesConfiguredList(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no POSIX sh available to run the collection block against a stub systemctl")
	}
	block := servicesBlock(t, CollectCommandFor([]string{"nginx", "postgresql"}))

	got := runServicesProbe(t, sh, block, map[string]sysUnit{
		"nginx":      {"loaded", "active"},
		"postgresql": {"loaded", "inactive"},
	}, false)
	want := []string{"nginx=active", "postgresql=inactive"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("collected %v, want %v", got, want)
	}

	s := Sample{Time: time.Unix(1700000000, 0), MemTotalKB: 1000, Services: parseServices(got)}
	a := NewAlerter(time.Minute, []string{"nginx", "postgresql"})
	var targets []string
	for _, al := range a.Evaluate(s, StateConnected, "test") {
		if al.Kind == AlertService {
			targets = append(targets, al.Target)
		}
	}
	if len(targets) != 1 || targets[0] != "postgresql" {
		t.Fatalf("alerts = %v, want one on postgresql only", targets)
	}
}

// TestServiceGroupSemantics pins the judging rule itself: one daemon is one
// condition, an unknown unit is not evidence, and unrelated custom services
// stay independent.
func TestServiceGroupSemantics(t *testing.T) {
	svc := func(pairs ...string) []Service {
		var out []Service
		for _, p := range pairs {
			name, state, _ := strings.Cut(p, "=")
			out = append(out, Service{Name: name, State: state})
		}
		return out
	}
	cases := []struct {
		name     string
		services []string
		sample   []Service
		want     []string // expected AlertService targets, in order
	}{
		{"sshd active, ssh unknown", DefaultServices, svc("sshd=active", "ssh=unknown"), nil},
		{"ssh active, sshd unknown", DefaultServices, svc("sshd=unknown", "ssh=active"), nil},
		{"ssh.socket active, ssh inactive", DefaultServices, svc("sshd=unknown", "ssh=inactive", "ssh.socket=active"), nil},
		{"both unknown", DefaultServices, svc("sshd=unknown", "ssh=unknown"), nil},
		{"no services block at all", DefaultServices, nil, nil},
		{"one alias down, the other running", DefaultServices, svc("sshd=failed", "ssh=active"), nil},
		{"activating is not down yet", DefaultServices, svc("sshd=activating", "ssh=unknown"), nil},
		{"sshd down, ssh unknown", DefaultServices, svc("sshd=inactive", "ssh=unknown"), []string{"sshd"}},
		{"ssh down, sshd unknown", DefaultServices, svc("sshd=unknown", "ssh=inactive"), []string{"ssh"}},
		{"both down is one condition", DefaultServices, svc("sshd=inactive", "ssh=inactive"), []string{"sshd"}},
		{"failed counts as down", DefaultServices, svc("sshd=failed", "ssh=unknown"), []string{"sshd"}},
		// A custom list of unrelated daemons keeps one condition per daemon:
		// a running nginx must not silence a down postgresql.
		{"custom: nginx up, postgresql down", []string{"nginx", "postgresql"}, svc("nginx=active", "postgresql=inactive"), []string{"postgresql"}},
		{"custom: nginx down, postgresql up", []string{"nginx", "postgresql"}, svc("nginx=inactive", "postgresql=active"), []string{"nginx"}},
		{"custom: both down is two conditions", []string{"nginx", "postgresql"}, svc("nginx=inactive", "postgresql=inactive"), []string{"nginx", "postgresql"}},
		{"custom: unknown never alerts", []string{"nginx"}, svc("nginx=unknown"), nil},
		{"custom: socket of the same unit counts", []string{"nginx"}, svc("nginx=inactive", "nginx.socket=active"), nil},
		// The configured list holds only sshd, but ssh is the same daemon.
		{"alias outside the configured list still answers", []string{"sshd"}, svc("sshd=inactive", "ssh=active"), nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := Sample{Time: time.Unix(1700000000, 0), MemTotalKB: 1000, Services: tc.sample}
			a := NewAlerter(time.Minute, tc.services)
			var targets []string
			for _, al := range a.Evaluate(s, StateConnected, "test") {
				if al.Kind == AlertService {
					targets = append(targets, al.Target)
				}
			}
			if !reflect.DeepEqual(targets, tc.want) {
				t.Fatalf("alerts = %v, want %v", targets, tc.want)
			}
		})
	}
}

// TestServiceGroupAlertRecovers checks the recovery path of the grouped
// service check: a real outage fires once and clears when any alias is up.
func TestServiceGroupAlertRecovers(t *testing.T) {
	now := time.Unix(1700000000, 0)
	a := NewAlerter(5*time.Minute, DefaultServices)
	a.Now = func() time.Time { return now }

	down := Sample{Time: now, MemTotalKB: 1000, Services: []Service{
		{Name: "sshd", State: "inactive"}, {Name: "ssh", State: "unknown"},
	}}
	fired := a.Evaluate(down, StateConnected, "test")
	if len(fired) != 1 || fired[0].Kind != AlertService || fired[0].Target != "sshd" || !fired[0].Fresh {
		t.Fatalf("fired = %+v", fired)
	}

	now = now.Add(time.Second)
	up := Sample{Time: now, MemTotalKB: 1000, Services: []Service{
		{Name: "sshd", State: "active"}, {Name: "ssh", State: "unknown"},
	}}
	recovered := a.Evaluate(up, StateConnected, "test")
	if len(recovered) != 1 || !recovered[0].Cleared || recovered[0].Target != "sshd" {
		t.Fatalf("recovered = %+v", recovered)
	}
	if len(a.Active()) != 0 {
		t.Fatalf("active after recovery = %+v", a.Active())
	}
}

// TestParseServicesEmptyStateIsUnknown keeps a `name=` line (systemctl printed
// nothing) as unknown instead of an empty state that no rule recognises.
func TestParseServicesEmptyStateIsUnknown(t *testing.T) {
	got := parseServices([]string{"sshd=", "ssh=inactive"})
	if len(got) != 2 || got[0].State != "unknown" || got[1].State != "inactive" {
		t.Fatalf("services = %+v", got)
	}
}

// TestAlertJudgingChainBoundaries is the same-class sweep around the service
// check: the disk/memory thresholds agree at the boundary, memory without a
// total cannot judge, and the connection check fires only for a really
// disconnected state -- a sample that arrived is evidence the link is up.
func TestAlertJudgingChainBoundaries(t *testing.T) {
	now := time.Unix(1700000000, 0)
	a := NewAlerter(time.Minute, DefaultServices)
	a.Now = func() time.Time { return now }

	edge := Sample{
		Time: now, MemTotalKB: 1000, MemUsedKB: 899, MemPct: 89.9,
		Disks: []Disk{{Mount: "/", TotalKB: 1000, UsedKB: 899, Pct: 89.9}},
	}
	if got := a.Evaluate(edge, StateConnected, "test"); len(got) != 0 {
		t.Fatalf("89.9%% raised %+v", got)
	}
	// No MemTotal means no memory percentage to judge: not an alert at 100.
	if got := a.Evaluate(Sample{Time: now, MemPct: 100}, StateConnected, "test"); len(got) != 0 {
		t.Fatalf("memory without a total raised %+v", got)
	}
	// Exactly 90 is the threshold for the meter (Thresholds.Level) and for the
	// alert alike, so the two never disagree at the boundary.
	th := DefaultThresholds()
	if th.Level(89.9) != LevelWarn || th.Level(90) != LevelCrit {
		t.Fatalf("threshold levels = %s/%s", th.Level(89.9), th.Level(90))
	}
	at := Sample{
		Time: now, MemTotalKB: 1000, MemUsedKB: 900, MemPct: 90,
		Disks: []Disk{{Mount: "/", TotalKB: 1000, UsedKB: 900, Pct: 90}},
	}
	fired := a.Evaluate(at, StateConnected, "test")
	if len(fired) != 2 {
		t.Fatalf("90%% raised %+v, want disk + memory", fired)
	}

	// A sample that arrived never raises AlertConnection, whatever state the
	// snapshot reports beside it.
	quiet := Sample{Time: now, MemTotalKB: 1000, MemPct: 10}
	for _, state := range []string{StateConnected, StateSampling, StateNoSession} {
		for _, al := range a.Evaluate(quiet, state, "test") {
			if al.Kind == AlertConnection {
				t.Fatalf("state %q raised a connection alert: %+v", state, al)
			}
		}
	}
	if got := a.Evaluate(quiet, StateDisconnected, "test"); len(got) != 1 || got[0].Kind != AlertConnection {
		t.Fatalf("a disconnected sample = %+v, want one connection alert", got)
	}
}
