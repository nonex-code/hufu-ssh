package completer

import (
	"net"
	"strings"
	"testing"

	"github.com/egoist/mygo/plugins/terminal"
)

func probeTerm(t *testing.T, cols, rows int) *terminal.Terminal {
	t.Helper()
	if _, err := terminal.LibraryPath(); err != nil {
		t.Skipf("terminal library unavailable: %v", err)
	}
	client, server := net.Pipe()
	t.Cleanup(func() { server.Close() })
	term, err := terminal.New(terminal.Options{Conn: client})
	if err != nil {
		t.Fatalf("terminal: %v", err)
	}
	t.Cleanup(func() { term.Close() })
	term.Resize(cols, rows)
	return term
}

func TestProbeText(t *testing.T) {
	cases := []struct {
		name string
		feed string
	}{
		{"trailing crlf", "a\r\n"},
		{"trailing crlf then prompt", "$ cmd\r\n$ "},
		{"exact width 20", strings.Repeat("x", 20)},
		{"width 19", strings.Repeat("x", 19)},
		{"width 21", strings.Repeat("x", 21)},
		{"width 20 crlf prompt", strings.Repeat("x", 20) + "\r\n$ "},
		{"width 40 crlf prompt", strings.Repeat("x", 40) + "\r\n$ "},
		{"wrap+prompt", "$ " + strings.Repeat("y", 38)},
		{"40 lines", strings.Repeat("filler\r\n", 40) + "$ "},
		{"cjk 10", "$ " + strings.Repeat("中", 10)},
		{"empty screen after clear", "a\r\n\x1b[2J\x1b[H"},
		{"cursor up", "a\r\nb\r\nc\r\n\x1b[2A$ "},
	}
	for _, tc := range cases {
		term := probeTerm(t, 20, 5)
		if tc.feed != "" {
			term.Feed([]byte(tc.feed))
		}
		cols, rows := term.Size()
		txt := term.Text()
		t.Logf("== %s (size %dx%d) lines=%d\n%q", tc.name, cols, rows, strings.Count(txt, "\n")+1, txt)
	}
}
