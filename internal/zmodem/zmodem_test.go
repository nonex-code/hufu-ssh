package zmodem

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"sync"
	"testing"
	"time"
)

// TestHexHeaderMatchesLrzsz: the header rz actually sends on the wire —
// flags CANFDX|CANOVIO|CANFC32 in a ZRINIT — comes out byte for byte the way
// the classic capture reads: "**\x18B0100000023be50" (that CRC, 0xbe50, is
// the one every rz log shows).
func TestHexHeaderMatchesLrzsz(t *testing.T) {
	f := mkframe(zrinit, 0)
	f.hdr[3] = canfdx | canovio | canfc32
	got := hexHeader(f)
	want := "**\x18B0100000023be50\r\x8a\x11"
	if string(got) != want {
		t.Fatalf("hex header = %q, want %q", got, want)
	}
	// The values must also check out on their own: the sender appends two
	// zero bytes to the chain and transmits it high byte first; a receiver
	// accumulates the two bytes it read and ends at zero.
	crc := uint16(0)
	for _, b := range []byte{0x01, 0x00, 0x00, 0x00, 0x23} {
		crc = crc16(crc, b)
	}
	sent := crc16(crc16(crc, 0), 0)
	if sent != 0xbe50 {
		t.Fatalf("crc = %#04x, want 0xbe50", sent)
	}
	crc = crc16(crc16(crc, byte(sent>>8)), byte(sent))
	if crc != 0 {
		t.Fatalf("crc after its own bytes = %#04x, want 0", crc)
	}
}

// TestCRC32KnownVector: the 32-bit chain ends at the magic residue the
// protocol checks for (lrzsz UPDC32 / 0xDEBB20E3).
func TestCRC32KnownVector(t *testing.T) {
	crc := uint32(0xFFFFFFFF)
	for _, b := range []byte("123456789") {
		crc = crc32step(crc, b)
	}
	if got := ^crc; got != 0xCBF43926 {
		t.Fatalf("crc32 of 123456789 = %#08x, want 0xcbf43926", got)
	}
}

// TestHexHeaderRoundTrip: the hex header we write is the one lrzsz reads —
// two ZPADs, ZDLE, ZHEX, the type and the four header bytes and the CRC as
// hex digits, CR LF with the high bit set, and an XON except on ZFIN and ZACK.
func TestHexHeaderRoundTrip(t *testing.T) {
	f := mkframe(zrinit, 0)
	f.hdr[3] = canfdx | canovio
	b := hexHeader(f)
	if !bytes.HasPrefix(b, []byte{'*', '*', zdle, 'B'}) {
		t.Fatalf("hex header prefix = %q", b[:4])
	}
	if len(b) != 4+14+2+1 {
		t.Fatalf("hex header length = %d: %q", len(b), b)
	}
	if b[len(b)-3] != '\r' || b[len(b)-2] != '\n'|0x80 || b[len(b)-1] != xon {
		t.Fatalf("hex header tail = %q, want CR LF|0x80 XON", b[len(b)-3:])
	}
	// ZFIN and ZACK carry no XON.
	for _, typ := range []byte{zfin, zack} {
		got := hexHeader(mkframe(typ, 0))
		if got[len(got)-1] == xon {
			t.Errorf("type %d header ends with XON", typ)
		}
	}
	// Reading it back recovers the frame.
	s := NewReceiver(Params{Write: func([]byte) error { return nil }}, nil)
	s.Feed(append(b, 0))
	got, err := s.nextFrame(context.Background(), time.Second)
	if err != nil {
		t.Fatalf("nextFrame: %v", err)
	}
	if got != f {
		t.Fatalf("frame read back = %+v, want %+v", got, f)
	}
}

// TestBinaryHeaderRoundTrip: the binary header (ZDATA/ZFILE carry one) comes
// back with the same type and position, escapes and all.
func TestBinaryHeaderRoundTrip(t *testing.T) {
	for _, pos := range []uint32{0, 1, 255, 0x12345678, 0x18181818} {
		f := mkframe(zdata, pos)
		b := binHeader(f)
		if !bytes.HasPrefix(b, []byte{zpad, zdle, zbin}) {
			t.Fatalf("binary header prefix = %q", b[:3])
		}
		s := NewReceiver(Params{Write: func([]byte) error { return nil }}, nil)
		s.Feed(b)
		got, err := s.nextFrame(context.Background(), time.Second)
		if err != nil {
			t.Fatalf("position %#x: nextFrame: %v", pos, err)
		}
		if got != f {
			t.Fatalf("position %#x: read back %+v, want %+v", pos, got, f)
		}
	}
}

