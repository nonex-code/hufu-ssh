package vtscreen

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fixture is one recorded stream of a program's output, fed to the screen as
// the session would.
type fixture struct {
	name string
	cols int
	rows int
	// file is a recording kept in testdata (a real command's bytes); when it
	// is "", data holds the bytes.
	file string
	data string
	// about says where the bytes come from.
	about string
}

func fixtures(t *testing.T) []fixture {
	t.Helper()
	return []fixture{
		{
			name: "ls_colour", cols: 100, rows: 30, file: "ls_color.bin",
			about: "`ls --color=always -la internal/vtscreen`, captured from a real shell",
		},
		{
			name: "git_log_colour", cols: 100, rows: 40, file: "git_log_color.bin",
			about: "`git log --color=always --oneline --stat`, captured from a real shell",
		},
		{
			name: "bash_prompt", cols: 80, rows: 24,
			about: "a bash prompt with a coloured prompt, a command, a CUU redraw and a bracketed-paste pair",
			data: "\x1b]0;user@host: ~\x07" +
				"\x1b[?2004h\x1b[1;32muser@host\x1b[0m:\x1b[1;34m~\x1b[0m$ ls -la\r\n" +
				"\x1b[?2004l\r\x1b[?2004htotal 12\r\n" +
				"drwxr-xr-x 2 user user 4096 Jan 1 00:00 \x1b[1;34mdir\x1b[0m\r\n" +
				"-rw-r--r-- 1 user user   12 Jan 1 00:00 \x1b[0mfile\x1b[0m\r\n" +
				"\x1b[1;32muser@host\x1b[0m:\x1b[1;34m~\x1b[0m$ printf 'a\\nb'\r\n" +
				"a\r\nb\r\n" +
				"\x1b[1;32muser@host\x1b[0m:\x1b[1;34m~\x1b[0m$ \x1b[2K\r" +
				"\x1b[1;32muser@host\x1b[0m:\x1b[1;34m~\x1b[0m$ echo done\r\n" +
				"done\r\n\x1b[1;32muser@host\x1b[0m:\x1b[1;34m~\x1b[0m$ ",
		},
		{
			name: "vim_edit", cols: 80, rows: 24,
			about: "vim editing a file: alternate screen, ~ filler rows, a status line in reverse video, the cursor parked",
			data: "\x1b[?1049h\x1b[?1h\x1b=\x1b[?2004h\x1b[H\x1b[2J" +
				"\x1b[1;1H\x1b[1m\x1b[Khello world\x1b[m" +
				"\x1b[2;1H\x1b[K second line" +
				"\x1b[3;1H\x1b[Kthird" +
				"\x1b[4;1H~" +
				"\x1b[5;1H~" +
				"\x1b[24;1H\x1b[7m\x1b[Khello.txt [+][unix] 3 lines 1,1 All\x1b[m" +
				"\x1b[1;3H\x1b[?25h\x1b[?12h" +
				"\x1b[?25l\x1b[24;1H\x1b[7m\x1b[Khello.txt [+] 3 lines, 21 bytes\x1b[m" +
				"\x1b[1;3H\x1b[?25h",
		},
		{
			name: "vim_quit", cols: 80, rows: 24,
			about: "vim quitting: the alternate screen leaves and the shell's prompt comes back with what was on the main screen",
			data: "\x1b[?1049h\x1b[?1h\x1b=\x1b[H\x1b[2J\x1b[1;1Hhello world\x1b[24;1H\x1b[7m\x1b[Kstatus\x1b[m" +
				"\x1b[?2004l\x1b[?1l\x1b>\x1b[?1049l" +
				"\x1b[1;1H\x1b[K\x1b[2;1H\x1b[K\x1b[1;32muser@host\x1b[0m:\x1b[1;34m~\x1b[0m$ ",
		},
		{
			name: "htop_frames", cols: 80, rows: 24,
			about: "htop: alternate screen, inverted header bars, coloured metres, two redraws",
			data: "\x1b[?1049h\x1b[?1h\x1b=\x1b[H\x1b[2J" +
				"\x1b[1;1H\x1b[4;42m\x1b[K  1  [\x1b[32m|||||\x1b[m\x1b[4;42m        ]  2  [\x1b[32m||\x1b[m\x1b[4;42m          ]\x1b[m" +
				"\x1b[2;1H\x1b[4;42m\x1b[KMem[\x1b[31m||||\x1b[m\x1b[4;42m    ]  Swp[        ]\x1b[m" +
				"\x1b[4;1H\x1b[1;37m\x1b[4;44m  PID USER      PRI  NI  VIRT   RES   SHR S CPU%+MEM%   TIME+  Command\x1b[m" +
				"\x1b[5;1H 1234 user      20   0 12345  6789  1234 S  1.2  0.5  0:01.23 bash" +
				"\x1b[6;1H 1235 user      20   0 23456  7890  2345 S  0.3  1.5  0:00.45 htop" +
				"\x1b[2J\x1b[H" +
				"\x1b[1;1H\x1b[4;42m\x1b[K  1  [\x1b[32m|||||||\x1b[m\x1b[4;42m        ]  2  [\x1b[32m|||\x1b[m\x1b[4;42m          ]\x1b[m" +
				"\x1b[4;1H\x1b[1;37m\x1b[4;44m  PID USER      PRI  NI  VIRT   RES   SHR S CPU%+MEM%   TIME+  Command\x1b[m" +
				"\x1b[5;1H 1234 user      20   0 12345  6789  1234 S  2.2  0.5  0:01.43 bash" +
				"\x1b[6;1H 1235 user      20   0 23456  7890  2345 S  0.3  1.5  0:00.45 htop",
		},
		{
			name: "tmux_panes", cols: 80, rows: 24,
			about: "tmux: alternate screen, a scroll region for a pane, lines scrolling inside it, a status bar",
			data: "\x1b[?1049h\x1b[?1h\x1b=" +
				"\x1b[1;1H\x1b[K\x1b[23;1H\x1b[K" +
				"\x1b[1;1Hline 1\x1b[2;1Hline 2\x1b[3;1Hline 3" +
				"\x1b[1;3r" + // the pane's region: rows 1..3
				"\x1b[3;1H\n" + // scroll the region
				"\x1b[1;1Hline 2\x1b[2;1Hline 3\x1b[3;1Hline 4" +
				"\x1b[4;1H\x1b[7m[0] 0:bash*                      \"host\" 10:00 03-Jan-26\x1b[m" +
				"\x1b[1;3r" + // the region is left as the full screen
				"\x1b[24;1H\x1b[7m[0] 0:bash*                      \"host\" 10:00 03-Jan-26\x1b[m",
		},
		{
			name: "dialog_box", cols: 80, rows: 24,
			about: "dialog(1): a box drawn with the DEC special graphics charset, ESC ( 0 … ESC ( B",
			data: "\x1b[H\x1b[2J\x1b(0l" + strings.Repeat("q", 44) + "k\x1b(B\r\n" +
				"\x1b(0x\x1b(B             Please select                  \x1b(0x\x1b(B\r\n" +
				"\x1b(0x\x1b(B" + strings.Repeat(" ", 44) + "\x1b(0x\x1b(B\r\n" +
				"\x1b(0x\x1b(B                 \x1b[7m  < Ok >  \x1b[m                 \x1b(0x\x1b(B\r\n" +
				"\x1b(0m" + strings.Repeat("q", 44) + "j\x1b(B",
		},
		{
			name: "seq_scrollback", cols: 40, rows: 10,
			about: "`seq 1 30` on a 10-row screen: 20 lines in the scrollback, then a prompt under them",
			data: func() string {
				var b strings.Builder
				for i := 1; i <= 30; i++ {
					fmt.Fprintf(&b, "\x1b[%dm%d\x1b[0m\r\n", 31+i%6, i)
				}
				b.WriteString("\x1b[1;32muser@host\x1b[0m:\x1b[1;34m~\x1b[0m$ ")
				return b.String()
			}(),
		},
		{
			name: "cjk_wide", cols: 60, rows: 12,
			about: "Chinese text (two cells a character), an emoji, a combining mark and a wrapped long line",
			data: "\x1b[1;1H\xe4\xb8\xad\xe6\x96\x87\xe6\xb5\x8b\xe8\xaf\x95 - \xe7\xbb\x88\xe7\xab\xaf\r\n" +
				"\x1b[2;1H\xe7\xac\xac\xe4\xba\x8c\xe8\xa1\x8c\xef\xbc\x9aok \xf0\x9f\x98\x80 e\xcc\x81\r\n" +
				"\x1b[3;1H0123456789012345678901234567890123456789012345678901234567890\r\n" +
				"\x1b[1;32m\xe6\x88\x90\xe5\x8a\x9f\x1b[0m\r\n",
		},
	}
}

// fixtureBytes reads a fixture's stream.
func fixtureBytes(t *testing.T, f fixture) []byte {
	t.Helper()
	if f.file == "" {
		return []byte(f.data)
	}
	b, err := os.ReadFile(filepath.Join("testdata", f.file))
	if err != nil {
		t.Fatalf("%s: %v", f.file, err)
	}
	return b
}

// TestFixtures checks each recorded stream against its expected text, kept in
// testdata/<name>.txt: that text is ghostty's (written by the differential
// test with -update), so a session read on the desktop and in a browser says
// the same thing.
func TestFixtures(t *testing.T) {
	for _, f := range fixtures(t) {
		t.Run(f.name, func(t *testing.T) {
			s := New(f.cols, f.rows)
			s.Feed(fixtureBytes(t, f))
			want, err := os.ReadFile(filepath.Join("testdata", f.name+".txt"))
			if err != nil {
				t.Fatalf("golden %s.txt: %v (run the differential test with -update)", f.name, err)
			}
			if got := s.Text(); got != string(want) {
				t.Errorf("text differs from the golden file\n%s", diff(got, string(want)))
			}
		})
	}
}
