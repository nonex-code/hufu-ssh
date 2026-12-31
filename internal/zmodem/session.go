package zmodem

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"
)

// Timeouts and retry budgets.
const (
	// defaultTimeout bounds one wait for the peer. A real sz/rz answers in
	// well under a second; this is the "the peer stopped talking" line.
	defaultTimeout = 10 * time.Second
	// handshake tries: how many times we repeat our opening frame, and how
	// many times a garbled frame is asked for again before giving up.
	maxTries = 5
	// blockSize is the data in one ZDATA frame, in subpacket chunks.
	blockSize   = 1024
	chunksFrame = 8
)

var (
	errTimeout  = errors.New("zmodem: timed out waiting for the peer")
	errCanceled = errors.New("zmodem: the other side cancelled")
	errBadFrame = errors.New("zmodem: garbled frame")
	errAborted  = errors.New("zmodem: the peer aborted the transfer")
)

// Params is what one transfer needs from the caller.
type Params struct {
	// Write sends bytes to the peer: the terminal's input path (the remote
	// PTY). It is called from the goroutine that runs Run.
	Write func(p []byte) error
	// Timeout bounds one wait for the peer; 0 means 10s.
	Timeout time.Duration
	// Progress, when set, is called as bytes move in either direction.
	Progress func(Progress)
}

// Progress is one report of a file in flight.
type Progress struct {
	Name        string
	Done, Total int64
}

// File is one file a Session sends (the remote rz receives it).
type File struct {
	// Name is the name the receiver gets: a bare file name, never a path.
	Name    string
	Size    int64
	ModTime time.Time
	Mode    os.FileMode
	// Open yields the bytes. It is called once, when the receiver asks for
	// this file (ZRPOS 0).
	Open func() (io.ReadCloser, error)
}

// Save is asked where a received file is written: it returns the writer to
// store the bytes in. The caller chooses the directory and cleans the name —
// the session only hands over the name the sender proposed, its size and
// mtime.
type Save func(name string, size int64, mod time.Time) (io.WriteCloser, error)

// Done is one file that moved.
type Done struct {
	Name string
	Size int64
	// Path is what Save reported... Save returns only a writer, so Path is
	// filled by the caller if it wants one; the session leaves it empty.
	Path string
}

// Result is what a finished session did.
type Result struct {
	Files []Done
	Bytes int64
}

// Kind is which side of a ZMODEM session is starting.
type Kind int

const (
	// KindReceive: the remote ran sz, we receive files.
	KindReceive Kind = iota
	// KindSend: the remote ran rz, we send files.
	KindSend
)

// Session is one ZMODEM transfer in progress. Bytes that arrive from the peer
// go to Feed (from the caller's reader loop); Run drives the protocol in its
// own goroutine and returns when the transfer is over.
type Session struct {
	p     Params
	kind  Kind
	save  Save
	files []File

	in   *inbox
	quit chan struct{} // closed when Run returns

	mu  sync.Mutex
	res Result
	err error
}

// NewReceiver builds a session that receives the files a remote sz sends.
func NewReceiver(p Params, save Save) *Session {
	return &Session{p: p, kind: KindReceive, save: save, in: newInbox(), quit: make(chan struct{})}
}

// NewSender builds a session that sends files to a remote rz.
func NewSender(p Params, files []File) *Session {
	return &Session{p: p, kind: KindSend, files: files, in: newInbox(), quit: make(chan struct{})}
}

// Kind reports which side of the transfer the session is.
func (s *Session) Kind() Kind { return s.kind }

// Feed hands the session bytes that arrived from the peer. It never blocks:
// the bytes are queued for Run.
func (s *Session) Feed(b []byte) { s.in.push(b) }

// Close tells the session no more bytes will arrive: the connection died, or
// the transfer was cut short. Run returns what it has.
func (s *Session) Close(err error) {
	if err == nil {
		err = io.EOF
	}
	s.in.fail(err)
}

// Done reports whether Run has returned.
func (s *Session) Done() bool {
	select {
	case <-s.quit:
		return true
	default:
		return false
	}
}

// Leftover returns the bytes that arrived after the session had what it
// needed: the tail of a chunk that held the peer's farewell, or whatever the
// shell printed right behind it. The caller hands them to the terminal, so a
// prompt that arrived in the same read is not lost.
func (s *Session) Leftover() []byte {
	s.in.mu.Lock()
	defer s.in.mu.Unlock()
	if len(s.in.buf) == 0 {
		return nil
	}
	out := append([]byte(nil), s.in.buf...)
	s.in.buf = nil
	return out
}

