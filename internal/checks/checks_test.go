package checks

import (
	"testing"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/facts"
)

func sampleFacts() facts.Facts {
	f := facts.Facts{
		SchemaVersion: facts.SchemaVersion,
		CollectedAt:   time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC),
		OS:            facts.OSFact{ID: "ubuntu", VersionID: "24.04", Kernel: "6.8", Arch: "x86_64"},
		SSHd: facts.SSHdFact{
			Version:      "OpenSSH_9.6p1",
			Effective:    map[string]string{"permitrootlogin": "yes", "passwordauthentication": "yes", "maxauthenticationtries": "6"},
			Files:        []facts.FileFact{{Mode: "644", Owner: "root", Path: "/etc/ssh/sshd_config"}},
			ConfigTestRC: 0,
		},
		Packages: []facts.Package{{Name: "openssh-server", Version: "1:9.6p1"}},
		Users:    facts.UsersFact{EmptyPassword: []string{"guest"}, SudoNopasswd: []string{"%sudo ALL=(ALL) NOPASSWD: ALL"}},
		Audit:    facts.AuditFact{Services: map[string]string{"auditd": "inactive"}},
		Reboot:   facts.RebootFact{Required: false, NeedsRestartingRC: 0},
	}
	yes := true
	f.Audit.NTPSynchronized = &yes
	return f
}

func TestEvaluateOperators(t *testing.T) {
	f := sampleFacts()
	cases := []struct {
		name string
		c    Check
		want Result
	}{
		{"eq pass", Check{ID: "a", Path: "os.id", Op: "eq", Value: "ubuntu"}, Pass},
		{"eq fail", Check{ID: "b", Path: "os.id", Op: "eq", Value: "debian"}, Fail},
		{"eq number", Check{ID: "c", Path: "sshd.config_test_rc", Op: "eq", Value: 0}, Pass},
		{"eq bool", Check{ID: "d", Path: "audit.ntp_synchronized", Op: "eq", Value: true}, Pass},
		{"ne pass", Check{ID: "e", Path: "os.id", Op: "ne", Value: "debian"}, Pass},
		{"ne fail", Check{ID: "f", Path: "os.id", Op: "ne", Value: "ubuntu"}, Fail},
		{"gt pass", Check{ID: "g", Path: "users.sudo_nopasswd.count", Op: "gt", Value: 0}, Pass},
		{"gt fail", Check{ID: "h", Path: "users.sudo_nopasswd.count", Op: "gt", Value: 5}, Fail},
		{"lt fail", Check{ID: "i", Path: "sshd.effective.MaxAuthenticationTries", Op: "lt", Value: 5}, Fail},
		{"lt pass", Check{ID: "j", Path: "sshd.effective.MaxAuthenticationTries", Op: "lt", Value: 10}, Pass},
		{"matches pass", Check{ID: "k", Path: "sshd.version", Op: "matches", Value: "^OpenSSH_[0-9]"}, Pass},
		{"matches fail", Check{ID: "l", Path: "os.id", Op: "matches", Value: "^debian$"}, Fail},
		{"not_matches pass", Check{ID: "m", Path: "os.id", Op: "not_matches", Value: "^debian$"}, Pass},
		{"not_matches fail", Check{ID: "n", Path: "os.id", Op: "not_matches", Value: "^ubuntu"}, Fail},
		{"missing path skips", Check{ID: "o", Path: "sshd.effective.Bogus", Op: "eq", Value: "x"}, Skip},
		{"default op is eq", Check{ID: "p", Path: "os.id", Value: "ubuntu"}, Pass},
		{"unknown op fails", Check{ID: "q", Path: "os.id", Op: "regex", Value: "ubuntu"}, Fail},
		{"filter count", Check{ID: "r", Path: "users.empty_password.count", Op: "eq", Value: 1}, Pass},
		{"indexed filter", Check{ID: "s", Path: "sshd.files[?path=='/etc/ssh/sshd_config'][0].mode", Op: "eq", Value: "644"}, Pass},
	}
	for _, c := range cases {
		got := Evaluate(f, c.c)
		if got.Result != c.want {
			t.Fatalf("%s: result = %s, want %s (evidence %s)", c.name, got.Result, c.want, got.Evidence)
		}
		if got.Evidence == "" {
			t.Fatalf("%s: empty evidence", c.name)
		}
	}
}

