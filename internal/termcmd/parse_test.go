package termcmd

import (
	"reflect"
	"testing"
)

func TestParseWordsAndQuoting(t *testing.T) {
	cases := []struct {
		line  string
		words []string
		raw   []string
	}{
		{"xup a.txt", []string{"xup", "a.txt"}, []string{"xup", "a.txt"}},
		{"xup -f ./src /opt/app/", []string{"xup", "-f", "./src", "/opt/app/"}, []string{"xup", "-f", "./src", "/opt/app/"}},
		{`xup 'a b.txt'`, []string{"xup", "a b.txt"}, []string{"xup", "'a b.txt'"}},
		{`xup "a b.txt"`, []string{"xup", "a b.txt"}, []string{"xup", `"a b.txt"`}},
		{`xup a\ b.txt`, []string{"xup", "a b.txt"}, []string{"xup", `a\ b.txt`}},
		{`xup ''`, []string{"xup", ""}, []string{"xup", "''"}},
		{`'xup' a.txt`, []string{"xup", "a.txt"}, []string{"'xup'", "a.txt"}},
		{"  xup   a.txt  ", []string{"xup", "a.txt"}, []string{"xup", "a.txt"}},
		{"xup a.txt b.log", []string{"xup", "a.txt", "b.log"}, []string{"xup", "a.txt", "b.log"}},
		{`xdn '*.log' ~/dl/`, []string{"xdn", "*.log", "~/dl/"}, []string{"xdn", "'*.log'", "~/dl/"}},
	}
	for _, c := range cases {
		got := Parse(c.line)
		if got.Incomplete || got.Meta {
			t.Errorf("%q: unexpected Incomplete/Meta: %+v", c.line, got)
		}
		if !reflect.DeepEqual(got.Words, c.words) {
			t.Errorf("%q: words = %q, want %q", c.line, got.Words, c.words)
		}
		if !reflect.DeepEqual(got.Raw, c.raw) {
			t.Errorf("%q: raw = %q, want %q", c.line, got.Raw, c.raw)
		}
	}
}

func TestParseShellSyntaxAndExpansion(t *testing.T) {
	cases := []struct {
		line string
		meta bool
		// dollar and brace are set outside single quotes only
		dollar bool
		brace  bool
	}{
		{"xup a; ls", true, false, false},
		{"xup a && ls", true, false, false},
		{"xup a || ls", true, false, false},
		{"xup a | grep", true, false, false},
		{"xup a > f", true, false, false},
		{"xup a >> f", true, false, false},
		{"xup a < f", true, false, false},
		{"xup a &", true, false, false},
		{"xup $(ls)", true, true, false},
		{"xup `ls`", true, false, false},
		{"xup a # comment", true, false, false},
		{"(xup a)", true, false, false},

		{"xup $HOME/a.txt", false, true, false},
		{"xup \"$HOME/a.txt\"", false, true, false},
		{"xup '$HOME/a.txt'", false, false, false}, // single quotes make it literal
		{"xup {a,b}", false, false, true},
		{"xup \"{a,b}\"", false, false, true},
		{"xup '{a,b}'", false, false, false},
	}
	for _, c := range cases {
		got := Parse(c.line)
		if got.Meta != c.meta || got.Dollar != c.dollar || got.Brace != c.brace {
			t.Errorf("%q: meta=%v dollar=%v brace=%v, want %v %v %v",
				c.line, got.Meta, got.Dollar, got.Brace, c.meta, c.dollar, c.brace)
		}
	}
}

func TestParseIncomplete(t *testing.T) {
	for _, line := range []string{
		"xup 'a.txt",
		`xup "a.txt`,
		`xup a.txt \`,
	} {
		if got := Parse(line); !got.Incomplete {
			t.Errorf("%q: should be incomplete: %+v", line, got)
		}
	}
	for _, line := range []string{"", "   ", "xup a.txt"} {
		if got := Parse(line); got.Incomplete {
			t.Errorf("%q: should be complete: %+v", line, got)
		}
	}
}