// Run drives the protocol until the transfer finishes or ctx is cancelled.
// On cancellation it tells the peer to cancel (CAN*5), so the remote sz/rz
// stops instead of waiting for a reply that never comes.
func (s *Session) Run(ctx context.Context) (Result, error) {
	var res Result
	var err error
	func() {
		defer close(s.quit)
		defer func() {
			if r := recover(); r != nil {
				err = fmt.Errorf("zmodem: %v", r)
			}
		}()
		if s.kind == KindReceive {
			res, err = s.runReceive(ctx)
		} else {
			res, err = s.runSend(ctx)
		}
	}()
	if err != nil && ctx.Err() != nil {
		// The user cancelled (Ctrl+C, closing the tab): tell the peer.
		s.cancel()
		err = ctx.Err()
	}
	s.mu.Lock()
	s.res, s.err = res, err
	s.mu.Unlock()
	return res, err
}

// cancel sends the five CANs that abort a ZMODEM session.
func (s *Session) cancel() {
	_ = s.write([]byte{can, can, can, can, can})
}

func (s *Session) timeout() time.Duration {
	if s.p.Timeout > 0 {
		return s.p.Timeout
	}
	return defaultTimeout
}

func (s *Session) write(b []byte) error {
	if len(b) == 0 {
		return nil
	}
	if s.p.Write == nil {
		return errors.New("zmodem: no writer")
	}
	return s.p.Write(b)
}

func (s *Session) send(f frame, payload []byte) error {
	b := frameBytes(f)
	if payload != nil {
		b = append(b, payload...)
	}
	return s.write(b)
}

func (s *Session) report(name string, done, total int64) {
	if s.p.Progress != nil {
		s.p.Progress(Progress{Name: name, Done: done, Total: total})
	}
}

// ── the inbox: bytes from the peer, read with a deadline ──────────────────

type inbox struct {
	mu   sync.Mutex
	buf  []byte
	err  error
	wake chan struct{}
}

func newInbox() *inbox { return &inbox{wake: make(chan struct{}, 1)} }

func (b *inbox) push(p []byte) {
	if len(p) == 0 {
		return
	}
	b.mu.Lock()
	b.buf = append(b.buf, p...)
	b.mu.Unlock()
	select {
	case b.wake <- struct{}{}:
	default:
	}
}

func (b *inbox) fail(err error) {
	b.mu.Lock()
	if b.err == nil {
		b.err = err
	}
	b.mu.Unlock()
	select {
	case b.wake <- struct{}{}:
	default:
	}
}

// read takes one byte, waiting at most d for it (and no longer than the
// context allows).
func (b *inbox) read(ctx context.Context, d time.Duration) (byte, error) {
	if d <= 0 {
		d = defaultTimeout
	}
	deadline := time.Now().Add(d)
	for {
		b.mu.Lock()
		if len(b.buf) > 0 {
			c := b.buf[0]
			b.buf = b.buf[1:]
			b.mu.Unlock()
			return c, nil
		}
		err := b.err
		b.mu.Unlock()
		if err != nil {
			return 0, err
		}
		left := time.Until(deadline)
		if left <= 0 {
			return 0, errTimeout
		}
		t := time.NewTimer(left)
		select {
		case <-b.wake:
			t.Stop()
		case <-t.C:
			return 0, errTimeout
		case <-ctx.Done():
			t.Stop()
			return 0, ctx.Err()
		}
	}
}

// ── reading frames ────────────────────────────────────────────────────────

// Detect looks for the beginning of a ZMODEM session in the bytes a terminal
// just received: the hex header a remote sz opens with (ZRQINIT) or the one a
// remote rz opens with (ZRINIT). It returns which side to start and where that
// header begins in b: the bytes before it (an "rz waiting to receive." line, a
// shell prompt) belong to the terminal, the ones from there on to the session.
func Detect(b []byte) (Kind, int, bool) {
	for i := 0; i+4 < len(b); i++ {
		if b[i] != zpad || b[i+1] != zpad || b[i+2] != zdle || b[i+3] != zhex {
			continue
		}
		if i+4+14 > len(b) {
			return 0, 0, false // the header is not all here yet
		}
		typ, ok := hexByte(b[i+4], b[i+5])
		if !ok {
			continue
		}
		switch typ & 0x7f {
		case zrqinit:
			return KindReceive, i, true
		case zrinit:
			return KindSend, i, true
		}
	}
	return 0, 0, false
}

