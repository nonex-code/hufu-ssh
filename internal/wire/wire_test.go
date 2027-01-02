package wire

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"strings"
	"testing"

	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// frames returns one of every frame shape, as the sender would build it.
func frames() []*Frame {
	return []*Frame{
		{Kind: KindHello, Hello: &Hello{
			Op: OpHello, Proto: Proto, ProtoCaps: ProtoCaps,
			Client: ClientInfo{Name: "hufu-ssh", Version: "0.4.0", Platform: "windows/amd64"},
		}},
		{Kind: KindHelloAck, HelloAck: &HelloAck{Op: OpHello, OK: true, ServerInfo: &ServerInfo{
			Proto: Proto, MinProto: MinProto,
			Server:    ServerIdentity{Version: "0.4.0", ServerID: "srv-1", Schema: 1},
			Unlocked:  true,
			ProtoCaps: ProtoCaps,
			Epoch:     map[string]string{"audit": "e1", "alerts": "e2"},
			Device: DeviceIdentity{ID: "d-7f3a", Name: "alice@laptop",
				Kind: DeviceDesktop, Caps: []string{"read", "exec"}},
		}}},
		{Kind: KindHelloAck, HelloAck: &HelloAck{
			Op: OpHello, OK: false,
			Error: &proto.Error{Code: proto.ErrUnsupported, Message: "server needs proto >= 2"},
		}},
		{Kind: KindRequest, Request: &Request{ID: "c17", Request: proto.Request{
			Op: proto.OpExec, Host: "web1", Command: []string{"uptime"},
			Source: proto.SourceCLI,
		}}},
		{Kind: KindResponse, Response: &Response{ID: "c17", Resp: proto.Response{
			OK: true, Action: proto.OpExec, DurationMs: 12,
		}}},
		{Kind: KindStream, Stream: &Stream{ID: "c18", Stream: StreamXfer, Seq: 3,
			Data: json.RawMessage(`"R0lU"`)}},
		{Kind: KindStream, Stream: &Stream{Sub: "s-7f3a", Stream: StreamSessionOut, Seq: 1,
			Gap: 2, Data: json.RawMessage(`"bHM="`)}},
		{Kind: KindStream, Stream: &Stream{Sub: "s-7f3a", Stream: StreamSessionClosed, Seq: 9,
			Reason: "exited"}},
		{Kind: KindEvent, Event: &Event{Sub: "sub-1", Topic: TopicAudit,
			Event: json.RawMessage(`{"seq":"12","entry":{"op":"exec"}}`)}},
		{Kind: KindClosed, Closed: &Closed{Sub: "sub-1"}},
	}
}

func TestEncodeDecodeRoundTrip(t *testing.T) {
	for i, f := range frames() {
		var buf bytes.Buffer
		if err := Encode(&buf, f); err != nil {
			t.Fatalf("frame %d (%s): encode: %v", i, f.Kind, err)
		}
		out := buf.Bytes()
		if out[len(out)-1] != '\n' {
			t.Fatalf("frame %d: no trailing newline: %q", i, out)
		}
		if n := bytes.Count(out, []byte("\n")); n != 1 {
			t.Fatalf("frame %d: %d newlines in one frame: %q", i, n, out)
		}
		got, err := DecodeLine(out[:len(out)-1])
		if err != nil {
			t.Fatalf("frame %d (%s): decode: %v", i, f.Kind, err)
		}
		if got.Kind != f.Kind {
			t.Fatalf("frame %d: kind = %q, want %q (%s)", i, got.Kind, f.Kind, out)
		}
		// Encoding what was decoded must reproduce the same line: that also
		// pins the forced done/closed fields.
		var again bytes.Buffer
		if err := Encode(&again, got); err != nil {
			t.Fatalf("frame %d: re-encode: %v", i, err)
		}
		if !bytes.Equal(again.Bytes(), out) {
			t.Fatalf("frame %d not stable:\n first: %s\nsecond: %s", i, out, again.Bytes())
		}
	}
}

