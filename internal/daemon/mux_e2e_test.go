package daemon_test

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/ipc"
	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/wire"
)

// muxConn is a raw mux-path connection to a server endpoint.
type muxConn struct {
	t    *testing.T
	conn net.Conn
	rd   *wire.Reader
}

func dialMux(t *testing.T, ep ipc.Endpoint) *muxConn {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	conn, err := ep.Dial(ctx)
	if err != nil {
		t.Fatalf("dial %s: %v", ep, err)
	}
	t.Cleanup(func() { conn.Close() })
	return &muxConn{t: t, conn: conn, rd: wire.NewReader(conn)}
}

func (m *muxConn) send(f *wire.Frame) {
	m.t.Helper()
	if err := wire.Encode(m.conn, f); err != nil {
		m.t.Fatalf("encode: %v", err)
	}
}

func (m *muxConn) read() *wire.Frame {
	m.t.Helper()
	_ = m.conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	f, err := m.rd.Next()
	if err != nil {
		m.t.Fatalf("read frame: %v", err)
	}
	return f
}

func (m *muxConn) hello(protoVersion int) *wire.HelloAck {
	m.t.Helper()
	m.send(&wire.Frame{Kind: wire.KindHello, Hello: &wire.Hello{Op: wire.OpHello, Proto: protoVersion}})
	f := m.read()
	if f.Kind != wire.KindHelloAck || f.HelloAck == nil {
		m.t.Fatalf("expected a hello ack, got %q", f.Kind)
	}
	return f.HelloAck
}

func (m *muxConn) do(id string, req proto.Request) proto.Response {
	m.t.Helper()
	m.send(&wire.Frame{Kind: wire.KindRequest, Request: &wire.Request{ID: id, Request: req}})
	for {
		f := m.read()
		if f.Kind == wire.KindResponse && f.Response != nil && f.Response.ID == id {
			return f.Response.Resp
		}
	}
}

// The mux path end to end on a local endpoint: hello yields the ServerInfo,
// requests carry ids, and exec runs a real command through the same dispatch
// the one-shot path uses.
func TestMuxPathEndToEnd(t *testing.T) {
	h := newHarness(t)
	m := dialMux(t, h.ep)

	ack := m.hello(wire.Proto)
	if !ack.OK || ack.ServerInfo == nil {
		t.Fatalf("hello refused: %+v", ack.Error)
	}
	info := ack.ServerInfo
	if info.Proto != wire.Proto || info.MinProto != wire.MinProto {
		t.Fatalf("proto fields: %+v", info)
	}
	if info.Device.Kind != wire.DeviceLocal || info.Device.ID != "local" || len(info.Device.Caps) != 7 {
		t.Fatalf("local device identity: %+v", info.Device)
	}
	if !info.Unlocked {
		t.Fatal("a daemon created by the harness is unlocked")
	}
	if len(info.Epoch) != len(wire.Topics) {
		t.Fatalf("epoch must cover every topic: %v", info.Epoch)
	}

	resp := m.do("c1", proto.Request{Op: proto.OpExec, Host: "local", Command: []string{"echo", "hi"}})
	if !resp.OK || resp.Stdout != "hello\n" {
		t.Fatalf("exec over mux: %+v", resp)
	}
	hosts := m.do("c2", proto.Request{Op: proto.OpHosts})
	if !hosts.OK || len(hosts.Hosts) == 0 {
		t.Fatalf("hosts over mux: %+v", hosts)
	}
	unknown := m.do("c3", proto.Request{Op: "no_such_op"})
	if unknown.Error == nil || unknown.Error.Code != proto.ErrUnsupported {
		t.Fatalf("an op outside the capability table must be refused, got %+v", unknown)
	}
}

// A client that speaks proto 1 (or sends no version) is refused at the
// handshake, with the error the design names: unsupported, upgrade the client.
func TestMuxHelloRefusesOldProto(t *testing.T) {
	h := newHarness(t)
	m := dialMux(t, h.ep)
	ack := m.hello(1)
	if ack.OK {
		t.Fatalf("proto 1 must not be accepted: %+v", ack)
	}
	if ack.Error == nil || ack.Error.Code != proto.ErrUnsupported {
		t.Fatalf("error = %+v, want unsupported", ack.Error)
	}
}

