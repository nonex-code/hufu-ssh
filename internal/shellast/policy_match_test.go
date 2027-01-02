package shellast

import "testing"

// TestRuleMatchForms pins the three field forms a Rule understands:
// "=" exact, "*" whole-value glob, and the historical fuzzy match otherwise.
func TestRuleMatchForms(t *testing.T) {
	tests := []struct {
		name string
		rule Rule
		cmd  string
		want bool
	}{
		// "=" exact match.
		{"exact cmd matches", Rule{Cmd: "=rm"}, "rm -i x", true},
		{"exact cmd rejects prefix", Rule{Cmd: "=rm"}, "rmdir x", false},
		{"exact arg matches", Rule{Cmd: "rm", Arg: "=-rf"}, "rm -rf /", true},
		{"exact arg rejects longer arg", Rule{Cmd: "rm", Arg: "=-rf"}, "rm -rfx /", false},
		{"exact path root matches", Rule{Cmd: "rm", Arg: "-rf", Path: "=/"}, "rm -rf /", true},
		{"exact path root rejects subdir", Rule{Cmd: "rm", Arg: "-rf", Path: "=/"}, "rm -rf /tmp", false},
		{"exact path root ignores no-preserve-root", Rule{Cmd: "rm", Arg: "-rf", Path: "=/"}, "rm -rf / --no-preserve-root", true},

		// "*" glob must match the whole value.
		{"glob cmd matches", Rule{Cmd: "mkfs*"}, "mkfs.ext4 /dev/sda1", true},
		{"glob cmd matches bare", Rule{Cmd: "mkfs*"}, "mkfs /dev/sda1", true},
		{"glob cmd rejects other", Rule{Cmd: "mkfs*"}, "fsck /dev/sda1", false},
		{"glob arg matches", Rule{Cmd: "chmod", Arg: "*777*"}, "chmod -R 777 /srv", true},
		{"glob arg rejects miss", Rule{Cmd: "chmod", Arg: "*777*"}, "chmod 755 /srv", false},
		{"glob arg sql", Rule{Arg: "DROP TABLE *"}, "mysql -e 'DROP TABLE users'", true},
		{"glob path matches", Rule{Cmd: "rm", Path: "/tmp/*"}, "rm /tmp/scratch", true},
		{"glob path rejects outside", Rule{Cmd: "rm", Path: "/tmp/*"}, "rm /var/tmp/scratch", false},

		// Historical fuzzy semantics stay unchanged.
		{"fuzzy arg substring", Rule{Cmd: "rm", Arg: "rf"}, "rm -rf /", true},
		{"fuzzy path prefix", Rule{Path: "/etc"}, "cat /etc/passwd", true},
		{"fuzzy cmd exact", Rule{Cmd: "rm"}, "rmdir x", false},
		{"fuzzy path prefix rejects other", Rule{Path: "/etc"}, "cat /var/etc/passwd", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			runs, ok := extractRunsWithDepth(tt.cmd, 0)
			if !ok {
				t.Fatalf("extract %q failed", tt.cmd)
			}
			got := false
			for i := range runs {
				if tt.rule.match(runs[i]) {
					got = true
					break
				}
			}
			if got != tt.want {
				t.Errorf("rule %+v against %q = %v, want %v", tt.rule, tt.cmd, got, tt.want)
			}
		})
	}
}

// TestDecideGlobAndExactRules exercises the new forms end to end through
// Decide, including the built-in catalogue's shapes.
func TestDecideGlobAndExactRules(t *testing.T) {
	p := &Policy{
		Block: []Rule{
			{Cmd: "mkfs*"},
			{Cmd: "dd", Arg: "of=/dev/"},
			{Cmd: "wipefs"},
			{Cmd: "rm", Arg: "-rf", Path: "=/"},
		},
	}
	tests := []struct {
		cmd  string
		want Verdict
	}{
		{"mkfs.ext4 /dev/sda1", VerdictBlock},
		{"mkfs /dev/sda1", VerdictBlock},
		{"dd if=/dev/zero of=/dev/sda bs=1M", VerdictBlock},
		{"dd if=/dev/sda of=/tmp/backup.img", VerdictAllow},
		{"wipefs -a /dev/sda", VerdictBlock},
		{"rm -rf /", VerdictBlock},
		{"rm -rf / --no-preserve-root", VerdictBlock},
		{"rm -rf /tmp/scratch", VerdictAllow},
		{"rm -rf /etc", VerdictAllow},
		{"rm -f /", VerdictAllow},
		{"echo hi", VerdictAllow},
	}
	for _, tt := range tests {
		if got, _, _ := Decide(tt.cmd, p); got != tt.want {
			t.Errorf("%q: got %s, want %s", tt.cmd, got, tt.want)
		}
	}
}