func TestDecodeClassification(t *testing.T) {
	cases := []struct {
		line string
		want Kind
	}{
		{`{"op":"hello","proto":2}`, KindHello},
		{`{"op":"hello","proto":2,"proto_caps":["mux"]}`, KindHello},
		{`{"op":"hello","ok":true,"proto":2}`, KindHelloAck},
		{`{"op":"hello","ok":false,"error":{"code":"unsupported","message":"x"}}`, KindHelloAck},
		{`{"sub":"sub-1","closed":true}`, KindClosed},
		{`{"sub":"sub-1","topic":"audit","event":{}}`, KindEvent},
		{`{"id":"c17","stream":"xfer","seq":1}`, KindStream},
		{`{"sub":"s-1","stream":"session.out","seq":1}`, KindStream},
		{`{"id":"c17","done":true,"resp":{"ok":true}}`, KindResponse},
		{`{"id":"c17","op":"exec","host":"web1"}`, KindRequest},
		{`{"op":"exec","host":"web1"}`, KindLegacy},
		{`{"ok":true,"action":"exec"}`, KindLegacy},
		{`{}`, KindLegacy},
	}
	for _, c := range cases {
		f, err := DecodeLine([]byte(c.line))
		if err != nil {
			t.Fatalf("%s: %v", c.line, err)
		}
		if f.Kind != c.want {
			t.Errorf("%s: kind = %q, want %q", c.line, f.Kind, c.want)
		}
	}
}

func TestDecodeLegacyKeepsRaw(t *testing.T) {
	line := `{"op":"exec","host":"web1","command":["uptime"]}`
	f, err := DecodeLine([]byte(line))
	if err != nil {
		t.Fatal(err)
	}
	if f.Kind != KindLegacy {
		t.Fatalf("kind = %q, want legacy", f.Kind)
	}
	var req proto.Request
	if err := json.Unmarshal(f.Raw, &req); err != nil {
		t.Fatalf("unmarshal raw: %v", err)
	}
	if req.Op != proto.OpExec || req.Host != "web1" || len(req.Command) != 1 {
		t.Fatalf("unexpected legacy request: %+v", req)
	}
}

func TestDecodeRejectsNonObjects(t *testing.T) {
	for _, line := range []string{"", "   ", "[]", "123", "null", `"x"`, "{not json", `{"op":`} {
		if _, err := DecodeLine([]byte(line)); !errors.Is(err, ErrMalformed) {
			t.Errorf("%q: err = %v, want ErrMalformed", line, err)
		}
	}
}

func TestUnknownFieldsIgnored(t *testing.T) {
	line := `{"id":"c1","op":"exec","host":"web1","future":{"x":1}}`
	f, err := DecodeLine([]byte(line))
	if err != nil {
		t.Fatal(err)
	}
	if f.Kind != KindRequest || f.Request.ID != "c1" || f.Request.Op != proto.OpExec {
		t.Fatalf("unexpected frame: %+v", f.Request)
	}
	var buf bytes.Buffer
	if err := Encode(&buf, f); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(buf.String(), "future") {
		t.Fatalf("unknown field survived re-encode: %s", buf.String())
	}
}

func TestForcedFieldsAndInference(t *testing.T) {
	var buf bytes.Buffer
	if err := Encode(&buf, &Frame{Response: &Response{ID: "c1"}}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), `"done":true`) {
		t.Fatalf("response without done:true: %s", buf.String())
	}
	buf.Reset()
	if err := Encode(&buf, &Frame{Closed: &Closed{Sub: "sub-1"}}); err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(buf.String()); got != `{"sub":"sub-1","closed":true}` {
		t.Fatalf("closed frame = %s", got)
	}
}

func TestEncodeRejectsMismatchedOrEmpty(t *testing.T) {
	if err := Encode(io.Discard, nil); !errors.Is(err, ErrMalformed) {
		t.Errorf("nil frame: err = %v", err)
	}
	if err := Encode(io.Discard, &Frame{Kind: KindStream, Hello: &Hello{}}); !errors.Is(err, ErrMalformed) {
		t.Errorf("kind/payload mismatch: err = %v", err)
	}
	if err := Encode(io.Discard, &Frame{}); !errors.Is(err, ErrMalformed) {
		t.Errorf("empty frame: err = %v", err)
	}
}

