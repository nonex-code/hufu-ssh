package webgate

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"testing"
	"time"
)

// memConn is a net.Conn over an in-memory input and output buffer: the frame
// tests feed it the bytes a client would send and inspect what the server
// wrote.
type memConn struct {
	in  *bytes.Reader
	out bytes.Buffer
}

func (m *memConn) Read(p []byte) (int, error)  { return m.in.Read(p) }
func (m *memConn) Write(p []byte) (int, error) { return m.out.Write(p) }
func (m *memConn) Close() error                { return nil }
func (m *memConn) LocalAddr() net.Addr         { return memAddr("mem") }
func (m *memConn) RemoteAddr() net.Addr        { return memAddr("mem") }

func (m *memConn) SetDeadline(time.Time) error      { return nil }
func (m *memConn) SetReadDeadline(time.Time) error  { return nil }
func (m *memConn) SetWriteDeadline(time.Time) error { return nil }

type memAddr string

func (a memAddr) Network() string { return "mem" }
func (a memAddr) String() string  { return string(a) }

// newFrameConn returns a server-side wsConn whose input is the given bytes and
// whose output is captured for inspection.
func newFrameConn(input []byte) (*wsConn, *memConn) {
	mc := &memConn{in: bytes.NewReader(input)}
	return &wsConn{conn: mc, br: bufio.NewReader(mc)}, mc
}

// clientFrame builds one frame as RFC 6455 requires a client to send it:
// masked with a 4-byte key.
func clientFrame(fin bool, opcode byte, payload []byte, mask [4]byte) []byte {
	var b []byte
	b0 := opcode
	if fin {
		b0 |= 0x80
	}
	b = append(b, b0)
	switch n := len(payload); {
	case n < 126:
		b = append(b, 0x80|byte(n))
	case n <= 0xffff:
		b = append(b, 0x80|126, byte(n>>8), byte(n))
	default:
		b = append(b, 0x80|127)
		var l [8]byte
		binary.BigEndian.PutUint64(l[:], uint64(n))
		b = append(b, l[:]...)
	}
	b = append(b, mask[:]...)
	for i, c := range payload {
		b = append(b, c^mask[i%4])
	}
	return b
}

var testMask = [4]byte{0x37, 0xfa, 0x21, 0x3d}

// serverFrame is one frame parsed back out of what the server wrote.
type serverFrame struct {
	fin     bool
	opcode  byte
	payload []byte
}

// parseServerFrames parses the server's output. A server frame must never be
// masked (RFC 6455 section 5.1), which is asserted here.
func parseServerFrames(t *testing.T, raw []byte) []serverFrame {
	t.Helper()
	r := bytes.NewReader(raw)
	var out []serverFrame
	for r.Len() > 0 {
		var hdr [2]byte
		if _, err := io.ReadFull(r, hdr[:]); err != nil {
			t.Fatalf("server output: short header: %v", err)
		}
		f := serverFrame{fin: hdr[0]&0x80 != 0, opcode: hdr[0] & 0x0f}
		if hdr[0]&0x70 != 0 {
			t.Fatalf("server set rsv bits: %#x", hdr[0])
		}
		if hdr[1]&0x80 != 0 {
			t.Fatalf("server frame must not be masked: header %#x", hdr[1])
		}
		n := uint64(hdr[1] & 0x7f)
		switch n {
		case 126:
			var b [2]byte
			if _, err := io.ReadFull(r, b[:]); err != nil {
				t.Fatalf("server output: short 16-bit length: %v", err)
			}
			n = uint64(binary.BigEndian.Uint16(b[:]))
		case 127:
			var b [8]byte
			if _, err := io.ReadFull(r, b[:]); err != nil {
				t.Fatalf("server output: short 64-bit length: %v", err)
			}
			n = binary.BigEndian.Uint64(b[:])
		}
		f.payload = make([]byte, n)
		if _, err := io.ReadFull(r, f.payload); err != nil {
			t.Fatalf("server output: short payload: %v", err)
		}
		out = append(out, f)
	}
	return out
}

// TestWSAcceptMatchesRFCExample checks Sec-WebSocket-Accept against the worked
// example of RFC 6455 section 1.3.
func TestWSAcceptMatchesRFCExample(t *testing.T) {
	if got, want := wsAccept("dGhlIHNhbXBsZSBub25jZQ=="), "s3pPLMBiTxaQ9kYGzzhZRbK+xOo="; got != want {
		t.Fatalf("wsAccept = %q, want %q", got, want)
	}
}

