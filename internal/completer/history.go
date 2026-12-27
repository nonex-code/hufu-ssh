package completer

import (
	"strings"
	"unicode/utf8"
)

// The remote shell keeps its own history on its own side, and that file is
// the user's real command record: ~/.bash_history for bash, ~/.zsh_history
// for zsh (and $HISTFILE when it points elsewhere). Two shapes cover almost
// every shell:
//
//   - bash, and zsh without EXTENDED_HISTORY: one command per line. A line
//     that ends in a backslash continues on the next line; newer bash also
//     stores a multi-line command with the newlines in it, which reads as
//     separate lines.
//   - zsh with EXTENDED_HISTORY: every entry starts with
//     ": <started>:<elapsed>;<command>", and a multi-line entry ends every
//     line but the last with a backslash.
//
// A multi-line entry is never returned: accepting a candidate types text into
// the shell's line, and a newline in it would run the command instead of
// completing it. Backslash-joined entries are recognised and dropped whole
// rather than offered as their two halves.

// maxShellHistoryLines bounds how many entries one host's shell history adds
// to the suggestions.
const maxShellHistoryLines = 2000

// ParseHistory reads one shell history file into command lines, oldest
// first. What it cannot read with certainty — a multi-line entry, an entry
// carrying a control character, bytes that are not UTF-8 — is left out
// rather than guessed at.
func ParseHistory(data []byte) []string {
	if len(data) == 0 {
		return nil
	}
	s := strings.ReplaceAll(string(data), "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	raw := strings.Split(s, "\n")
	out := make([]string, 0, len(raw))
	for i := 0; i < len(raw); i++ {
		line := raw[i]
		if strings.TrimSpace(line) == "" {
			continue
		}
		if cmd, ok := zshEntry(line); ok {
			line = cmd
		}
		// A trailing backslash continues the entry on the next line; the
		// joined entry carries a newline, so the check below drops it whole
		// (a command offered with a newline in it would run on Enter). A
		// continuation at the end of the file is dropped the same way.
		for endsWithContinuation(line) && i+1 < len(raw) {
			i++
			line = line[:len(line)-1] + "\n" + raw[i]
		}
		if endsWithContinuation(line) {
			continue
		}
		line = strings.TrimSpace(line)
		if line == "" || bashTimestamp(line) || hasControlRune(line) || !utf8.ValidString(line) {
			continue
		}
		out = append(out, line)
	}
	if len(out) > maxShellHistoryLines {
		out = out[len(out)-maxShellHistoryLines:]
	}
	return out
}

// bashTimestamp reports whether line is a `#<epoch>` stamp: bash writes one
// between commands once the user sets HISTTIMEFORMAT. It is not a command.
func bashTimestamp(line string) bool {
	return len(line) > 1 && line[0] == '#' && allDigits(line[1:])
}

// zshEntry strips the EXTENDED_HISTORY prefix (": <started>:<elapsed>;") off
// one line; ok is false when the line carries no such prefix.
func zshEntry(line string) (string, bool) {
	if !strings.HasPrefix(line, ": ") {
		return "", false
	}
	rest := line[2:]
	colon := strings.IndexByte(rest, ':')
	if colon <= 0 {
		return "", false
	}
	semi := strings.IndexByte(rest[colon+1:], ';')
	if semi < 0 {
		return "", false
	}
	started := rest[:colon]
	elapsed := rest[colon+1 : colon+1+semi]
	if !allDigits(started) || !allDigits(elapsed) {
		return "", false
	}
	return rest[colon+1+semi+1:], true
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

// endsWithContinuation reports whether line ends in an odd number of
// backslashes, the shell history's continuation marker (a doubled backslash
// is a literal one).
func endsWithContinuation(line string) bool {
	n := 0
	for i := len(line) - 1; i >= 0 && line[i] == '\\'; i-- {
		n++
	}
	return n%2 == 1
}

// hasControlRune reports whether line carries a byte a terminal would act on
// instead of showing: everything below a space and the delete key.
func hasControlRune(line string) bool {
	for i := 0; i < len(line); i++ {
		if line[i] < 0x20 || line[i] == 0x7f {
			return true
		}
	}
	return false
}