func TestHelloAckRefusalHasNoServerFields(t *testing.T) {
	var buf bytes.Buffer
	ack := &HelloAck{Op: OpHello, OK: false,
		Error: &proto.Error{Code: proto.ErrUnsupported, Message: "too old"}}
	if err := Encode(&buf, &Frame{Kind: KindHelloAck, HelloAck: ack}); err != nil {
		t.Fatal(err)
	}
	s := buf.String()
	for _, bad := range []string{`"proto"`, `"server"`, `"device"`} {
		if strings.Contains(s, bad) {
			t.Errorf("refusal carries %s: %s", bad, s)
		}
	}
	if !strings.Contains(s, `"ok":false`) || !strings.Contains(s, `"code":"unsupported"`) {
		t.Errorf("refusal shape: %s", s)
	}
	f, err := DecodeLine(bytes.TrimSpace(buf.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	if f.Kind != KindHelloAck || f.HelloAck.OK || f.HelloAck.Error == nil || f.HelloAck.ServerInfo != nil {
		t.Fatalf("decoded refusal: %+v", f.HelloAck)
	}
}

func TestNoHTMLEscaping(t *testing.T) {
	ev := &Frame{Kind: KindEvent, Event: &Event{Sub: "sub-1", Topic: TopicConfig,
		Event: json.RawMessage(`{"msg":"a<b>&c"}`)}}
	var buf bytes.Buffer
	if err := Encode(&buf, ev); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), `a<b>&c`) {
		t.Fatalf("payload was HTML-escaped: %s", buf.String())
	}
	f, err := DecodeLine(bytes.TrimSpace(buf.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	if got := string(f.Event.Event); got != `{"msg":"a<b>&c"}` {
		t.Fatalf("payload = %s", got)
	}
}

// TestNegotiateMatrix is the compatibility matrix A-F from the design, as a
// table: server proto, min_proto, client proto -> agreed proto or the error.
func TestNegotiateMatrix(t *testing.T) {
	cases := []struct {
		name                string
		server, min, client int
		want                int
		wantErr             string
	}{
		{"A same version", 2, 2, 2, 2, ""},
		{"B client older but allowed", 2, 1, 1, 1, ""},
		{"C client below min", 2, 2, 1, 0, proto.ErrUnsupported},
		{"D client newer speaks the server's version", 2, 2, 3, 2, ""},
		{"E absent proto reads as 1 and is refused", 2, 2, 0, 0, proto.ErrUnsupported},
		{"E absent proto allowed when min is 1", 2, 1, 0, 1, ""},
		{"F future server, min 2, client 3", 3, 2, 3, 3, ""},
		{"F future server, min 2, client 4", 3, 2, 4, 3, ""},
		{"F future server, min 2, client 2", 3, 2, 2, 2, ""},
		{"zero server/min mean this build", 0, 0, 2, Proto, ""},
		{"misconfigured server (min above proto)", 2, 3, 3, 0, proto.ErrUnsupported},
	}
	for _, c := range cases {
		got, err := Negotiate(c.server, c.min, c.client)
		if c.wantErr != "" {
			if err == nil {
				t.Errorf("%s: err = nil, want %s", c.name, c.wantErr)
				continue
			}
			if err.Code != c.wantErr {
				t.Errorf("%s: code = %q, want %q", c.name, err.Code, c.wantErr)
			}
			if got != 0 {
				t.Errorf("%s: proto = %d on refusal, want 0", c.name, got)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: unexpected error %s: %s", c.name, err.Code, err.Message)
			continue
		}
		if got != c.want {
			t.Errorf("%s: proto = %d, want %d", c.name, got, c.want)
		}
	}
}

func TestPathForFirstFrame(t *testing.T) {
	cases := []struct {
		kind Kind
		path Path
		ver  int
	}{
		{KindLegacy, PathLegacy, LegacyProto},
		{KindHello, PathMux, Proto},
		{KindRequest, PathMux, Proto},
		{KindResponse, PathMux, Proto},
		{KindStream, PathMux, Proto},
		{KindEvent, PathMux, Proto},
		{KindClosed, PathMux, Proto},
		{KindHelloAck, PathMux, Proto},
	}
	for _, c := range cases {
		p, v := PathFor(c.kind)
		if p != c.path || v != c.ver {
			t.Errorf("PathFor(%q) = (%v,%d), want (%v,%d)", c.kind, p, v, c.path, c.ver)
		}
	}
}

func TestConstants(t *testing.T) {
	if Proto != 2 || MinProto != 2 || LegacyProto != 1 {
		t.Errorf("proto versions moved: %d/%d/%d", Proto, MinProto, LegacyProto)
	}
	if MaxLineBytes != 8<<20 {
		t.Errorf("MaxLineBytes = %d", MaxLineBytes)
	}
	wantStreams := []string{
		"session.out", "session.closed", "job.row", "job.step", "job.done",
		"xfer", "copilot.delta", "copilot.tool_call", "copilot.tool_result", "copilot.done",
	}
	if !reflect.DeepEqual(Streams, wantStreams) {
		t.Errorf("Streams = %v, want %v", Streams, wantStreams)
	}
	wantTopics := []string{"approvals", "alerts", "jobs", "audit", "config", "sessions", "monitor", "forwards"}
	if !reflect.DeepEqual(Topics, wantTopics) {
		t.Errorf("Topics = %v, want %v", Topics, wantTopics)
	}
	seen := map[string]bool{}
	for _, s := range Streams {
		if s == "" || seen[s] {
			t.Errorf("stream %q empty or duplicated", s)
		}
		seen[s] = true
	}
	for _, tp := range Topics {
		if strings.Contains(tp, ".") || seen[tp] {
			t.Errorf("topic %q must be snake-less-of-dots and unique", tp)
		}
	}
	wantCaps := []string{"mux", "stream", "subscribe"}
	if !reflect.DeepEqual(ProtoCaps, wantCaps) {
		t.Errorf("ProtoCaps = %v, want %v", ProtoCaps, wantCaps)
	}
}

func TestReaderSequenceBlankLinesAndCRLF(t *testing.T) {
	lines := []string{
		`{"op":"hello","proto":2,"proto_caps":["mux"]}`,
		``,
		`   `,
		`{"id":"c1","op":"exec","host":"web1"}` + "\r",
		`{"id":"c1","done":true,"resp":{"ok":true}}`,
		`{"sub":"sub-1","topic":"audit","event":{"seq":"1"}}`,
		`{"sub":"sub-1","closed":true}`,
	}
	stream := strings.Join(lines, "\n") + "\n"
	r := NewReader(strings.NewReader(stream))
	want := []Kind{KindHello, KindRequest, KindResponse, KindEvent, KindClosed}
	for i, wk := range want {
		f, err := r.Next()
		if err != nil {
			t.Fatalf("frame %d: %v", i, err)
		}
		if f.Kind != wk {
			t.Fatalf("frame %d: kind = %q, want %q", i, f.Kind, wk)
		}
	}
	if _, err := r.Next(); err != io.EOF {
		t.Fatalf("after last frame: err = %v, want io.EOF", err)
	}
}

func TestReaderCleanEOF(t *testing.T) {
	for _, in := range []string{"", "\n", "\n\n  \n", "\r\n"} {
		if _, err := NewReader(strings.NewReader(in)).Next(); err != io.EOF {
			t.Errorf("%q: err = %v, want io.EOF", in, err)
		}
	}
}

func TestReaderIncompleteLine(t *testing.T) {
	lines := []string{
		`{"id":"c1","op":"exec"}`,
		`{"op":"hello","proto":2}`,
	}
	for _, in := range lines {
		r := NewReader(strings.NewReader(in))
		var err error
		for err == nil {
			_, err = r.Next()
		}
		if !errors.Is(err, ErrIncompleteLine) {
			t.Errorf("%q: err = %v, want ErrIncompleteLine", in, err)
		}
	}
}

func TestReaderLineLimit(t *testing.T) {
	// A line of exactly `limit` bytes of JSON (plus the newline) is accepted.
	head := `{"id":"c1","pad":"`
	tail := `"}`
	const limit = 64
	pad := strings.Repeat("x", limit-len(head)-len(tail))
	exact := head + pad + tail + "\n"
	if len(exact)-1 != limit {
		t.Fatalf("test line is %d bytes of JSON, want %d", len(exact)-1, limit)
	}
	r := NewReaderLimit(strings.NewReader(exact), limit)
	f, err := r.Next()
	if err != nil {
		t.Fatalf("line at the limit was refused: %v", err)
	}
	if f.Kind != KindRequest || f.Request.ID != "c1" {
		t.Fatalf("unexpected frame at the limit: %+v", f.Request)
	}

	// One byte more is refused, and the reader keeps saying so.
	tooLong := head + pad + "x" + tail + "\n"
	r = NewReaderLimit(strings.NewReader(tooLong), limit)
	if _, err := r.Next(); !errors.Is(err, ErrLineTooLong) {
		t.Fatalf("over-limit line: err = %v, want ErrLineTooLong", err)
	}

	// The default reader takes a line far above the small test limit.
	big := strings.Repeat("x", 200000)
	r = NewReader(strings.NewReader(head + big + tail + "\n"))
	if _, err := r.Next(); err != nil {
		t.Fatalf("200 KiB line refused by the default reader: %v", err)
	}
}

func TestEncodeRefusesOverLimit(t *testing.T) {
	// A frame whose line would exceed MaxLineBytes is refused before writing.
	blob, err := json.Marshal(strings.Repeat("x", MaxLineBytes))
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	err = Encode(&buf, &Frame{Kind: KindStream, Stream: &Stream{
		Sub: "s-1", Stream: StreamSessionOut, Seq: 1, Data: blob,
	}})
	if !errors.Is(err, ErrLineTooLong) {
		t.Fatalf("err = %v, want ErrLineTooLong", err)
	}
	if buf.Len() != 0 {
		t.Fatalf("a refused frame still wrote %d bytes", buf.Len())
	}
}

func TestDecodeStreamDataShapes(t *testing.T) {
	obj := &Frame{Kind: KindStream, Stream: &Stream{Sub: "t-91c2", Stream: StreamJobRow, Seq: 4,
		Data: json.RawMessage(`{"host":"web1","status":"ok","exit":0}`)}}
	str := &Frame{Kind: KindStream, Stream: &Stream{Sub: "s-1", Stream: StreamSessionOut, Seq: 1,
		Data: json.RawMessage(`"bHM="`)}}
	for _, f := range []*Frame{obj, str} {
		var buf bytes.Buffer
		if err := Encode(&buf, f); err != nil {
			t.Fatal(err)
		}
		got, err := DecodeLine(bytes.TrimSpace(buf.Bytes()))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got.Stream.Data, f.Stream.Data) {
			t.Errorf("data = %s, want %s", got.Stream.Data, f.Stream.Data)
		}
	}
}

func TestReaderIncompleteAfterGoodFrame(t *testing.T) {
	lines := []string{`{"id":"c1","op":"exec"}`, `{"id":"c2"`}
	in := strings.Join(lines, "\n")
	r := NewReader(strings.NewReader(in))
	f, err := r.Next()
	if err != nil || f.Kind != KindRequest {
		t.Fatalf("first frame: kind=%v err=%v", f, err)
	}
	if _, err := r.Next(); !errors.Is(err, ErrIncompleteLine) {
		t.Fatalf("err = %v, want ErrIncompleteLine", err)
	}
}

func TestLegacyAllowedLocalTransports(t *testing.T) {
	for _, n := range []string{`unix`, `pipe`, `UNIX`, ` pipe `, `Pipe`} {
		if !LegacyAllowed(n) {
			t.Errorf(`LegacyAllowed(%q) = false, want true`, n)
		}
	}
}

func TestLegacyAllowedNetworkTransports(t *testing.T) {
	for _, n := range []string{`tls`, `tcp`, ``, `unix2`, `pipe-x`, `unix+tls`, `tls+unix`} {
		if LegacyAllowed(n) {
			t.Errorf(`LegacyAllowed(%q) = true, want false`, n)
		}
	}
	// The gate this guard belongs to: the legacy path is exactly the case the
	// accept loop must check with LegacyAllowed.
	if p, v := PathFor(KindLegacy); p != PathLegacy || v != LegacyProto {
		t.Fatalf(`PathFor(KindLegacy) = (%v,%d), want (PathLegacy,1)`, p, v)
	}
	if p, _ := PathFor(KindHello); p != PathMux {
		t.Fatalf(`PathFor(KindHello) = %v, want PathMux`, p)
	}
}
