package termcmd

import "strings"

// Line is one logical command line as a POSIX shell would read it: the words
// with quoting removed, plus the facts the interceptor needs to decide whether
// the line is a plain call of a client-side command.
type Line struct {
	// Words are the words with quotes removed and backslashes applied.
	Words []string
	// Raw holds each word exactly as written, quotes and backslashes kept:
	// it is how a quoted command word ('xup') is told apart from a bare one.
	Raw []string
	// Incomplete is an open quote or a trailing backslash: the shell is still
	// reading this line, so there is no command to look at yet.
	Incomplete bool
	// Meta is an unquoted shell operator outside any word: ; | & < > ( ) ` #
	// A line with one is never handled locally.
	Meta bool
	// Dollar is a $ outside single quotes: a variable or a command
	// substitution. Nothing on the client can expand those.
	Dollar bool
	// Brace is a { } or , outside single quotes: brace expansion, which the
	// client cannot do either (the shell would, and it never sees the line).
	Brace bool
}

// Parse reads a line the way the shell tokenizes it: single quotes are
// literal, double quotes keep $ and braces live, a backslash escapes the next
// character, and whitespace separates words. It is deliberately small — the
// interceptor only needs to recognise plain command calls, and anything it
// does not understand lands in Meta or Incomplete, which both mean "let the
// remote shell have the line".
func Parse(line string) Line {
	var out Line
	rs := []rune(line)
	n := len(rs)
	i := 0
	quote := rune(0)

	for i < n {
		for i < n && (rs[i] == ' ' || rs[i] == '\t') {
			i++
		}
		if i >= n {
			break
		}
		start := i
		var word []rune
		quote = 0

		for i < n {
			c := rs[i]
			switch quote {
			case '\'':
				if c == '\'' {
					quote = 0
					i++
					continue
				}
				word = append(word, c)
				i++
				continue
			case '"':
				switch {
				case c == '"':
					quote = 0
					i++
					continue
				case c == '\\' && i+1 < n && strings.ContainsRune("\"\\$`", rs[i+1]):
					word = append(word, rs[i+1])
					i += 2
					continue
				case c == '$':
					out.Dollar = true
				case c == '{' || c == '}' || c == ',':
					out.Brace = true
				}
				word = append(word, c)
				i++
				continue
			}

			switch {
			case c == ' ' || c == '\t':
				goto endWord
			case c == '\\':
				if i+1 >= n || rs[i+1] == '\n' {
					// Backslash-newline (or a lone one at the end): the shell is still reading.
					out.Incomplete = true
					i = n
					goto endWord
				}
				word = append(word, rs[i+1])
				i += 2
				continue
			case c == '\'' || c == '"':
				quote = c
				i++
				continue
			case strings.ContainsRune(";|&<>()`", c):
				out.Meta = true
				i++
				goto endWord
			case c == '#' && len(word) == 0:
				// A comment: the rest belongs to the shell.
				out.Meta = true
				i = n
				goto endWord
			case c == '$':
				out.Dollar = true
			case c == '{' || c == '}' || c == ',':
				out.Brace = true
			}
			word = append(word, c)
			i++
		}

	endWord:
		raw := string(rs[start:i])
		if len(word) > 0 || raw == "''" || raw == `""` {
			out.Words = append(out.Words, string(word))
			out.Raw = append(out.Raw, raw)
		}
	}

	if quote != 0 {
		out.Incomplete = true
	}
	return out
}
