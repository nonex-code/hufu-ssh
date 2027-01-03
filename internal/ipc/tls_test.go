//go:build !js

package ipc

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"crypto/tls"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/serverauth"
	"github.com/nonex-code/hufu-ssh/internal/wire"
)

// A tls:// endpoint does one hello exchange and then carries the request with
// an id; the answer is the ordinary proto.Response.
func TestTLSRoundTrip(t *testing.T) {
	addr2, pin2, cli := tlsMuxServerForClient(t, proto.Response{OK: true, Hosts: []proto.HostInfo{{Alias: "prod"}}})
	prev := SetTLSClientConfig(func(string) (*tls.Config, error) {
		return serverauth.ClientTLSConfig(cli, "alice-laptop", pin2, time.Now())
	})
	defer SetTLSClientConfig(prev)

	ep := FromAddr("tls://" + addr2)
	if ep.Network != NetworkTLS {
		t.Fatalf("endpoint network = %q, want tls", ep.Network)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	resp, err := RoundTrip(ctx, ep, proto.Request{Op: proto.OpHosts})
	if err != nil {
		t.Fatalf("RoundTrip over tls: %v", err)
	}
	if !resp.OK || len(resp.Hosts) != 1 || resp.Hosts[0].Alias != "prod" {
		t.Fatalf("resp = %+v", resp)
	}
}

// A server whose SPKI does not match the pin is refused before any request.
func TestTLSWrongPinIsRefused(t *testing.T) {
	addr, _, cli := tlsMuxServerForClient(t, proto.Response{OK: true})
	_, otherKey, err := serverauth.GenerateServerKey()
	if err != nil {
		t.Fatal(err)
	}
	other, err := serverauth.NewIdentity(otherKey, "other", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	prev := SetTLSClientConfig(func(string) (*tls.Config, error) {
		return serverauth.ClientTLSConfig(cli, "alice-laptop", other.Pin(), time.Now())
	})
	defer SetTLSClientConfig(prev)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err = RoundTrip(ctx, FromAddr("tls://"+addr), proto.Request{Op: proto.OpHosts})
	if err == nil {
		t.Fatal("a wrong pin must fail the connection")
	}
	if !errors.Is(err, serverauth.ErrPinMismatch) {
		t.Fatalf("error = %v, want serverauth.ErrPinMismatch", err)
	}
	if !errors.Is(err, ErrAuthFailed) {
		t.Fatalf("error = %v, want ErrAuthFailed (auth, not daemon-down)", err)
	}
}

// An older server answers the hello with "unknown op hello": DialMux reports
// ErrLegacyServer so the caller can fall back to the one-shot path.
func TestDialMuxDetectsLegacyServer(t *testing.T) {
	ep := testEndpoint(t)
	ln, err := ep.Listen()
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		br := bufio.NewReader(conn)
		if _, err := br.ReadString(byte(10)); err != nil {
			return
		}
		_, _ = conn.Write([]byte(`{"ok":false,"error":{"code":"usage","message":"unknown op \"hello\""}}` + string(rune(10))))
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if _, err := DialMux(ctx, ep); !errors.Is(err, ErrLegacyServer) {
		t.Fatalf("DialMux error = %v, want ErrLegacyServer", err)
	}
}

// tlsMuxServerForClient starts a TLS mux server whose ledger holds exactly the
// client key it returns.
func tlsMuxServerForClient(t *testing.T, reply proto.Response) (addr string, pin [32]byte, cliKey ed25519.PrivateKey) {
	t.Helper()
	_, srvKey, err := serverauth.GenerateServerKey()
	if err != nil {
		t.Fatal(err)
	}
	id, err := serverauth.NewIdentity(srvKey, "hufu-ssh", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	cliPub, cliPriv, err := serverauth.GenerateServerKey()
	if err != nil {
		t.Fatal(err)
	}
	lookup := func(pub ed25519.PublicKey) (serverauth.Device, bool) {
		if pub.Equal(cliPub) {
			return serverauth.Device{ID: "d1", Name: "alice-laptop", Kind: "desktop", Caps: []string{"read"}}, true
		}
		return serverauth.Device{}, false
	}
	tlsCfg, err := serverauth.ServerTLSConfig(id, lookup)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ln := tls.NewListener(raw, tlsCfg)
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				rd := wire.NewReader(c)
				first, err := rd.Next()
				if err != nil || first.Kind != wire.KindHello {
					return
				}
				info := &wire.ServerInfo{Proto: wire.Proto, MinProto: wire.MinProto,
					Server: wire.ServerIdentity{Version: "test", ServerID: "srv-test", Schema: 1}}
				if err := wire.Encode(c, &wire.Frame{Kind: wire.KindHelloAck,
					HelloAck: &wire.HelloAck{Op: wire.OpHello, OK: true, ServerInfo: info}}); err != nil {
					return
				}
				req, err := rd.Next()
				if err != nil || req.Kind != wire.KindRequest {
					return
				}
				_ = wire.Encode(c, &wire.Frame{Kind: wire.KindResponse,
					Response: &wire.Response{ID: req.Request.ID, Resp: reply}})
			}(conn)
		}
	}()
	return raw.Addr().String(), id.Pin(), cliPriv
}