func hexVal(c byte) (byte, bool) {
	switch {
	case c >= '0' && c <= '9':
		return c - '0', true
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10, true
	case c >= 'A' && c <= 'F':
		return c - 'A' + 10, true
	}
	return 0, false
}

func hexByte(hi, lo byte) (byte, bool) {
	h, ok1 := hexVal(hi)
	l, ok2 := hexVal(lo)
	if !ok1 || !ok2 {
		return 0, false
	}
	return h<<4 | l, true
}

// readByte reads one byte from the peer.
func (s *Session) readByte(ctx context.Context, d time.Duration) (byte, error) {
	return s.in.read(ctx, d)
}

// nextFrame reads the next header. Bytes that are not part of one are skipped
// (a shell prompt, an "rz waiting to receive." line, the XONs), five CANs in
// a row are the peer cancelling.
func (s *Session) nextFrame(ctx context.Context, d time.Duration) (frame, error) {
	canRun := 0
	for {
		c, err := s.readByte(ctx, d)
		if err != nil {
			return frame{}, err
		}
		if c == can {
			canRun++
			if canRun >= 5 {
				return frame{}, errCanceled
			}
			continue
		}
		canRun = 0
		if c != zpad && c != zpad|0x80 {
			continue
		}
		// A run of ZPADs, then ZDLE, then the frame indicator.
		for {
			c, err = s.readByte(ctx, d)
			if err != nil {
				return frame{}, err
			}
			if c == zpad || c == zpad|0x80 {
				continue
			}
			break
		}
		if c != zdle {
			continue
		}
		ind, err := s.readByte(ctx, d)
		if err != nil {
			return frame{}, err
		}
		switch ind {
		case zhex:
			return s.readHexHeader(ctx, d)
		case zbin:
			return s.readBinHeader(ctx, d, false)
		case zbin32:
			return s.readBinHeader(ctx, d, true)
		}
		// not an indicator after all: keep hunting
	}
}

// readHexHeader reads the rest of a hex header: 14 hex digits (the type, the
// four header bytes and the CRC-16) and the CR LF behind them.
func (s *Session) readHexHeader(ctx context.Context, d time.Duration) (frame, error) {
	var raw [7]byte
	for i := range raw {
		hi, err := s.readHexDigit(ctx, d)
		if err != nil {
			return frame{}, err
		}
		lo, err := s.readHexDigit(ctx, d)
		if err != nil {
			return frame{}, err
		}
		raw[i] = hi<<4 | lo
	}
	crc := uint16(0)
	for _, b := range raw {
		crc = crc16(crc, b)
	}
	if crc != 0 {
		return frame{}, errBadFrame
	}
	f := frame{typ: raw[0] & 0x7f}
	copy(f.hdr[:], raw[1:5])
	// The header ends CR LF (the LF often has its high bit set). What
	// follows is the next frame's business: reading past this would eat it.
	if c, err := s.readByte(ctx, 200*time.Millisecond); err == nil {
		if c == '\r' || c == '\r'|0x80 {
			if _, err := s.readByte(ctx, 200*time.Millisecond); err != nil {
				return f, nil
			}
		}
	} else if err == errTimeout {
		return f, nil
	} else {
		return frame{}, err
	}
	return f, nil
}

func (s *Session) readHexDigit(ctx context.Context, d time.Duration) (byte, error) {
	for {
		c, err := s.readByte(ctx, d)
		if err != nil {
			return 0, err
		}
		if c == xon || c == xoff || c == xon|0x80 || c == xoff|0x80 {
			continue
		}
		v, ok := hexVal(c)
		if !ok {
			return 0, errBadFrame
		}
		return v, nil
	}
}

