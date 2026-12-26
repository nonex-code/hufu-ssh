// Package completer is the completion layer for a remote shell: it follows the
// line the user types and the output the remote shell prints — read-only,
// through the hooks internal/termcmd exposes — remembers the commands that ran
// in the user's own history, and offers them back as a candidate bar in the
// terminal: whole commands, the next argument token, and user-defined
// abbreviations. It never runs anything: accepting a suggestion inserts text
// into the line, and Enter is always the shell's.
//
// Nothing here is preset: an empty history offers nothing and every key goes
// through to the shell untouched.
//
// Boundaries: pasting is not this package's business (multi-line paste belongs
// to issue #9, which changed how bytes are encoded and sent); nor is feeding
// the terminal from the AI panel (#10), which writes to the shell itself and
// never comes through the hooks read here.
package completer

import (
	"strings"

	"github.com/nonex-code/hufu-ssh/internal/termcmd"
)

// Record is one command line that ran in a remote shell.
//
// A record is appended when the user's own line reaches the shell, so it is
// the user's history and nothing else: lines typed while a client-side command
// (xup/xdn) was running never get here.
type Record struct {
	// ID is time-ordered-ish, unique per record (see newID).
	ID string `json:"id"`
	// T is when Enter was pressed, in milliseconds since the epoch.
	T int64 `json:"t"`
	// Text is the line as typed, already scrubbed (see Sanitize).
	Text string `json:"text"`
	// K is the aggregation key (see normKey): empty when the line does not
	// aggregate (shell syntax, unfinished quote, a client-side command).
	K string `json:"k,omitempty"`
	// D is how long the command ran before the shell went quiet, in ms.
	D int64 `json:"d,omitempty"`
	// C is the remote working directory when the shell reported it with OSC 7.
	C string `json:"c,omitempty"`
	// S is the session the line was typed in.
	S string `json:"s,omitempty"`
	// H is the host alias the record belongs to. It also names the file the
	// line lives in (history/<sha256(host)[:16]>.jsonl); the alias is kept in
	// the line so the file can be traced back to a host after a rename.
	H string `json:"h,omitempty"`
}

// normKey returns Record.K for one line: the first two words of a plain
// command, with VAR=value assignments and wrapper prefixes (sudo, env, ...)
// dropped. The second word is only kept when it is not an option, so `ls -la`
// keys as "ls" while `vim a.txt` keys as "vim a.txt".
//
// An empty K means "record the line, do not aggregate it": the text is still
// stored and still completes, it just does not count towards TopKeys. That is
// the case for shell syntax (Meta: pipes, redirects, ;), an unfinished quote
// (Incomplete), a line with no word at all, or a client-side command
// (isClient, e.g. xup/xdn).
//
// The rule table (plan §2.6):
//
//	ls -la                  -> ls
//	kubectl get pods -n x   -> kubectl get
//	FOO=1 ls -l             -> ls
//	sudo systemctl restart x-> systemctl restart
//	vim a.txt               -> vim a.txt
//	a | b, a && b, a; b     -> ""   (K empty: recorded, not aggregated)
//	xup a                   -> ""   (isClient)
func normKey(line string, isClient func(string) bool) string {
	ln := termcmd.Parse(line)
	if ln.Incomplete || ln.Meta || len(ln.Words) == 0 {
		return ""
	}
	words := ln.Words
	// VAR=value assignments and wrapper prefixes (sudo, env, nohup, ...) in
	// any order: `sudo -u x env FOO=1 ls` and `FOO=1 sudo ls` both key on the
	// command word.
	for len(words) > 0 && (isEnvAssign(words[0]) || termcmd.WrapperCommand(words[0])) {
		words = words[1:]
	}
	if len(words) == 0 {
		return ""
	}
	if isClient != nil && isClient(words[0]) {
		return ""
	}
	if len(words) == 1 || strings.HasPrefix(words[1], "-") {
		return words[0]
	}
	return words[0] + " " + words[1]
}

// NormKey is normKey for callers outside this package (the window's tests, a
// tool that wants to know what a line would aggregate as): the Record.K a
// line gets, or "" when it does not aggregate. isClient may be nil.
func NormKey(line string, isClient func(string) bool) string { return normKey(line, isClient) }

// isEnvAssign reports whether a word is a shell variable assignment
// (NAME=value) rather than a command.
func isEnvAssign(w string) bool {
	i := strings.IndexByte(w, '=')
	if i <= 0 {
		return false
	}
	for j, r := range w[:i] {
		switch {
		case r == '_', r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z':
		case r >= '0' && r <= '9' && j > 0:
		default:
			return false
		}
	}
	return true
}

// firstWord is the command word of a line: enough to ask whether a line is a
// client-side command.
func firstWord(line string) string {
	ln := termcmd.Parse(line)
	if len(ln.Words) == 0 {
		return ""
	}
	return ln.Words[0]
}

// words is the lexical word list of a line (quoting removed).
func words(line string) []string {
	return termcmd.Parse(line).Words
}
