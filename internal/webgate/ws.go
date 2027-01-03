package webgate

import (
	"bufio"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"

	"github.com/nonex-code/hufu-ssh/internal/wire"
)

// wsGUID is the constant RFC 6455 section 1.3 appends to Sec-WebSocket-Key
// before hashing it for Sec-WebSocket-Accept.
const wsGUID = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"

// WebSocket opcodes (RFC 6455 section 5.2).
const (
	wsOpContinuation = 0x0
	wsOpText         = 0x1
	wsOpBinary       = 0x2
	wsOpClose        = 0x8
	wsOpPing         = 0x9
	wsOpPong         = 0xA
)

// WebSocket close codes (RFC 6455 section 7.4.1).
const (
	wsCloseNormal        = 1000
	wsCloseProtocolError = 1002
	wsCloseTooBig        = 1009
	wsCloseInternalError = 1011
)

// maxMessageBytes bounds one reassembled WebSocket message. A mux frame is one
// NDJSON line and wire refuses a line over wire.MaxLineBytes (8 MiB); the
// WebSocket layer allows a little more so the protocol layer makes the call
// and answers with its own error instead of the transport cutting the
// connection first. A message over this limit is refused with 1009.
const maxMessageBytes = wire.MaxLineBytes + 64<<10

// wsAccept computes Sec-WebSocket-Accept for a Sec-WebSocket-Key
// (RFC 6455 section 4.2.2).
func wsAccept(key string) string {
	sum := sha1.Sum([]byte(key + wsGUID))
	return base64.StdEncoding.EncodeToString(sum[:])
}

// isWebSocketUpgrade reports whether r asks for a WebSocket upgrade, without
// judging the version or the key: it is the routing test that tells "this is
// a WebSocket client" from "this is a browser that opened /mux by accident".
func isWebSocketUpgrade(r *http.Request) bool {
	return headerHasToken(r.Header, "Connection", "upgrade") &&
		strings.EqualFold(strings.TrimSpace(r.Header.Get("Upgrade")), "websocket")
}

// headerHasToken reports whether a comma-separated header (Connection:
// keep-alive, Upgrade) carries one token, case-insensitively.
func headerHasToken(h http.Header, name, token string) bool {
	for _, v := range h.Values(name) {
		for _, part := range strings.Split(v, ",") {
			if strings.EqualFold(strings.TrimSpace(part), token) {
				return true
			}
		}
	}
	return false
}

// upgradeWebSocket validates the RFC 6455 opening handshake, hijacks the
// connection and writes the 101 answer. On a refusal it has already written
// the HTTP error response and returns the reason for the log.
func upgradeWebSocket(w http.ResponseWriter, r *http.Request) (*wsConn, error) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		http.Error(w, "websocket upgrade requires GET", http.StatusMethodNotAllowed)
		return nil, fmt.Errorf("method %s", r.Method)
	}
	if !isWebSocketUpgrade(r) {
		http.Error(w, "websocket upgrade required", http.StatusBadRequest)
		return nil, errors.New("missing Upgrade: websocket / Connection: Upgrade")
	}
	if strings.TrimSpace(r.Header.Get("Sec-WebSocket-Version")) != "13" {
		w.Header().Set("Sec-WebSocket-Version", "13")
		http.Error(w, "unsupported websocket version", http.StatusUpgradeRequired)
		return nil, errors.New("unsupported Sec-WebSocket-Version")
	}
	key := strings.TrimSpace(r.Header.Get("Sec-WebSocket-Key"))
	if raw, err := base64.StdEncoding.DecodeString(key); err != nil || len(raw) != 16 {
		http.Error(w, "bad Sec-WebSocket-Key", http.StatusBadRequest)
		return nil, errors.New("bad Sec-WebSocket-Key")
	}
	hj, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "websocket upgrade is not available on this connection", http.StatusInternalServerError)
		return nil, errors.New("response writer cannot hijack")
	}
	conn, brw, err := hj.Hijack()
	if err != nil {
		return nil, fmt.Errorf("hijack: %w", err)
	}
	_, err = brw.WriteString("HTTP/1.1 101 Switching Protocols\r\n" +
		"Upgrade: websocket\r\n" +
		"Connection: Upgrade\r\n" +
		"Sec-WebSocket-Accept: " + wsAccept(key) + "\r\n\r\n")
	if err == nil {
		err = brw.Flush()
	}
	if err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("write 101: %w", err)
	}
	// brw.Reader may already hold bytes the client sent right behind the
	// handshake; the frame reader must read through it, not from conn.
	return &wsConn{conn: conn, br: brw.Reader}, nil
}

