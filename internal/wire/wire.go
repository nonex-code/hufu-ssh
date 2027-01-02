// Package wire defines the NDJSON frame format of the server/client mode
// (C/S) of hufu-ssh and the two rules that go with it: which path a
// connection is on, and how the protocol version is negotiated.
//
// It carries no behaviour: no network, no TLS, no capability checks. The seven
// device capabilities (read, exec, session, forward, approve, audit, admin)
// and the human-only rule live in internal/serverauth; the audit record lives
// in internal/daemon; the request and response bodies are internal/proto's
// proto.Request and proto.Response, used verbatim (never re-declared here).
//
// # One frame per line
//
// Every frame is one line of compact JSON, UTF-8, terminated by '\n'. A line
// holds at most MaxLineBytes bytes of JSON (not counting the newline); a
// reader refuses a longer line instead of buffering it, and an encoder refuses
// to produce one. There is no multi-line JSON, no length prefix and no nesting
// of frames.
//
// # The frame shapes
//
// A line's shape is decided by its fields, not by a "type" tag — that is what
// lets an old peer skip what it does not know. Recognition order (Classify):
//
//	hello        op="hello" and no "ok"        the client's first frame on the mux path
//	hello_ack    op="hello" and "ok" present   the server's answer (ServerInfo inline)
//	closed       sub!="" and "closed" present  a subscription or stream ended
//	event        sub!="" and topic!=""         a subscription event {"sub","topic","event"}
//	stream       "stream" present              one chunk of output or progress
//	response     done=true                     {"id","done":true,"resp":<proto.Response>}
//	request      id!=""                        {"id","op",...} — proto.Request flattened
//	legacy       none of the above             proto 1: no hello and no id
//
// # Two paths
//
// A connection's first frame decides the path (PathFor):
//
//	mux     hello, or any frame carrying an id — protocol 2: hello, request ids,
//	        streams and subscriptions may share one connection.
//	legacy  anything else — protocol 1: one JSON request in, one JSON response
//	        out, no ids, no streams. The server allows this only on the local
//	        IPC endpoint and treats it as proto 1 - check LegacyAllowed before accepting one.
//
// # Version negotiation
//
// Only the hello frame carries a version; there is no per-request version
// field. Negotiate applies one rule — min_proto <= client <= server — and
// returns the version both sides use, which is min(client, server) so that a
// client newer than the server quietly speaks the server's version. A client
// older than min_proto (or a proto of 0/absent, read as 1) is refused with
// proto.ErrUnsupported. The server's answer is authoritative, and the same
// ServerInfo structure answers the server_info request.
//
// # Additive by construction
//
// Decoders ignore unknown fields and encoders never invent one. New fields,
// new stream values and new topics are therefore backward compatible; renaming
// or removing a field is not.
package wire

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// Errors a frame reader returns besides io.EOF and transport errors.
var (
	// ErrLineTooLong: the next line is longer than the reader's limit. The
	// remainder of the line cannot be located any more, so the caller MUST
	// close the connection instead of reading on.
	ErrLineTooLong = errors.New("wire: line exceeds the limit")
	// ErrIncompleteLine: EOF arrived in the middle of a line (no trailing
	// newline). The partial line is discarded and the connection is over.
	ErrIncompleteLine = errors.New("wire: incomplete line at EOF")
	// ErrMalformed: the line is not a JSON object, or a field of the shape its
	// other fields claim it to be could not be decoded.
	ErrMalformed = errors.New("wire: malformed frame")
)

// Kind is the shape of one line. It is derived when a line is decoded; it is
// not transmitted.
type Kind string

// The frame kinds, in recognition order.
const (
	KindHello    Kind = "hello"
	KindHelloAck Kind = "hello_ack"
	KindClosed   Kind = "closed"
	KindEvent    Kind = "event"
	KindStream   Kind = "stream"
	KindResponse Kind = "response"
	KindRequest  Kind = "request"
	KindLegacy   Kind = "legacy"
)

// Request is a mux-path request: {"id":"c17","op":"exec","host":"web1",...}.
// The id is chosen by the client and unique on its connection; every answer
// carries it back. The body is proto.Request flattened, unchanged.
type Request struct {
	ID string `json:"id"`
	proto.Request
}

// Response is the answer to exactly one request:
// {"id":"c17","done":true,"resp":{...proto.Response...}}. Encode always writes
// done:true. A request whose output is a stream ends with its response; the
// stream frames in between carry its id.
type Response struct {
	ID   string         `json:"id"`
	Done bool           `json:"done"`
	Resp proto.Response `json:"resp"`
}