// readBinHeader reads a binary header (ZBIN with a 16-bit CRC, or ZBIN32 with
// a 32-bit one).
func (s *Session) readBinHeader(ctx context.Context, d time.Duration, crc32 bool) (frame, error) {
	c, _, err := s.zdl(ctx, d)
	if err != nil {
		return frame{}, err
	}
	f := frame{typ: c & 0x7f}
	if crc32 {
		crc := crc32step(0xFFFFFFFF, f.typ)
		for i := range f.hdr {
			b, _, err := s.zdl(ctx, d)
			if err != nil {
				return frame{}, err
			}
			f.hdr[i] = b
			crc = crc32step(crc, b)
		}
		for i := 0; i < 4; i++ {
			b, _, err := s.zdl(ctx, d)
			if err != nil {
				return frame{}, err
			}
			crc = crc32step(crc, b)
		}
		if crc != 0xDEBB20E3 {
			return frame{}, errBadFrame
		}
		return f, nil
	}
	crc := crc16(0, f.typ)
	for i := range f.hdr {
		b, _, err := s.zdl(ctx, d)
		if err != nil {
			return frame{}, err
		}
		f.hdr[i] = b
		crc = crc16(crc, b)
	}
	for i := 0; i < 2; i++ {
		b, _, err := s.zdl(ctx, d)
		if err != nil {
			return frame{}, err
		}
		crc = crc16(crc, b)
	}
	if crc != 0 {
		return frame{}, errBadFrame
	}
	return f, nil
}

// zdl reads one byte of a frame's payload: XON/XOFF are dropped and ZDLE
// starts an escape (lrzsz zdlread). A block-end marker (ZDLE + ZCRC?) is
// returned in mark, not as a data byte.
func (s *Session) zdl(ctx context.Context, d time.Duration) (b byte, mark byte, err error) {
	for {
		c, err := s.readByte(ctx, d)
		if err != nil {
			return 0, 0, err
		}
		if c&0x60 != 0 { // printable: never escaped
			return c, 0, nil
		}
		switch c {
		case zdle:
			// escaped context
		case xon, xoff, xon | 0x80, xoff | 0x80:
			continue
		default:
			return c, 0, nil
		}
		e, err := s.readByte(ctx, d)
		if err != nil {
			return 0, 0, err
		}
		switch e {
		case zdle:
			// another CAN: let the cancel counter in nextFrame see it
			return 0, 0, errBadFrame
		case zcrce, zcrcg, zcrcq, zcrcw:
			return 0, e, nil
		case zrub0:
			return 0x7f, 0, nil
		case zrub1:
			return 0xff, 0, nil
		case xon, xoff, xon | 0x80, xoff | 0x80:
			continue
		}
		if e&0x60 == 0x40 {
			return e ^ 0x40, 0, nil
		}
		return 0, 0, errBadFrame
	}
}

// readBlock reads one data subpacket: the data bytes and the marker it ended
// with (one of the ZCRC? bytes). The CRC-16 is checked (lrzsz zrdata).
func (s *Session) readBlock(ctx context.Context, d time.Duration, max int) ([]byte, byte, error) {
	data := make([]byte, 0, 256)
	crc := uint16(0)
	for {
		c, mark, err := s.zdl(ctx, d)
		if err != nil {
			return nil, 0, err
		}
		if mark != 0 {
			crc = crc16(crc, mark)
			for i := 0; i < 2; i++ {
				b, m, err := s.zdl(ctx, d)
				if err != nil {
					return nil, 0, err
				}
				if m != 0 {
					return nil, 0, errBadFrame
				}
				crc = crc16(crc, b)
			}
			if crc != 0 {
				return nil, 0, errBadFrame
			}
			return data, mark, nil
		}
		if len(data) >= max {
			return nil, 0, errBadFrame
		}
		data = append(data, c)
		crc = crc16(crc, c)
	}
}

// readHeaderBlock reads the subpacket that follows a ZFILE (or ZSINIT)
// header: the data bytes up to the block's end marker.
func (s *Session) readHeaderBlock(ctx context.Context, d time.Duration) ([]byte, byte, error) {
	return s.readBlock(ctx, d, 1024)
}

// consumeOverAndOut eats the two 'O' bytes a finishing peer sends, without
// waiting long for them: a peer that does not send them must not hold us up.
func (s *Session) consumeOverAndOut(ctx context.Context) {
	for i := 0; i < 2; i++ {
		c, err := s.readByte(ctx, 300*time.Millisecond)
		if err != nil || c != 'O' {
			if err == nil {
				s.in.push([]byte{c})
			}
			return
		}
	}
}

// ── the file name block (ZFILE payload) ───────────────────────────────────