// One message per frame: text, a 200-byte binary (16-bit length), and a
// 70000-byte binary (64-bit length) all arrive whole and unmasked correctly.
func TestWSReadMessages(t *testing.T) {
	big := bytes.Repeat([]byte("x"), 70000)
	mid := bytes.Repeat([]byte("y"), 200)
	var in []byte
	in = append(in, clientFrame(true, wsOpText, []byte("hello"), testMask)...)
	in = append(in, clientFrame(true, wsOpBinary, mid, testMask)...)
	in = append(in, clientFrame(true, wsOpBinary, big, testMask)...)

	ws, mc := newFrameConn(in)
	if op, data, err := ws.readMessage(); err != nil || op != wsOpText || string(data) != "hello" {
		t.Fatalf("first message = op %#x %q err %v", op, data, err)
	}
	if op, data, err := ws.readMessage(); err != nil || op != wsOpBinary || !bytes.Equal(data, mid) {
		t.Fatalf("second message = op %#x len %d err %v", op, len(data), err)
	}
	if op, data, err := ws.readMessage(); err != nil || op != wsOpBinary || !bytes.Equal(data, big) {
		t.Fatalf("third message = op %#x len %d err %v", op, len(data), err)
	}
	if mc.out.Len() != 0 {
		t.Fatalf("reading data messages wrote %d bytes", mc.out.Len())
	}
}

// Fragments are reassembled into one message, and a ping interleaved between
// them is answered with a pong carrying the same payload (RFC 6455 5.4).
func TestWSReadFragmentedMessageAndPing(t *testing.T) {
	var in []byte
	in = append(in, clientFrame(false, wsOpText, []byte("he"), testMask)...)
	in = append(in, clientFrame(true, wsOpPing, []byte("ping-1"), testMask)...)
	in = append(in, clientFrame(false, wsOpContinuation, []byte("ll"), testMask)...)
	in = append(in, clientFrame(true, wsOpContinuation, []byte("o"), testMask)...)
	// An unsolicited pong is legal and ignored.
	in = append(in, clientFrame(true, wsOpPong, []byte("ignored"), testMask)...)

	ws, mc := newFrameConn(in)
	op, data, err := ws.readMessage()
	if err != nil || op != wsOpText || string(data) != "hello" {
		t.Fatalf("message = op %#x %q err %v, want text \"hello\"", op, data, err)
	}
	frames := parseServerFrames(t, mc.out.Bytes())
	if len(frames) != 1 || frames[0].opcode != wsOpPong || string(frames[0].payload) != "ping-1" {
		t.Fatalf("server wrote %+v, want one pong carrying \"ping-1\"", frames)
	}
}

// A close frame is answered with a close frame echoing the code, and
// readMessage reports errWSClosed.
func TestWSCloseEchoAndSingleClose(t *testing.T) {
	payload := make([]byte, 2)
	binary.BigEndian.PutUint16(payload, 1001)
	ws, mc := newFrameConn(clientFrame(true, wsOpClose, payload, testMask))
	if _, _, err := ws.readMessage(); !errors.Is(err, errWSClosed) {
		t.Fatalf("readMessage after close = %v, want errWSClosed", err)
	}
	frames := parseServerFrames(t, mc.out.Bytes())
	if len(frames) != 1 || frames[0].opcode != wsOpClose || len(frames[0].payload) != 2 {
		t.Fatalf("server wrote %+v, want one close frame", frames)
	}
	if code := binary.BigEndian.Uint16(frames[0].payload); code != 1001 {
		t.Fatalf("echoed close code = %d, want 1001", code)
	}

	// An empty close has no code; the answer still carries one.
	ws2, mc2 := newFrameConn(clientFrame(true, wsOpClose, nil, testMask))
	if _, _, err := ws2.readMessage(); !errors.Is(err, errWSClosed) {
		t.Fatalf("readMessage after empty close = %v, want errWSClosed", err)
	}
	frames = parseServerFrames(t, mc2.out.Bytes())
	if len(frames) != 1 || frames[0].opcode != wsOpClose {
		t.Fatalf("server wrote %+v, want one close frame", frames)
	}
	if code := binary.BigEndian.Uint16(frames[0].payload); code != wsCloseNormal {
		t.Fatalf("close code for an empty close = %d, want %d", code, wsCloseNormal)
	}

	// A second writeClose is a no-op: one close frame per direction.
	ws3, mc3 := newFrameConn(nil)
	if err := ws3.writeClose(wsCloseNormal, ""); err != nil {
		t.Fatalf("writeClose: %v", err)
	}
	if err := ws3.writeClose(wsCloseProtocolError, "again"); err != nil {
		t.Fatalf("second writeClose: %v", err)
	}
	if frames := parseServerFrames(t, mc3.out.Bytes()); len(frames) != 1 {
		t.Fatalf("server wrote %d close frames, want 1", len(frames))
	}
}