func TestEvaluateAllAny(t *testing.T) {
	f := sampleFacts()
	all := Check{ID: "all", All: []Check{
		{ID: "a", Path: "os.id", Op: "eq", Value: "ubuntu"},
		{ID: "b", Path: "sshd.config_test_rc", Op: "eq", Value: 0},
	}}
	if got := Evaluate(f, all); got.Result != Pass {
		t.Fatalf("all = %+v", got)
	}
	allFail := Check{ID: "all", All: []Check{
		{ID: "a", Path: "os.id", Op: "eq", Value: "ubuntu"},
		{ID: "b", Path: "sshd.config_test_rc", Op: "eq", Value: 1},
	}}
	if got := Evaluate(f, allFail); got.Result != Fail || got.Evidence == "" {
		t.Fatalf("all fail = %+v", got)
	}
	any := Check{ID: "any", Any: []Check{
		{ID: "a", Path: "os.id", Op: "eq", Value: "debian"},
		{ID: "b", Path: "sshd.version", Op: "matches", Value: "OpenSSH"},
	}}
	if got := Evaluate(f, any); got.Result != Pass {
		t.Fatalf("any = %+v", got)
	}
	anyFail := Check{ID: "any", Any: []Check{
		{ID: "a", Path: "os.id", Op: "eq", Value: "debian"},
		{ID: "b", Path: "os.id", Op: "eq", Value: "rocky"},
	}}
	if got := Evaluate(f, anyFail); got.Result != Fail {
		t.Fatalf("any fail = %+v", got)
	}
	// A missing path inside all/any is SKIP, not PASS.
	anySkip := Check{ID: "any", Any: []Check{
		{ID: "a", Path: "sshd.effective.Bogus", Op: "eq", Value: "x"},
	}}
	if got := Evaluate(f, anySkip); got.Result != Skip {
		t.Fatalf("any skip = %+v", got)
	}
	allSkip := Check{ID: "all", All: []Check{
		{ID: "a", Path: "os.id", Op: "eq", Value: "ubuntu"},
		{ID: "b", Path: "sshd.effective.Bogus", Op: "eq", Value: "x"},
	}}
	if got := Evaluate(f, allSkip); got.Result != Skip {
		t.Fatalf("all skip = %+v", got)
	}
}

func TestWarnSeverityTurnsFailureIntoWarn(t *testing.T) {
	f := sampleFacts()
	c := Check{ID: "w", Severity: "warn", Path: "sshd.files[?path=='/etc/ssh/sshd_config'][0].mode", Op: "eq", Value: "600"}
	got := Evaluate(f, c)
	if got.Result != Warn {
		t.Fatalf("result = %s", got.Result)
	}
	// A warn-severity check that passes is still PASS.
	c.Value = "644"
	if got := Evaluate(f, c); got.Result != Pass {
		t.Fatalf("pass result = %s", got.Result)
	}
	// A skip stays SKIP whatever the severity.
	c.Path = "missing.path"
	if got := Evaluate(f, c); got.Result != Skip {
		t.Fatalf("skip result = %s", got.Result)
	}
}

func TestCount(t *testing.T) {
	n := Count([]Finding{{Result: Pass}, {Result: Pass}, {Result: Fail}, {Result: Warn}, {Result: Skip}})
	if n.Pass != 2 || n.Fail != 1 || n.Warn != 1 || n.Skip != 1 {
		t.Fatalf("counts = %+v", n)
	}
}
