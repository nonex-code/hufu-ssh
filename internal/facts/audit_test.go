package facts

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
// collector makes the way systemctl does, including the behaviour issue #28
// is about: `is-active` prints "inactive" (exit 3) for a unit the host does
// not have, so is-active alone cannot tell "not installed" from "not running".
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

// auditProbe extracts the audit line of CollectCommand, so the test runs the
// exact shell the remote host gets.
func auditProbe(t *testing.T) string {
	t.Helper()
	start := strings.Index(CollectCommand, `printf '## hufu-facts:audit\n'`)
	if start < 0 {
		t.Fatal("CollectCommand has no audit block")
	}
	rest := CollectCommand[start:]
	end := strings.Index(rest, "\n")
	if end < 0 {
		t.Fatal("the audit block is not a single line")
	}
	return rest[:end]
}

// auditServiceLines keeps only the service name=state lines, so a real
// timedatectl on the test machine cannot make the result depend on the host.
func auditServiceLines(out string) []string {
	var got []string
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		name, _, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		switch name {
		case "auditd", "rsyslog", "systemd-journald":
			got = append(got, line)
		}
	}
	return got
}

// TestAuditProbeTellsAbsentUnitFromDown runs the collector's audit line under
// a POSIX shell against a stub systemctl whose answers are systemd's: an
// audit service the host does not have reports unknown (and a check on it
// skips), while a unit that exists and is stopped still reports inactive.
func TestAuditProbeTellsAbsentUnitFromDown(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no POSIX sh available to run the collection block against a stub systemctl")
	}
	probe := auditProbe(t)

	cases := []struct {
		name   string
		units  map[string]sysUnit
		noSysd bool
		want   []string
	}{
		{
			name:  "systemd host without rsyslog",
			units: map[string]sysUnit{"auditd": {"loaded", "active"}, "systemd-journald": {"loaded", "active"}},
			want:  []string{"auditd=active", "rsyslog=unknown", "systemd-journald=active"},
		},
		{
			name:  "openEuler without auditd",
			units: map[string]sysUnit{"rsyslog": {"loaded", "active"}, "systemd-journald": {"loaded", "active"}},
			want:  []string{"auditd=unknown", "rsyslog=active", "systemd-journald=active"},
		},
		{
			name:   "container without systemd",
			noSysd: true,
			want:   []string{"auditd=unknown", "rsyslog=unknown", "systemd-journald=unknown"},
		},
		{
			name:  "host knows none of them",
			units: map[string]sysUnit{},
			want:  []string{"auditd=unknown", "rsyslog=unknown", "systemd-journald=unknown"},
		},
		{
			name:  "auditd installed and stopped",
			units: map[string]sysUnit{"auditd": {"loaded", "inactive"}, "systemd-journald": {"loaded", "active"}},
			want:  []string{"auditd=inactive", "rsyslog=unknown", "systemd-journald=active"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// timedatectl is the last command on that line and is not on the
			// test machine: a trailing true keeps the stub's exit code out of
			// the way (the real script goes on to the next block anyway).
			cmd := exec.Command(sh, "-c", systemctlStub(tc.units)+probe+"\ntrue\n")
			if tc.noSysd {
				// An empty PATH makes systemctl unfindable, like a container
				// without systemd; the probe's 2>/dev/null keeps it quiet.
				cmd.Env = []string{"PATH=" + t.TempDir()}
			}
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("sh failed: %v\n%s", err, out)
			}
			got := auditServiceLines(string(out))
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("collected %v, want %v", got, tc.want)
			}

			f := Parse("## hufu-facts:audit\n"+strings.Join(got, "\n")+"\n## hufu-facts:end\n", time.Now())
			for _, line := range got {
				name, state, _ := strings.Cut(line, "=")
				if state == "unknown" {
					if v, ok := Resolve(f, "audit.services."+name); ok {
						t.Fatalf("%s=unknown resolved to %v: a check on it could only FAIL", name, v)
					}
					continue
				}
				v, ok := Resolve(f, "audit.services."+name)
				if !ok || v != state {
					t.Fatalf("audit.services.%s = %v (ok=%v), want %q", name, v, ok, state)
				}
			}
		})
	}
}

// TestParseAuditSilentNoteOnlyWithoutAnyAnswer pins the two Unsupported notes:
// a host where nothing answered says "no systemd"; a systemd host that merely
// lacks one unit names that unit instead of blaming systemd.
func TestParseAuditSilentNoteOnlyWithoutAnyAnswer(t *testing.T) {
	none := Parse("## hufu-facts:audit\nauditd=\nrsyslog=\nsystemd-journald=\n## hufu-facts:end\n", time.Now())
	joined := strings.Join(none.Unsupported, "\n")
	if !strings.Contains(joined, "audit: systemctl did not report a service state") {
		t.Fatalf("no-systemd note missing: %q", joined)
	}

	partial := Parse("## hufu-facts:audit\nauditd=active\nrsyslog=unknown\nsystemd-journald=active\n## hufu-facts:end\n", time.Now())
	joined = strings.Join(partial.Unsupported, "\n")
	if strings.Contains(joined, "did not report a service state") {
		t.Fatalf("a host without rsyslog was blamed on systemd: %q", joined)
	}
	if !strings.Contains(joined, "audit: no state for rsyslog") {
		t.Fatalf("the missing unit is not named: %q", joined)
	}
	if partial.Audit.Services["auditd"] != "active" || partial.Audit.Services["systemd-journald"] != "active" {
		t.Fatalf("audit.services = %+v", partial.Audit.Services)
	}
	if _, ok := Resolve(partial, "audit.services.rsyslog"); ok {
		t.Fatal("rsyslog=unknown must not resolve")
	}

	// A state the host really reported is kept, whatever it is.
	down := Parse("## hufu-facts:audit\nauditd=inactive\nrsyslog=unknown\n## hufu-facts:end\n", time.Now())
	if v, ok := Resolve(down, "audit.services.auditd"); !ok || v != "inactive" {
		t.Fatalf("audit.services.auditd = %v ok=%v, want inactive", v, ok)
	}
}
