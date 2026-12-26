package completer

import "testing"

// TestAbbrExpandTriggersOnSpace is acceptance §6 #6's rule table.
func TestAbbrExpandTriggersOnSpace(t *testing.T) {
	abbrs := []Abbr{{K: "kl", V: "kubectl logs"}, {K: "co", V: "checkout"}}
	cases := []struct {
		line    string
		wantKey string
		wantVal string
	}{
		{"kl ", "kl", "kubectl logs"},
		{"git co ", "co", "checkout"},
		{"kl", "", ""},         // no space yet: not a token boundary
		{"klg ", "", ""},       // a different word
		{" ", "", ""},          // empty
		{"kubectl kl", "", ""}, // no boundary yet
		{"kl  ", "", ""},       // the token before the last space is empty
	}
	for _, tt := range cases {
		key, val, ok := abbrExpand(tt.line, abbrs)
		if ok != (tt.wantKey != "") || key != tt.wantKey || val != tt.wantVal {
			t.Errorf("abbrExpand(%q) = (%q, %q, %v), want (%q, %q, %v)",
				tt.line, key, val, ok, tt.wantKey, tt.wantVal, tt.wantKey != "")
		}
	}
}

// TestAbbrExpandNeedsATable: zero preset means no abbreviations, so nothing
// expands.
func TestAbbrExpandNeedsATable(t *testing.T) {
	if _, _, ok := abbrExpand("kl ", nil); ok {
		t.Fatal("an empty abbreviation table expanded a key")
	}
}

// TestAbbrBytes backs over the key and the space that triggered it, then
// writes the expansion and a space for the next token.
func TestAbbrBytes(t *testing.T) {
	if got := abbrBytes("kl", "kubectl logs"); got != "\x7f\x7f\x7fkubectl logs " {
		t.Fatalf("abbrBytes = %q", got)
	}
	if got := abbrBytes("kl", "kubectl logs "); got != "\x7f\x7f\x7fkubectl logs " {
		t.Fatalf("abbrBytes added a second space: %q", got)
	}
	// A key with a multibyte rune is deleted one character at a time, which is
	// what the shell's line editor does with ^?.
	if got := abbrBytes("日志", "tail -f /var/log/x"); got != "\x7f\x7f\x7ftail -f /var/log/x " {
		t.Fatalf("abbrBytes for a wide key = %q", got)
	}
}