// fileName is what a ZFILE block says about the file.
type fileName struct {
	name string
	size int64
	mod  time.Time
	mode os.FileMode
}

// parseZFILE reads lrzsz's file name block: the name, a NUL, then the length
// in decimal and the modification time and mode in octal, space separated
// ("name\0<size> <mtime> <mode> 0 <files left> <bytes left>").
func parseZFILE(b []byte) (fileName, bool) {
	i := 0
	for i < len(b) && b[i] != 0 {
		i++
	}
	if i == 0 || i >= len(b) {
		return fileName{}, false
	}
	f := fileName{name: string(b[:i])}
	rest := strings.TrimSpace(string(b[i+1:]))
	fields := strings.Fields(rest)
	if len(fields) >= 1 {
		var size int64
		if _, err := fmt.Sscanf(fields[0], "%d", &size); err == nil {
			f.size = size
		}
	}
	if len(fields) >= 2 {
		var mt int64
		if _, err := fmt.Sscanf(fields[1], "%o", &mt); err == nil && mt > 0 {
			f.mod = time.Unix(mt, 0)
		}
	}
	if len(fields) >= 3 {
		var mode uint32
		if _, err := fmt.Sscanf(fields[2], "%o", &mode); err == nil {
			f.mode = os.FileMode(mode) & os.ModePerm
		}
	}
	return f, true
}

// buildZFILE builds the file name block a receiver reads (lrzsz lsz.c).
func buildZFILE(f File, filesLeft int, bytesLeft int64) []byte {
	mode := uint32(f.Mode.Perm())
	if f.Mode == 0 {
		mode = 0o644
	}
	mt := f.ModTime.Unix()
	if f.ModTime.IsZero() {
		mt = 0
	}
	head := fmt.Sprintf("%s\x00%d %o %o 0 %d %d", f.Name, f.Size, mt, mode, filesLeft, bytesLeft)
	return []byte(head)
}

// ── receiving: the remote ran sz, we store what it sends ──────────────────

// runReceive answers a remote sz: ZRINIT to let it start, then ZRPOS, ZACK
// and a fresh ZRINIT per file, ending with the ZFIN handshake.
func (s *Session) runReceive(ctx context.Context) (Result, error) {
	var res Result
	timeout := s.timeout()
	rinits := 0
	for tries := 0; tries < maxTries; tries++ {
		if err := s.send(zrinitFrame(), nil); err != nil {
			return res, err
		}
		rinits++
		for {
			f, err := s.nextFrame(ctx, timeout)
			if err != nil {
				if err == errTimeout {
					break // ask again with a fresh ZRINIT
				}
				return res, err
			}
			switch f.typ {
			case zrqinit:
				// the sender is waiting for our ZRINIT; one is on the wire
				// already, just keep listening
			case zeof:
				// a repeated end-of-file: answer with ZRINIT at once
				if err := s.send(zrinitFrame(), nil); err != nil {
					return res, err
				}
			case zsinits:
				if _, _, err := s.readHeaderBlock(ctx, timeout); err != nil {
					return res, err
				}
				if err := s.send(mkframe(zack, 0), nil); err != nil {
					return res, err
				}
			case zfile:
				blob, mark, err := s.readHeaderBlock(ctx, timeout)
				if err != nil || mark != zcrcw {
					_ = s.send(mkframe(znak, 0), nil)
					continue
				}
				fn, ok := parseZFILE(blob)
				if !ok || s.save == nil {
					_ = s.send(mkframe(zskip, 0), nil)
					continue
				}
				n, err := s.receiveFile(ctx, fn, &res)
				if err != nil {
					return res, err
				}
				if n < 0 {
					// skipped: keep listening for the next file
					continue
				}
			case zfin:
				_ = s.send(mkframe(zfin, 0), nil)
				s.consumeOverAndOut(ctx)
				return res, nil
			case zdata, zack, zrpos, zskip, znak:
				// not ours to answer here: ignore
			default:
				// unknown frame: keep going, the next one will make sense
			}
		}
		if rinits >= maxTries {
			break
		}
	}
	return res, errTimeout
}

// zrinitFrame is the ZRINIT we advertise: full duplex, able to take data
// while busy, and no 32-bit CRC offer — which keeps sz (and our own frames)
// on the 16-bit CRC the rest of this package speaks.
func zrinitFrame() frame {
	f := mkframe(zrinit, 0)
	f.hdr[3] = canfdx | canovio
	return f
}