// Stream is one chunk of a stream. ID names the request that asked for it
// (a transfer's xfer stream); Sub names the object the stream belongs to (a
// session id, a job id). Seq is monotonic per stream; Gap, when non-zero, is
// the number of bytes the sender dropped before this chunk — a receiver must
// show the hole rather than splice the output silently.
//
// Data is the payload as JSON: a base64 JSON string for session.out and xfer
// bytes, an object for job.row/job.step/job.done and the copilot streams.
// session.closed carries Reason and no Data.
type Stream struct {
	ID     string          `json:"id,omitempty"`
	Sub    string          `json:"sub,omitempty"`
	Stream string          `json:"stream"`
	Seq    int64           `json:"seq"`
	Gap    int64           `json:"gap,omitempty"`
	Data   json.RawMessage `json:"data,omitempty"`
	Reason string          `json:"reason,omitempty"`
}

// Event is one subscription event: {"sub":"sub-1","topic":"audit","event":{...}}.
// Event is the payload as JSON, shaped by the topic's owner; Seq/epoch live
// inside the payload, not on the envelope.
type Event struct {
	Sub   string          `json:"sub"`
	Topic string          `json:"topic"`
	Event json.RawMessage `json:"event"`
}

// Closed ends a subscription or a stream: {"sub":"sub-1","closed":true}.
// Encode always writes closed:true. There is no "done" on streams or
// subscriptions — done belongs to request responses only.
type Closed struct {
	Sub    string `json:"sub"`
	Closed bool   `json:"closed"`
}

// Frame is one decoded line. Kind says which of the pointer fields is set;
// Raw keeps the line as it arrived (the legacy path unmarshals it into
// proto.Request or proto.Response itself).
type Frame struct {
	Kind     Kind
	Raw      json.RawMessage
	Hello    *Hello
	HelloAck *HelloAck
	Request  *Request
	Response *Response
	Stream   *Stream
	Event    *Event
	Closed   *Closed
}

// DecodeLine decodes one line (with or without its trailing newline). An empty
// line is ErrMalformed here; Reader.Next skips blank lines instead.
func DecodeLine(line []byte) (*Frame, error) {
	line = bytes.TrimSpace(line)
	if len(line) == 0 || line[0] != '{' {
		return nil, ErrMalformed
	}
	kind, err := classify(line)
	if err != nil {
		return nil, err
	}
	f := &Frame{Kind: kind, Raw: append(json.RawMessage(nil), line...)}
	var target any
	switch kind {
	case KindHello:
		f.Hello = &Hello{}
		target = f.Hello
	case KindHelloAck:
		f.HelloAck = &HelloAck{}
		target = f.HelloAck
	case KindRequest:
		f.Request = &Request{}
		target = f.Request
	case KindResponse:
		f.Response = &Response{}
		target = f.Response
	case KindStream:
		f.Stream = &Stream{}
		target = f.Stream
	case KindEvent:
		f.Event = &Event{}
		target = f.Event
	case KindClosed:
		f.Closed = &Closed{}
		target = f.Closed
	case KindLegacy:
		return f, nil
	}
	if err := json.Unmarshal(line, target); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrMalformed, err)
	}
	return f, nil
}

// header is the set of fields that decide a line's shape. Pointers where
// "absent" and "false" must be told apart.
type header struct {
	Op     string `json:"op"`
	ID     string `json:"id"`
	Sub    string `json:"sub"`
	Topic  string `json:"topic"`
	Stream string `json:"stream"`
	Done   *bool  `json:"done"`
	Closed *bool  `json:"closed"`
	OK     *bool  `json:"ok"`
}

// classify names the shape of a line. See the package comment for the order
// and why it is what it is.
func classify(line []byte) (Kind, error) {
	var h header
	if err := json.Unmarshal(line, &h); err != nil {
		return "", fmt.Errorf("%w: %v", ErrMalformed, err)
	}
	switch {
	case h.Op == OpHello && h.OK != nil:
		return KindHelloAck, nil
	case h.Op == OpHello:
		return KindHello, nil
	case h.Sub != "" && h.Closed != nil:
		return KindClosed, nil
	case h.Sub != "" && h.Topic != "":
		return KindEvent, nil
	case h.Stream != "":
		return KindStream, nil
	case h.Done != nil && *h.Done:
		return KindResponse, nil
	case h.ID != "":
		return KindRequest, nil
	default:
		return KindLegacy, nil
	}
}

