package gui

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/termcmd"
	"github.com/nonex-code/hufu-ssh/internal/zmodem"
)

// zmodemTestConn is the terminal's side of the stream in a test: Read hands
// over what the remote writes, Write goes to the remote session's inbox. It
// stands in for the shell behind a tab (sessionclient.go).
type zmodemTestConn struct {
	ch     chan []byte
	rest   []byte
	mu     sync.Mutex
	remote *zmodem.Session
	// written is everything the terminal side sent to the shell, so a test
	// can see what reached the remote.
	written []byte
}

func (c *zmodemTestConn) Read(p []byte) (int, error) {
	if len(c.rest) > 0 {
		n := copy(p, c.rest)
		c.rest = c.rest[n:]
		return n, nil
	}
	b, ok := <-c.ch
	if !ok {
		return 0, io.EOF
	}
	n := copy(p, b)
	if n < len(b) {
		c.rest = b[n:]
	}
	return n, nil
}

func (c *zmodemTestConn) Write(p []byte) (int, error) {
	c.mu.Lock()
	c.written = append(c.written, p...)
	r := c.remote
	c.mu.Unlock()
	if r != nil {
		r.Feed(append([]byte(nil), p...))
	}
	return len(p), nil
}

// zmodemTestTab wires a shellConn the way wireCommands does, with the dialogs
// answered by the test's client env and the status lines collected instead of
// drawn.
func zmodemTestTab(t *testing.T, a *App, conn *zmodemTestConn) (*shellConn, *[]string) {
	t.Helper()
	tb := &terminalTab{host: "web1"}
	eng := termcmd.NewEngine()
	host := &termHost{sh: conn}
	sess := termcmd.NewSession(eng, host)
	host.sess = sess
	w := &shellConn{rw: conn, sess: sess}
	var mu sync.Mutex
	var lines []string
	w.zm = newZmodemBridge(a, tb, func(b []byte) error {
		_, err := conn.Write(b)
		return err
	}, func(b []byte) {
		mu.Lock()
		lines = append(lines, string(b))
		mu.Unlock()
	})
	tb.zmodem = w.zm
	return w, &lines
}

// TestZmodemRemoteSzLandsInTheChosenDirectory: a remote sz sends two files on
// the terminal's own stream; none of the protocol bytes reach the screen, the
// files land in the directory the dialog picked, and the terminal says so.
func TestZmodemRemoteSzLandsInTheChosenDirectory(t *testing.T) {
	dir := t.TempDir()
	a := readyApp()
	a.clientEnv = &fakeClientEnv{openPaths: []string{dir}}

	conn := &zmodemTestConn{ch: make(chan []byte, 256)}
	// The remote side: a peer that sends two files, which is what sz does.
	payload := bytes.Repeat([]byte("zmodem over the terminal stream\n"), 500)
	files := []zmodem.File{
		{Name: "first.txt", Size: 5, ModTime: time.Unix(1700000000, 0), Mode: 0o644,
			Open: func() (io.ReadCloser, error) { return io.NopCloser(strings.NewReader("hello")), nil }},
		{Name: "payload.bin", Size: int64(len(payload)), ModTime: time.Unix(1700000100, 0), Mode: 0o644,
			Open: func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(payload)), nil }},
	}
	remote := zmodem.NewSender(zmodem.Params{
		Write:   func(b []byte) error { conn.ch <- append([]byte(nil), b...); return nil },
		Timeout: 5 * time.Second,
	}, files)
	conn.mu.Lock()
	conn.remote = remote
	conn.mu.Unlock()

	w, lines := zmodemTestTab(t, a, conn)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	remoteDone := make(chan error, 1)
	go func() {
		// A real sz opens with "rz\r" and a hex ZRQINIT header before it
		// starts sending; the frame bytes below are the ones lrzsz 0.13.1
		// puts on the wire.
		conn.ch <- []byte("rz\r**\x18B00000000000000\r\x8a\x11")
		_, err := remote.Run(ctx)
		remoteDone <- err
		close(conn.ch) // no more bytes from the remote: the read loop ends
	}()

	// The terminal's read loop: what it gets must never be protocol bytes.
	var shown []byte
	buf := make([]byte, 4096)
	for {
		n, err := w.Read(buf)
		if n > 0 {
			shown = append(shown, buf[:n]...)
		}
		if err != nil {
			break
		}
	}

	if err := <-remoteDone; err != nil {
		t.Fatalf("the remote sz side failed: %v", err)
	}
	if bytes.Contains(shown, []byte{0x18}) || len(shown) > 0 {
		t.Fatalf("the terminal showed %d bytes of the transfer: %q", len(shown), shown)
	}
	for name, want := range map[string][]byte{"first.txt": []byte("hello"), "payload.bin": payload} {
		got, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatalf("%s did not land: %v", name, err)
		}
		if !bytes.Equal(got, want) {
			t.Errorf("%s: %d bytes, want %d", name, len(got), len(want))
		}
	}
	all := strings.Join(*lines, "")
	for _, want := range []string{"ZMODEM", "已保存到", "first.txt", "payload.bin"} {
		if !strings.Contains(all, want) {
			t.Errorf("the terminal never said %q: %q", want, all)
		}
	}
}