// wsConn is one accepted WebSocket connection: the server side of RFC 6455,
// hand-written on the standard library. No extension is negotiated (rsv bits
// must be zero), no compression, client frames must be masked (section 5.1),
// server frames are never masked.
//
// It is safe for one goroutine reading messages while another writes data
// frames: every write goes through wmu, and control frames the reader answers
// (pong, close) are written under the same lock.
type wsConn struct {
	conn net.Conn
	br   *bufio.Reader

	wmu       sync.Mutex
	sentClose bool
	writeErr  error
}

// Close closes the underlying connection.
func (c *wsConn) Close() error { return c.conn.Close() }

// writeFrameLocked writes one unmasked frame; the caller holds wmu.
func (c *wsConn) writeFrameLocked(opcode byte, payload []byte) error {
	if c.writeErr != nil {
		return c.writeErr
	}
	var hdr [10]byte
	hdr[0] = 0x80 | opcode // FIN is always set: this server never fragments
	n := 2
	switch l := len(payload); {
	case l < 126:
		hdr[1] = byte(l)
	case l <= 0xffff:
		hdr[1] = 126
		binary.BigEndian.PutUint16(hdr[2:4], uint16(l))
		n = 4
	default:
		hdr[1] = 127
		binary.BigEndian.PutUint64(hdr[2:10], uint64(l))
		n = 10
	}
	bufs := net.Buffers{hdr[:n]}
	if len(payload) > 0 {
		bufs = append(bufs, payload)
	}
	if _, err := bufs.WriteTo(c.conn); err != nil {
		c.writeErr = err
		return err
	}
	return nil
}

// writeBinary sends the bytes as one binary message. Nothing is sent after a
// close frame has gone out.
func (c *wsConn) writeBinary(payload []byte) error {
	if len(payload) == 0 {
		return nil
	}
	c.wmu.Lock()
	defer c.wmu.Unlock()
	if c.writeErr != nil {
		return c.writeErr
	}
	if c.sentClose {
		return net.ErrClosed
	}
	return c.writeFrameLocked(wsOpBinary, payload)
}

// writeControl sends one control frame (pong, or any control opcode).
func (c *wsConn) writeControl(opcode byte, payload []byte) error {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	if c.writeErr != nil {
		return c.writeErr
	}
	if c.sentClose && opcode != wsOpClose {
		return net.ErrClosed
	}
	return c.writeFrameLocked(opcode, payload)
}

// writeClose sends the one close frame this direction may send (RFC 6455
// section 5.5.1); a second call is a no-op.
func (c *wsConn) writeClose(code uint16, reason string) error {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	if c.sentClose {
		return nil
	}
	c.sentClose = true
	if c.writeErr != nil {
		return c.writeErr
	}
	if len(reason) > 123 {
		reason = reason[:123]
	}
	payload := make([]byte, 2+len(reason))
	binary.BigEndian.PutUint16(payload[:2], code)
	copy(payload[2:], reason)
	return c.writeFrameLocked(wsOpClose, payload)
}

// errWSClosed reports that the peer sent a close frame: the reader answered
// with its own close already, and the connection is done.
var errWSClosed = errors.New("webgate: websocket closed by peer")

// wsProtoError is a violation of RFC 6455 framing. code is the close code to
// send before dropping the connection (1002 for a protocol error, 1009 for a
// message that is too large).
type wsProtoError struct {
	code uint16
	msg  string
}

func (e *wsProtoError) Error() string { return "webgate: websocket protocol error: " + e.msg }

func validWSOpcode(op byte) bool {
	switch op {
	case wsOpContinuation, wsOpText, wsOpBinary, wsOpClose, wsOpPing, wsOpPong:
		return true
	}
	return false
}

// validWSCloseCode reports whether a close code received from a client may be
// echoed (RFC 6455 section 7.4: 1004, 1005, 1006 and 1015 are not sent on the
// wire; 1000-1003, 1007-1014 and 3000-4999 are).
func validWSCloseCode(code uint16) bool {
	switch {
	case code >= 1000 && code <= 1003:
		return true
	case code >= 1007 && code <= 1014:
		return true
	case code >= 3000 && code <= 4999:
		return true
	}
	return false
}

