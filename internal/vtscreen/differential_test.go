//go:build !js

package vtscreen

import (
	"flag"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/plugins/terminal"
)

var update = flag.Bool("update", false, "rewrite the golden text files from ghostty's terminal")

// pipeConn is mygo's terminal.Options.Conn: nothing is ever written to it, so
// the terminal reads nothing, and what it writes — its answers to the
// program's queries — is dropped. Feed drives it directly, which is what a
// session's bytes do on the desktop.
type pipeConn struct {
	r *io.PipeReader
	w *io.PipeWriter
}

func (c pipeConn) Read(p []byte) (int, error)  { return c.r.Read(p) }
func (c pipeConn) Write(p []byte) (int, error) { return len(p), nil }
func (c pipeConn) Close() error {
	c.r.Close()
	return c.w.Close()
}

// ghostty returns mygo's terminal — the desktop's emulator, libghostty-vt — of
// that size. The test is skipped where the library cannot be loaded (a machine
// that never ran a terminal: `go test` downloads it into the user's cache).
func ghostty(t *testing.T, cols, rows int) *terminal.Terminal {
	t.Helper()
	if err := terminal.Load(); err != nil {
		t.Skipf("libghostty-vt is not available here: %v", err)
	}
	pr, pw := io.Pipe()
	term, err := terminal.New(terminal.Options{Conn: pipeConn{r: pr, w: pw}})
	if err != nil {
		t.Fatalf("mygo terminal: %v", err)
	}
	t.Cleanup(func() {
		pw.Close()
		pr.Close()
		term.Close()
	})
	term.Resize(cols, rows)
	if c, r := term.Size(); c != cols || r != rows {
		t.Fatalf("mygo terminal is %dx%d after Resize(%d,%d)", c, r, cols, rows)
	}
	return term
}

// TestAgainstGhostty feeds the same bytes to the desktop's emulator and to
// ours and requires the same text: the two front ends show one session, and a
// difference here is a bug in this package (docs/web-term.md §6.3).
//
// With -update it also writes the golden text of each fixture, so the goldens
// TestFixtures checks are ghostty's own answer.
func TestAgainstGhostty(t *testing.T) {
	for _, f := range fixtures(t) {
		t.Run(f.name, func(t *testing.T) {
			in := fixtureBytes(t, f)

			term := ghostty(t, f.cols, f.rows)
			term.Feed(in)
			want := term.Text()
			wantCols, wantRows := term.Size()

			s := New(f.cols, f.rows)
			s.Feed(in)
			gotCols, gotRows := s.Size()
			if gotCols != wantCols || gotRows != wantRows {
				t.Fatalf("size = %dx%d, ghostty %dx%d", gotCols, gotRows, wantCols, wantRows)
			}
			if *update {
				if err := os.WriteFile(filepath.Join("testdata", f.name+".txt"), []byte(want), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if got := s.Text(); got != want {
				t.Errorf("text differs from ghostty\n%s", diff(got, want))
			}
			// The title is the same too, when the stream set one.
			if gt := term.Title(); gt != s.Title() {
				t.Errorf("title = %q, ghostty %q", s.Title(), gt)
			}
		})
	}
}