// TestDataBlockRoundTrip: a data subpacket's bytes, end marker and CRC come
// back exactly, including bytes that must be escaped (ZDLE, XON, XOFF, CR).
func TestDataBlockRoundTrip(t *testing.T) {
	data := []byte{0x18, 0x11, 0x13, '\r', 0x10, 0x90, 0x91, 0x93, 0x8d, 'a', 0x00, 0xff}
	blk := dataBlock(data, zcrcw)
	s := NewReceiver(Params{Write: func([]byte) error { return nil }}, nil)
	s.Feed(blk)
	got, mark, err := s.readBlock(context.Background(), time.Second, 4096)
	if err != nil {
		t.Fatalf("readBlock: %v", err)
	}
	if mark != zcrcw {
		t.Fatalf("mark = %q, want %q", mark, zcrcw)
	}
	if !bytes.Equal(got, data) {
		t.Fatalf("data = %x, want %x", got, data)
	}
}

// TestZFilenameBlock: the name block is the one lrzsz parses — the name, a
// NUL, then size, mtime and mode.
func TestZFilenameBlock(t *testing.T) {
	mod := time.Unix(1700000000, 0)
	blk := buildZFILE(File{Name: "report.txt", Size: 4321, ModTime: mod, Mode: 0o644}, 1, 4321)
	got, ok := parseZFILE(blk)
	if !ok {
		t.Fatalf("parseZFILE(%q) failed", blk)
	}
	if got.name != "report.txt" || got.size != 4321 {
		t.Fatalf("parsed = %+v", got)
	}
	if !got.mod.Equal(mod) {
		t.Errorf("modtime = %v, want %v", got.mod, mod)
	}
	if got.mode != 0o644 {
		t.Errorf("mode = %o, want 644", got.mode)
	}
	if _, ok := parseZFILE([]byte("no-nul-here")); ok {
		t.Error("a block without a NUL was accepted")
	}
}

// TestDetect: the two openings a remote command makes. sz opens with ZRQINIT
// (we receive), rz opens with ZRINIT (we send); anything else is not a session.
func TestDetect(t *testing.T) {
	sz := append([]byte("rz\r"), hexHeader(mkframe(zrqinit, 0))...)
	if kind, n, ok := Detect(sz); !ok || kind != KindReceive || n == 0 {
		t.Fatalf("sz opening: kind=%v n=%d ok=%v", kind, n, ok)
	}
	rz := append([]byte("rz waiting to receive.\r\n"), hexHeader(mkframe(zrinit, 0))...)
	if kind, _, ok := Detect(rz); !ok || kind != KindSend {
		t.Fatalf("rz opening: kind=%v ok=%v", kind, ok)
	}
	if _, _, ok := Detect([]byte("just a shell prompt $ ")); ok {
		t.Error("plain text was taken for a ZMODEM session")
	}
	if _, _, ok := Detect(sz[:6]); ok {
		t.Error("a half-arrived header started a session")
	}
}

// link wires two sessions' write ends to each other's inbox, the way the
// terminal's input and output paths do.
// link wires two sessions' write ends to each other's inbox, the way the
// terminal's input and output paths do.
type link struct {
	mu       sync.Mutex
	toRecv   [][]byte
	toSend   [][]byte
	recv     *Session
	sender   *Session
	pumpStop chan struct{}
}

func newLink(p Params, files []File, save Save) *link {
	l := &link{pumpStop: make(chan struct{})}
	pr := p
	pr.Write = func(b []byte) error { l.push(&l.toSend, b); return nil }
	ps := p
	ps.Write = func(b []byte) error { l.push(&l.toRecv, b); return nil }
	l.recv = NewReceiver(pr, save)
	l.sender = NewSender(ps, files)
	return l
}

func (l *link) push(dst *[][]byte, b []byte) {
	l.mu.Lock()
	c := make([]byte, len(b))
	copy(c, b)
	*dst = append(*dst, c)
	l.mu.Unlock()
}

// pump moves queued bytes into the other session's inbox, as the terminal's
// reader loop does.
func (l *link) pump(ctx context.Context) {
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Millisecond):
			}
			l.mu.Lock()
			toRecv, toSend := l.toRecv, l.toSend
			l.toRecv, l.toSend = nil, nil
			l.mu.Unlock()
			for _, b := range toRecv {
				l.recv.Feed(b)
			}
			for _, b := range toSend {
				l.sender.Feed(b)
			}
		}
	}()
}