// Server frames pick the right length encoding: 7-bit, 16-bit and 64-bit.
func TestWSWriteFrameLengths(t *testing.T) {
	ws, mc := newFrameConn(nil)
	small := []byte("hello")
	mid := bytes.Repeat([]byte("m"), 200)
	big := bytes.Repeat([]byte("b"), 70000)
	for _, p := range [][]byte{small, mid, big} {
		if err := ws.writeBinary(p); err != nil {
			t.Fatalf("writeBinary(len %d): %v", len(p), err)
		}
	}
	frames := parseServerFrames(t, mc.out.Bytes())
	if len(frames) != 3 {
		t.Fatalf("server wrote %d frames, want 3", len(frames))
	}
	for i, want := range [][]byte{small, mid, big} {
		f := frames[i]
		if !f.fin || f.opcode != wsOpBinary || !bytes.Equal(f.payload, want) {
			t.Fatalf("frame %d = fin:%v op:%#x len %d, want a binary frame of %d bytes", i, f.fin, f.opcode, len(f.payload), len(want))
		}
	}
	// Check the length field on the wire: the 200-byte frame uses the 16-bit
	// form (126), the 70000-byte frame the 64-bit form (127). The 5-byte frame
	// takes 2+5 bytes, the 200-byte frame 2+2+200.
	raw := mc.out.Bytes()
	if raw[7] != 0x82 || raw[7+1] != 126 {
		t.Fatalf("200-byte frame header = %#x %#x, want 0x82 126", raw[7], raw[7+1])
	}
	if raw[7+2] != 0x00 || raw[7+3] != 0xc8 {
		t.Fatalf("200-byte frame 16-bit length = %#x %#x, want 0x00 0xc8", raw[7+2], raw[7+3])
	}
	bigOff := 7 + 2 + 2 + 200
	if raw[bigOff] != 0x82 || raw[bigOff+1] != 127 {
		t.Fatalf("70000-byte frame header = %#x %#x, want 0x82 127", raw[bigOff], raw[bigOff+1])
	}
}

// Framing violations are refused with the right close code before any data is
// handed to the bridge: 1002 for a protocol error, 1009 for a message over the
// limit.
func TestWSProtocolErrors(t *testing.T) {
	masked := func(fin bool, opcode byte, payload []byte) []byte {
		return clientFrame(fin, opcode, payload, testMask)
	}
	// A frame with no mask bit: client frames must be masked (RFC 6455 5.1).
	unmasked := []byte{0x81, 0x02, 'h', 'i'}
	// First fragment, then an illegal second data frame.
	twoFragments := append(masked(false, wsOpText, []byte("a")), masked(true, wsOpText, []byte("b"))...)
	// A 64-bit length claiming more than maxMessageBytes (nothing follows it:
	// the length check must reject before reading a payload).
	var huge []byte
	huge = append(huge, 0x82, 0x80|127)
	var l [8]byte
	binary.BigEndian.PutUint64(l[:], uint64(maxMessageBytes)+1)
	huge = append(huge, l[:]...)

	cases := []struct {
		name string
		in   []byte
		code uint16
	}{
		{"unmasked client frame", unmasked, wsCloseProtocolError},
		{"rsv bit set", append([]byte{0xc1, 0x80}, 0, 0, 0, 0), wsCloseProtocolError},
		{"reserved opcode", append([]byte{0x83, 0x80}, 0, 0, 0, 0), wsCloseProtocolError},
		{"fragmented ping", masked(false, wsOpPing, []byte("p")), wsCloseProtocolError},
		{"control frame over 125 bytes", masked(true, wsOpPing, bytes.Repeat([]byte("p"), 126)), wsCloseProtocolError},
		{"continuation without first fragment", masked(true, wsOpContinuation, []byte("x")), wsCloseProtocolError},
		{"data frame inside a fragmented message", twoFragments, wsCloseProtocolError},
		{"message over the limit", huge, wsCloseTooBig},
		{"invalid close payload of one byte", masked(true, wsOpClose, []byte{0x03}), wsCloseProtocolError},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ws, mc := newFrameConn(tc.in)
			_, _, err := ws.readMessage()
			if err == nil {
				t.Fatal("readMessage accepted a malformed frame")
			}
			frames := parseServerFrames(t, mc.out.Bytes())
			if len(frames) != 1 || frames[0].opcode != wsOpClose || len(frames[0].payload) < 2 {
				t.Fatalf("server wrote %+v, want one close frame", frames)
			}
			if code := binary.BigEndian.Uint16(frames[0].payload); code != tc.code {
				t.Fatalf("close code = %d, want %d", code, tc.code)
			}
		})
	}
}