// A frame carrying both id and sub is malformed: the server answers with an
// error and closes the connection.
func TestMuxRejectsFrameWithIDAndSub(t *testing.T) {
	h := newHarness(t)
	m := dialMux(t, h.ep)
	if ack := m.hello(wire.Proto); !ack.OK {
		t.Fatalf("hello: %+v", ack.Error)
	}
	// A line with both id and sub classifies as a request, but the sub field
	// makes it illegal: the server answers with a usage error and closes.
	line := `{"id":"c9","sub":"s-1","op":"hosts"}` + string(rune(10))
	if _, err := m.conn.Write([]byte(line)); err != nil {
		t.Fatalf("write: %v", err)
	}
	f := m.read()
	if f.Kind != wire.KindResponse || f.Response == nil || f.Response.Resp.Error == nil ||
		f.Response.Resp.Error.Code != proto.ErrUsage {
		t.Fatalf("expected a usage error frame, got %+v", f)
	}
}

// After vault_lock the connection stays open: server_info still answers with
// unlocked:false and the daemon is still listening for new connections.
func TestVaultLockOverMuxKeepsConnection(t *testing.T) {
	h := newHarness(t)
	m := dialMux(t, h.ep)
	if ack := m.hello(wire.Proto); !ack.OK {
		t.Fatalf("hello: %+v", ack.Error)
	}
	if resp := m.do("c1", proto.Request{Op: "vault_lock"}); !resp.OK {
		t.Fatalf("vault_lock: %+v", resp)
	}
	// server_info is answered with the hello structure.
	m.send(&wire.Frame{Kind: wire.KindRequest, Request: &wire.Request{ID: "c2", Request: proto.Request{Op: "server_info"}}})
	f := m.read()
	if f.Kind != wire.KindHelloAck || f.HelloAck == nil || !f.HelloAck.OK || f.HelloAck.ServerInfo == nil {
		t.Fatalf("server_info: %+v", f)
	}
	if f.HelloAck.ServerInfo.Unlocked {
		t.Fatal("server_info must say unlocked:false after vault_lock")
	}
	// A new connection still gets a hello answer: the process did not exit.
	m2 := dialMux(t, h.ep)
	if ack := m2.hello(wire.Proto); !ack.OK {
		t.Fatalf("hello after lock: %+v", ack.Error)
	}
	// Ordinary ops are refused while locked.
	if resp := m2.do("c3", proto.Request{Op: proto.OpHosts}); resp.Error == nil || resp.Error.Code != proto.ErrLocked {
		t.Fatalf("hosts while locked: %+v", resp)
	}
	// Local unlock is not gated by allow_remote_unlock (rule a of the
	// one-protocol round): the switch only guards the TLS listener, while a
	// local socket's own permissions are the authentication. This harness
	// daemon holds no vault of its own (the agent's form: no key in the
	// daemon), so the unlock reaches the vault check and is refused for that
	// reason — never with the remote-unlock block.
	line := `{"id":"c4","op":"unlock","passphrase":"whatever"}` + string(rune(10))
	if _, err := m2.conn.Write([]byte(line)); err != nil {
		t.Fatalf("write unlock: %v", err)
	}
	ur := m2.read()
	if ur.Kind != wire.KindResponse || ur.Response == nil || ur.Response.Resp.Error == nil {
		t.Fatalf("local unlock answer: %+v", ur)
	}
	if ur.Response.Resp.Error.Code == proto.ErrBlocked {
		t.Fatalf("local unlock must not be refused with the remote-unlock block: %+v", ur.Response.Resp.Error)
	}
	if ur.Response.Resp.Error.Code != proto.ErrUnsupported {
		t.Fatalf("a daemon holding no vault answers unsupported, got %+v", ur.Response.Resp.Error)
	}
}