// Encode writes one frame as a single NDJSON line: compact JSON, no HTML
// escaping, trailing '\n'. A frame whose line would exceed MaxLineBytes is
// refused with ErrLineTooLong before any byte is written.
//
// Kind may be left empty when exactly one payload field is set; otherwise it
// must name the field that is set. Response.Done and Closed.Closed are forced
// to true.
func Encode(w io.Writer, f *Frame) error {
	if f == nil {
		return ErrMalformed
	}
	v, err := f.value()
	if err != nil {
		return err
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return fmt.Errorf("%w: %v", ErrMalformed, err)
	}
	if buf.Len()-1 > MaxLineBytes { // the encoder appended the newline
		return ErrLineTooLong
	}
	if _, err := w.Write(buf.Bytes()); err != nil {
		return err
	}
	return nil
}

// value picks the payload for Encode.
func (f *Frame) value() (any, error) {
	switch f.Kind {
	case "":
		// Infer from the payload that was set.
	case KindHello:
		if f.Hello != nil {
			return f.Hello, nil
		}
		return nil, ErrMalformed
	case KindHelloAck:
		if f.HelloAck != nil {
			return f.HelloAck, nil
		}
		return nil, ErrMalformed
	case KindRequest:
		if f.Request != nil {
			return f.Request, nil
		}
		return nil, ErrMalformed
	case KindResponse:
		if f.Response != nil {
			r := *f.Response
			r.Done = true
			return &r, nil
		}
		return nil, ErrMalformed
	case KindStream:
		if f.Stream != nil {
			return f.Stream, nil
		}
		return nil, ErrMalformed
	case KindEvent:
		if f.Event != nil {
			return f.Event, nil
		}
		return nil, ErrMalformed
	case KindClosed:
		if f.Closed != nil {
			c := *f.Closed
			c.Closed = true
			return &c, nil
		}
		return nil, ErrMalformed
	default:
		return nil, ErrMalformed
	}
	switch {
	case f.Hello != nil:
		return f.Hello, nil
	case f.HelloAck != nil:
		return f.HelloAck, nil
	case f.Request != nil:
		return f.Request, nil
	case f.Response != nil:
		r := *f.Response
		r.Done = true
		return &r, nil
	case f.Stream != nil:
		return f.Stream, nil
	case f.Event != nil:
		return f.Event, nil
	case f.Closed != nil:
		c := *f.Closed
		c.Closed = true
		return &c, nil
	}
	return nil, ErrMalformed
}

// Reader reads frames from one NDJSON stream (one connection).
type Reader struct {
	br  *bufio.Reader
	max int
}

// NewReader returns a Reader with the package limit (MaxLineBytes).
func NewReader(r io.Reader) *Reader {
	return &Reader{br: bufio.NewReaderSize(r, 64<<10), max: MaxLineBytes}
}

// NewReaderLimit is NewReader with an explicit line limit in bytes. The limit
// excludes the terminating newline, the same way MaxLineBytes does; it exists
// so a test or a restricted hop can use a small one.
func NewReaderLimit(r io.Reader, max int) *Reader {
	if max <= 0 {
		max = MaxLineBytes
	}
	return &Reader{br: bufio.NewReaderSize(r, 64<<10), max: max}
}

// Next returns the next frame. Blank and whitespace-only lines are skipped
// (a tolerant reader costs nothing and some proxies add them). CRLF is
// accepted: a '\r' before the newline is dropped.
//
// io.EOF means the peer closed on a line boundary, which is a clean end.
// ErrIncompleteLine means it closed in the middle of a line. ErrLineTooLong
// means the line was over the limit: the caller must close the connection.
func (r *Reader) Next() (*Frame, error) {
	for {
		line, err := r.readLine()
		if err != nil {
			return nil, err
		}
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		return DecodeLine(line)
	}
}

// readLine reads one newline-terminated line, enforcing the byte limit. The
// returned slice excludes the newline (and a CR before it).
func (r *Reader) readLine() ([]byte, error) {
	var buf []byte
	for {
		chunk, err := r.br.ReadSlice('\n')
		buf = append(buf, chunk...)
		// +1 for the newline itself: content may be at most max bytes.
		if len(buf) > r.max+1 {
			return nil, ErrLineTooLong
		}
		switch {
		case err == nil:
			buf = buf[:len(buf)-1]
			if n := len(buf); n > 0 && buf[n-1] == '\r' {
				buf = buf[:n-1]
			}
			return buf, nil
		case errors.Is(err, bufio.ErrBufferFull):
			continue
		case errors.Is(err, io.EOF):
			if len(bytes.TrimSpace(buf)) > 0 {
				return nil, ErrIncompleteLine
			}
			return nil, io.EOF
		default:
			return nil, err
		}
	}
}
