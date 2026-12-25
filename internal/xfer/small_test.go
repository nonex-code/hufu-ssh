package xfer

import (
	"testing"
)

func TestParseOptions(t *testing.T) {
	cases := []struct {
		args []string
		mode conflictMode
		ops  []string
		help bool
		err  bool
	}{
		{[]string{"a.txt", "~/dl/"}, modeAsk, []string{"a.txt", "~/dl/"}, false, false},
		{[]string{"-f", "a.txt", "~/dl/"}, modeForce, []string{"a.txt", "~/dl/"}, false, false},
		{[]string{"-n", "a.txt"}, modeSkip, []string{"a.txt"}, false, false},
		{[]string{"-b", "a.txt"}, modeRename, []string{"a.txt"}, false, false},
		{[]string{"-f", "-n", "a.txt"}, modeSkip, []string{"a.txt"}, false, false}, // last wins
		{[]string{"-n", "-b", "a.txt"}, modeRename, []string{"a.txt"}, false, false},
		{[]string{"-h"}, modeAsk, nil, true, false},
		{[]string{"-h", "a.txt"}, modeAsk, []string{"a.txt"}, true, false},
		// Options are only recognised before the first operand.
		{[]string{"a.txt", "-f"}, modeAsk, []string{"a.txt", "-f"}, false, false},
		// Exact match, never bundled, nothing else.
		{[]string{"-fn"}, modeAsk, nil, false, true},
		{[]string{"--force"}, modeAsk, nil, false, true},
		{[]string{"-x"}, modeAsk, nil, false, true},
		// No prefix matching.
		{[]string{"-F"}, modeAsk, nil, false, true},
	}
	for _, c := range cases {
		o, err := parseOptions(c.args)
		if (err != nil) != c.err {
			t.Errorf("%q: err = %v, want err=%v", c.args, err, c.err)
			continue
		}
		if err != nil {
			continue
		}
		if o.Mode != c.mode || o.Help != c.help {
			t.Errorf("%q: mode=%v help=%v, want %v %v", c.args, o.Mode, o.Help, c.mode, c.help)
		}
		if len(o.Operands) != len(c.ops) {
			t.Errorf("%q: operands = %q, want %q", c.args, o.Operands, c.ops)
			continue
		}
		for i := range c.ops {
			if o.Operands[i] != c.ops[i] {
				t.Errorf("%q: operand %d = %q, want %q", c.args, i, o.Operands[i], c.ops[i])
			}
		}
	}
}

func TestRenameNumber(t *testing.T) {
	cases := []struct {
		name string
		n    int
		want string
	}{
		{"a.txt", 1, "a.1.txt"},
		{"a.txt", 2, "a.2.txt"},
		{"name", 1, "name.1"},
		{".gitignore", 1, ".gitignore.1"},
		{"archive.tar.gz", 1, "archive.tar.1.gz"},
		{"archive.tar.gz", 3, "archive.tar.3.gz"},
	}
	for _, c := range cases {
		if got := renameNumber(c.name, c.n); got != c.want {
			t.Errorf("renameNumber(%q, %d) = %q, want %q", c.name, c.n, got, c.want)
		}
	}
}

func TestUniqueNameSkipsTakenOnes(t *testing.T) {
	taken := map[string]bool{"a.1.txt": true, "a.2.txt": true}
	got := uniqueName("a.txt", func(p string) bool { return taken[p] })
	if got != "a.3.txt" {
		t.Fatalf("uniqueName = %q, want a.3.txt", got)
	}
	if got := uniqueName("b.txt", func(string) bool { return false }); got != "b.1.txt" {
		t.Fatalf("uniqueName on a free name = %q", got)
	}
}

func TestMatch(t *testing.T) {
	cases := []struct {
		pattern, name string
		want          bool
	}{
		{"*.log", "a.log", true},
		{"*.log", "a.txt", false},
		{"*", "anything", true},
		{"a?c", "abc", true},
		{"a?c", "ac", false},
		{"[abc].txt", "b.txt", true},
		{"[abc].txt", "d.txt", false},
		{"[a-z].txt", "q.txt", true},
		{"[!a-z].txt", "q.txt", false},
		{"[^a-z].txt", "7.txt", true},
		{"**", "deep", true}, // ** is a * like any other
		{"*.log", "a.log.bak", false},
		// hidden files are not matched unless the pattern says so
		{"*", ".hidden", false},
		{"*.log", ".a.log", false},
		{".*", ".hidden", true},
		{"[", "[", true}, // an unclosed class is a literal
	}
	for _, c := range cases {
		if got := match(c.pattern, c.name); got != c.want {
			t.Errorf("match(%q, %q) = %v, want %v", c.pattern, c.name, got, c.want)
		}
	}
}

func TestSplitPattern(t *testing.T) {
	dir, base, ok := splitPattern("/var/log/*.log")
	if !ok || dir != "/var/log" || base != "*.log" {
		t.Fatalf("split = %q %q %v", dir, base, ok)
	}
	dir, base, ok = splitPattern("*.log")
	if !ok || dir != "" || base != "*.log" {
		t.Fatalf("bare split = %q %q %v", dir, base, ok)
	}
	// Wildcards in the directory part are refused, and so is a pattern with none.
	if _, _, ok := splitPattern("/var/*/x.log"); ok {
		t.Fatal("a wildcard directory must be refused")
	}
	if _, _, ok := splitPattern("/var/log/a.txt"); ok {
		t.Fatal("a pattern with no wildcards is not a pattern")
	}
}