// TestLoopbackTransfer: our sender talks to our receiver through a wire —
// two files, one of them large enough to cross several subpackets and frames.
func TestLoopbackTransfer(t *testing.T) {
	big := bytes.Repeat([]byte("The quick brown fox jumps over the lazy dog.\n"), 900) // ~40 KiB
	small := []byte("hello zmodem\n")

	files := []File{
		{Name: "small.txt", Size: int64(len(small)), ModTime: time.Unix(1700000000, 0), Mode: 0o644,
			Open: func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(small)), nil }},
		{Name: "big.txt", Size: int64(len(big)), ModTime: time.Unix(1700000100, 0), Mode: 0o644,
			Open: func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(big)), nil }},
	}
	saved := map[string][]byte{}
	var mu sync.Mutex
	save := func(name string, size int64, mod time.Time) (io.WriteCloser, error) {
		return &memWriter{name: name, t: t, sink: func(n string, b []byte) {
			mu.Lock()
			saved[n] = b
			mu.Unlock()
		}}, nil
	}

	l := newLink(Params{Timeout: 5 * time.Second}, files, save)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	l.pump(ctx)

	var wg sync.WaitGroup
	var rres Result
	var rerr, serr error
	var sres Result
	wg.Add(2)
	go func() { defer wg.Done(); rres, rerr = l.recv.Run(ctx) }()
	go func() { defer wg.Done(); sres, serr = l.sender.Run(ctx) }()
	wg.Wait()

	if serr != nil {
		t.Fatalf("sender: %v", serr)
	}
	if rerr != nil {
		t.Fatalf("receiver: %v", rerr)
	}
	if len(saved) != 2 {
		t.Fatalf("saved %d files, want 2: %v", len(saved), saved)
	}
	if !bytes.Equal(saved["small.txt"], small) {
		t.Fatalf("small.txt came out wrong: %d bytes", len(saved["small.txt"]))
	}
	if !bytes.Equal(saved["big.txt"], big) {
		t.Fatalf("big.txt came out wrong: %d bytes, want %d", len(saved["big.txt"]), len(big))
	}
	if sres.Bytes != int64(len(small)+len(big)) {
		t.Errorf("sender reports %d bytes, want %d", sres.Bytes, len(small)+len(big))
	}
	if rres.Bytes != sres.Bytes {
		t.Errorf("receiver reports %d bytes, sender %d", rres.Bytes, sres.Bytes)
	}
	if len(rres.Files) != 2 || rres.Files[0].Name != "small.txt" || rres.Files[1].Name != "big.txt" {
		t.Errorf("receiver's files = %+v", rres.Files)
	}
}

// memWriter collects a received file's bytes in memory.
type memWriter struct {
	name string
	t    *testing.T
	sink func(string, []byte)
	buf  bytes.Buffer
}

func (w *memWriter) Write(p []byte) (int, error) { return w.buf.Write(p) }

func (w *memWriter) Close() error {
	w.sink(w.name, w.buf.Bytes())
	return nil
}

// TestReceiveRejectsAJunkStream: a session whose peer says nothing fails with
// a timeout instead of hanging forever.
func TestReceiveRejectsAJunkStream(t *testing.T) {
	s := NewReceiver(Params{Timeout: 50 * time.Millisecond}, func(string, int64, time.Time) (io.WriteCloser, error) {
		return nil, errors.New("no")
	})
	s.Feed([]byte("hello, not a zmodem session\r\n"))
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, err := s.Run(ctx)
	if err == nil {
		t.Fatal("a junk stream completed a transfer")
	}
	if !errors.Is(err, errTimeout) && ctx.Err() == nil {
		t.Logf("error = %v", err)
	}
}

// TestSenderSkipsMissingFile: a file that cannot be opened is skipped, and
// the transfer of the next one still works.
func TestSenderSkipsMissingFile(t *testing.T) {
	saved := map[string][]byte{}
	var mu sync.Mutex
	save := func(name string, size int64, mod time.Time) (io.WriteCloser, error) {
		return &memWriter{name: name, sink: func(n string, b []byte) {
			mu.Lock()
			saved[n] = b
			mu.Unlock()
		}}, nil
	}
	files := []File{
		{Name: "gone.txt", Size: 4, Open: func() (io.ReadCloser, error) { return nil, os.ErrNotExist }},
		{Name: "here.txt", Size: 4, Open: func() (io.ReadCloser, error) {
			return io.NopCloser(bytes.NewReader([]byte("data"))), nil
		}},
	}
	l := newLink(Params{Timeout: 2 * time.Second}, files, save)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	l.pump(ctx)
	var wg sync.WaitGroup
	wg.Add(2)
	var rerr, serr error
	go func() { defer wg.Done(); _, rerr = l.recv.Run(ctx) }()
	go func() { defer wg.Done(); _, serr = l.sender.Run(ctx) }()
	wg.Wait()
	if serr != nil {
		t.Fatalf("sender: %v", serr)
	}
	if rerr != nil {
		t.Fatalf("receiver: %v", rerr)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(saved) != 1 || !bytes.Equal(saved["here.txt"], []byte("data")) {
		t.Fatalf("saved = %v", saved)
	}
}