// readMessage returns the next complete data message: its opcode (wsOpText or
// wsOpBinary) and its payload, with fragmentation reassembled.
//
// Control frames are handled on the way, as RFC 6455 section 5.4 requires
// they may be interleaved between fragments: a ping is answered with a pong
// carrying the same payload, a pong is ignored, and a close is answered with
// a close frame and reported as errWSClosed. A framing violation is reported
// as *wsProtoError after the matching close frame has been sent.
func (c *wsConn) readMessage() (byte, []byte, error) {
	var (
		msgOp  byte
		buf    []byte
		inFrag bool
	)
	fail := func(code uint16, msg string) (byte, []byte, error) {
		pe := &wsProtoError{code: code, msg: msg}
		_ = c.writeClose(code, msg)
		return 0, nil, pe
	}
	for {
		fin, op, payload, err := c.readFrame()
		if err != nil {
			var pe *wsProtoError
			if errors.As(err, &pe) {
				_ = c.writeClose(pe.code, pe.msg)
			}
			return 0, nil, err
		}
		if op >= 0x8 {
			switch op {
			case wsOpPing:
				if werr := c.writeControl(wsOpPong, payload); werr != nil {
					return 0, nil, werr
				}
			case wsOpPong:
				// Unsolicited pongs are allowed; this server sends no pings.
			case wsOpClose:
				if !c.handleClose(payload) {
					_ = c.writeClose(wsCloseProtocolError, "invalid close frame")
					return 0, nil, errWSClosed
				}
				return 0, nil, errWSClosed
			}
			continue
		}
		switch op {
		case wsOpText, wsOpBinary:
			if inFrag {
				return fail(wsCloseProtocolError, "data frame in the middle of a fragmented message")
			}
			if fin {
				return op, payload, nil
			}
			inFrag, msgOp, buf = true, op, payload
		case wsOpContinuation:
			if !inFrag {
				return fail(wsCloseProtocolError, "continuation frame without a first fragment")
			}
			buf = append(buf, payload...)
			if len(buf) > maxMessageBytes {
				return fail(wsCloseTooBig, "message too large")
			}
			if fin {
				return msgOp, buf, nil
			}
		}
	}
}

// handleClose answers a received close frame with the echoed code and reports
// whether the close payload was well formed (0 bytes, or 2+ bytes with a
// valid code: RFC 6455 section 5.5.1).
func (c *wsConn) handleClose(payload []byte) bool {
	switch {
	case len(payload) == 0:
		_ = c.writeClose(wsCloseNormal, "")
		return true
	case len(payload) == 1:
		return false
	default:
		code := binary.BigEndian.Uint16(payload[:2])
		if !validWSCloseCode(code) {
			return false
		}
		_ = c.writeClose(code, "")
		return true
	}
}

// readFrame reads one frame: client frames must be masked and are unmasked
// here; rsv bits must be zero (no extension was negotiated); control frames
// must be final and carry at most 125 bytes.
func (c *wsConn) readFrame() (fin bool, opcode byte, payload []byte, err error) {
	var hdr [2]byte
	if _, err := io.ReadFull(c.br, hdr[:]); err != nil {
		return false, 0, nil, err
	}
	fin = hdr[0]&0x80 != 0
	if hdr[0]&0x70 != 0 {
		return false, 0, nil, &wsProtoError{wsCloseProtocolError, "reserved bits set with no extension negotiated"}
	}
	opcode = hdr[0] & 0x0f
	if !validWSOpcode(opcode) {
		return false, 0, nil, &wsProtoError{wsCloseProtocolError, fmt.Sprintf("reserved opcode 0x%x", opcode)}
	}
	if hdr[1]&0x80 == 0 {
		return false, 0, nil, &wsProtoError{wsCloseProtocolError, "client frame is not masked"}
	}
	length := uint64(hdr[1] & 0x7f)
	switch length {
	case 126:
		var b [2]byte
		if _, err := io.ReadFull(c.br, b[:]); err != nil {
			return false, 0, nil, err
		}
		length = uint64(binary.BigEndian.Uint16(b[:]))
	case 127:
		var b [8]byte
		if _, err := io.ReadFull(c.br, b[:]); err != nil {
			return false, 0, nil, err
		}
		length = binary.BigEndian.Uint64(b[:])
		if length>>63 != 0 {
			return false, 0, nil, &wsProtoError{wsCloseProtocolError, "invalid 64-bit payload length"}
		}
	}
	if opcode >= 0x8 {
		if !fin {
			return false, 0, nil, &wsProtoError{wsCloseProtocolError, "fragmented control frame"}
		}
		if length > 125 {
			return false, 0, nil, &wsProtoError{wsCloseProtocolError, "control frame payload over 125 bytes"}
		}
	}
	if length > maxMessageBytes {
		return false, 0, nil, &wsProtoError{wsCloseTooBig, "message too large"}
	}
	var mask [4]byte
	if _, err := io.ReadFull(c.br, mask[:]); err != nil {
		return false, 0, nil, err
	}
	payload = make([]byte, length)
	if _, err := io.ReadFull(c.br, payload); err != nil {
		return false, 0, nil, err
	}
	for i := range payload {
		payload[i] ^= mask[i%4]
	}
	return fin, opcode, payload, nil
}