// receiveFile takes the data of one file. It returns the bytes written, or -1
// when the file was skipped.
func (s *Session) receiveFile(ctx context.Context, fn fileName, res *Result) (int64, error) {
	timeout := s.timeout()
	w, err := s.save(fn.name, fn.size, fn.mod)
	if err != nil {
		_ = s.send(mkframe(zskip, 0), nil)
		return -1, nil
	}
	defer w.Close()
	if err := s.send(mkframe(zrpos, 0), nil); err != nil {
		return 0, err
	}
	var got int64
	for {
		f, err := s.nextFrame(ctx, timeout)
		if err != nil {
			return got, err
		}
		switch f.typ {
		case zdata:
			if int64(f.pos()) != got {
				// stale frame: tell it where we are and wait for the header
				if err := s.send(mkframe(zrpos, uint32(got)), nil); err != nil {
					return got, err
				}
				continue
			}
			for {
				data, mark, err := s.readBlock(ctx, timeout, blockSize+1)
				if err != nil {
					// garbled block: ask for a retransmit from where we are
					if err := s.send(mkframe(zrpos, uint32(got)), nil); err != nil {
						return got, err
					}
					break
				}
				if len(data) > 0 {
					if _, werr := w.Write(data); werr != nil {
						return got, werr
					}
					got += int64(len(data))
					s.report(fn.name, got, fn.size)
				}
				switch mark {
				case zcrcg:
					continue
				case zcrcq:
					if err := s.send(mkframe(zack, uint32(got)), nil); err != nil {
						return got, err
					}
					continue
				case zcrcw:
					if err := s.send(mkframe(zack, uint32(got)), nil); err != nil {
						return got, err
					}
				case zcrce:
					// the frame ended and a header follows
				}
				break
			}
		case zeof:
			if int64(f.pos()) != got {
				// we are not where it thinks: ask for the missing bytes
				if err := s.send(mkframe(zrpos, uint32(got)), nil); err != nil {
					return got, err
				}
				continue
			}
			res.Files = append(res.Files, Done{Name: fn.name, Size: got})
			res.Bytes += got
			// ready for the next file (or the sender's ZFIN)
			if err := s.send(zrinitFrame(), nil); err != nil {
				return got, err
			}
			return got, nil
		case zfin:
			res.Files = append(res.Files, Done{Name: fn.name, Size: got})
			res.Bytes += got
			_ = s.send(mkframe(zfin, 0), nil)
			s.consumeOverAndOut(ctx)
			return got, nil
		case zrqinit, zrinit, zsinits, zack, zrpos, znak, zskip:
			// noise in the middle of a file: ignore
		default:
			// unknown: ignore
		}
	}
}

// ── sending: the remote ran rz, we read the files out to it ───────────────

// runSend sends the session's files to a waiting rz: ZFILE, then the data
// frames, ZEOF and ZFIN, one file after another.
func (s *Session) runSend(ctx context.Context) (Result, error) {
	var res Result
	timeout := s.timeout()
	if len(s.files) == 0 {
		return res, errors.New("zmodem: nothing to send")
	}

	// Wait for the receiver's ZRINIT (it repeats it every second).
	got := false
	for tries := 0; tries < maxTries && !got; tries++ {
		f, err := s.nextFrame(ctx, timeout)
		if err != nil {
			if err == errTimeout {
				continue
			}
			return res, err
		}
		switch f.typ {
		case zrinit:
			got = true
		case zrqinit:
			return res, errors.New("zmodem: the peer is a sender too")
		}
	}
	if !got {
		return res, errTimeout
	}

	for i := range s.files {
		n, err := s.sendFile(ctx, i, &res)
		if err != nil {
			return res, err
		}
		_ = n
	}

	// ZFIN and the peer's ZFIN, then the two O's (over and out).
	if err := s.send(mkframe(zfin, 0), nil); err != nil {
		return res, err
	}
	for tries := 0; tries < 3; tries++ {
		f, err := s.nextFrame(ctx, 2*time.Second)
		if err != nil {
			if err == errTimeout {
				continue
			}
			return res, err
		}
		if f.typ == zfin {
			break
		}
		if f.typ == zrinit {
			// it wants another file; we have none
			if err := s.send(mkframe(zfin, 0), nil); err != nil {
				return res, err
			}
		}
	}
	_ = s.write([]byte("OO"))
	return res, nil
}