// TestZmodemSwallowsTypingWhileATransferRuns: while a transfer is in flight
// the stream belongs to the protocol — a keystroke typed then would be read by
// the remote sz/rz as a garbled frame, so the terminal's write path drops it
// (Ctrl+C is taken earlier, in OnKey, and cancels the transfer instead).
func TestZmodemSwallowsTypingWhileATransferRuns(t *testing.T) {
	a := readyApp()
	conn := &zmodemTestConn{ch: make(chan []byte, 8)}
	w, _ := zmodemTestTab(t, a, conn)

	// With no transfer running, typing reaches the shell as it always does.
	if _, err := w.Write([]byte("echo hi\r")); err != nil {
		t.Fatal(err)
	}
	conn.mu.Lock()
	sawTyping := strings.Contains(string(conn.written), "echo hi")
	conn.mu.Unlock()
	if !sawTyping {
		t.Fatal("the terminal's typing never reached the shell")
	}

	run := w.zm.start(zmodem.KindReceive)
	if _, err := w.Write([]byte("ls\r")); err != nil {
		t.Fatal(err)
	}
	w.zm.cancel()
	select {
	case <-run.done:
	case <-time.After(5 * time.Second):
		t.Fatal("the cancelled transfer did not finish")
	}

	conn.mu.Lock()
	defer conn.mu.Unlock()
	if strings.Contains(string(conn.written), "ls\r") {
		t.Fatalf("typing during a ZMODEM transfer reached the shell: %q", conn.written)
	}
}

// TestZmodemFileNamesAreCleaned: the name a remote sz proposes cannot leave
// the chosen directory, and cannot be anything but a plain file name.
func TestZmodemFileNamesAreCleaned(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"plain.txt", "plain.txt"},
		{"../../etc/passwd", "passwd"},
		{"/etc/shadow", "shadow"},
		{`C:\Windows\evil.exe`, "evil.exe"},
		{`dir\sub\file.txt`, "file.txt"},
		{"with\x00nul\x1bbyte.txt", "withnulbyte.txt"},
		{"trailing. ", "trailing"},
		{"..", ""},
		{".", ""},
		{"", ""},
		{"a/b/", ""},
	} {
		if got := zmodemFileName(c.in); got != c.want {
			t.Errorf("zmodemFileName(%q) = %q, want %q", c.in, got, c.want)
		}
	}
	// A name that is already taken gets a new one instead of being overwritten.
	dir := t.TempDir()
	first := filepath.Join(dir, "a.txt")
	if err := os.WriteFile(first, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := zmodemFreePath(first); got == first || !strings.HasSuffix(got, "-2.txt") {
		t.Errorf("zmodemFreePath(%q) = %q, want a free name", first, got)
	}
}