// sendFile offers one file to the receiver and streams its bytes. It returns
// the bytes sent (0 when the receiver skipped the file).
func (s *Session) sendFile(ctx context.Context, idx int, res *Result) (int64, error) {
	timeout := s.timeout()
	file := s.files[idx]
	var left int64
	for _, f := range s.files[idx:] {
		left += f.Size
	}
	// A file that cannot be opened is skipped before it is ever offered: the
	// receiver is still waiting for a ZFILE and ignores a stray ZSKIP.
	rc, err := file.Open()
	if err != nil {
		_ = s.send(mkframe(zskip, 0), nil)
		return 0, nil
	}
	defer rc.Close()
	nameBlock := buildZFILE(file, len(s.files)-idx, left)
	hdr := mkframe(zfile, 0)
	hdr.hdr[3] = zcbin // binary transfer: no line-end munging

	// ZFILE, then the position the receiver wants to start at.
	var start int64
	for tries := 0; ; tries++ {
		if err := s.send(hdr, dataBlock(nameBlock, zcrcw)); err != nil {
			return 0, err
		}
		f, err := s.nextFrame(ctx, timeout)
		if err != nil {
			if err == errTimeout && tries < maxTries-1 {
				continue
			}
			return 0, err
		}
		switch f.typ {
		case zrpos:
			start = int64(f.pos())
		case zskip:
			return 0, nil
		case znak, zack, zrinit:
			if tries >= 3 {
				return 0, errAborted
			}
			continue
		case zabort, zferr, zcan, zfin:
			return 0, errAborted
		default:
			if tries >= 3 {
				return 0, errBadFrame
			}
			continue
		}
		break
	}

	defer rc.Close()
	if start > 0 {
		if _, err := io.CopyN(io.Discard, rc, start); err != nil && err != io.EOF {
			return 0, err
		}
	}

	pos := start
	buf := make([]byte, blockSize)
	for {
		var chunks [][]byte
		eof := false
		for len(chunks) < chunksFrame {
			n, rerr := io.ReadFull(rc, buf)
			if n > 0 {
				c := make([]byte, n)
				copy(c, buf[:n])
				chunks = append(chunks, c)
			}
			if rerr == io.EOF || rerr == io.ErrUnexpectedEOF {
				eof = true
				break
			}
			if rerr != nil {
				return pos - start, rerr
			}
			if n == 0 {
				eof = true
				break
			}
		}
		if len(chunks) > 0 {
			out := binHeader(mkframe(zdata, uint32(pos)))
			for i, c := range chunks {
				end := byte(zcrcg)
				if i == len(chunks)-1 {
					end = zcrcw // the frame asks to be acknowledged
				}
				out = append(out, dataBlock(c, end)...)
				pos += int64(len(c))
			}
			if err := s.write(out); err != nil {
				return pos - start, err
			}
			s.report(file.Name, pos, file.Size)
			for tries := 0; ; tries++ {
				f, err := s.nextFrame(ctx, timeout)
				if err != nil {
					if err == errTimeout && tries < maxTries-1 {
						continue
					}
					return pos - start, err
				}
				if f.typ == zack {
					break
				}
				switch f.typ {
				case zcan, zabort, zferr:
					return pos - start, errAborted
				case zrpos:
					if int64(f.pos()) != pos {
						// It wants bytes we no longer hold.
						return pos - start, errBadFrame
					}
				}
			}
		}
		if eof {
			break
		}
	}

	// ZEOF, then wait for the receiver's next move: a fresh ZRINIT (more
	// files) or the ZFIN that ends the session.
	if err := s.send(mkframe(zeof, uint32(pos)), nil); err != nil {
		return pos - start, err
	}
	for tries := 0; ; tries++ {
		f, err := s.nextFrame(ctx, timeout)
		if err != nil {
			if err == errTimeout && tries < maxTries-1 {
				continue
			}
			return pos - start, err
		}
		switch f.typ {
		case zrinit, zfin:
			res.Files = append(res.Files, Done{Name: file.Name, Size: pos})
			res.Bytes += pos
			return pos - start, nil
		case zcan, zabort, zferr:
			return pos - start, errAborted
		}
	}
}
