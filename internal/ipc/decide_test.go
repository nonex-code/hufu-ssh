//go:build !js

package ipc

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/wire"
)

// Decide sends op=decide with the approval id and the answer on the wire, and
// an explicit false is expressible (the field is a pointer).
func TestDecideSendsApprovalAndAllow(t *testing.T) {
	type seen struct {
		op       string
		approval string
		allow    *bool
	}
	got := make(chan seen, 1)
	ep := startFakeMux(t, baseInfo(), func(c net.Conn, mu *sync.Mutex, f *wire.Frame) {
		var body struct {
			Op       string `json:"op"`
			Approval string `json:"approval"`
			Allow    *bool  `json:"allow"`
		}
		if err := json.Unmarshal(f.Raw, &body); err != nil {
			t.Errorf("decide body: %v", err)
			return
		}
		got <- seen{op: body.Op, approval: body.Approval, allow: body.Allow}
		mu.Lock()
		_ = wire.Encode(c, &wire.Frame{Kind: wire.KindResponse,
			Response: &wire.Response{ID: f.Request.ID, Resp: proto.Response{OK: true}}})
		mu.Unlock()
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s, err := DialMux(ctx, ep)
	if err != nil {
		t.Fatalf("DialMux: %v", err)
	}
	defer s.Close()

	resp, err := s.Decide(ctx, "ap-7f3a", false)
	if err != nil || !resp.OK {
		t.Fatalf("Decide(false): %+v err=%v", resp, err)
	}
	select {
	case v := <-got:
		if v.op != proto.OpDecide || v.approval != "ap-7f3a" {
			t.Fatalf("wire = %+v", v)
		}
		if v.allow == nil || *v.allow != false {
			t.Fatalf("allow on the wire = %v, want an explicit false", v.allow)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the server never saw the decide request")
	}

	// An empty approval id is a caller bug, refused before anything is sent.
	if _, err := s.Decide(ctx, "  ", true); err == nil {
		t.Fatal("Decide with an empty id must fail")
	}
}

// A server that refuses this client's protocol version answers hello with
// unsupported; the error is both ErrVersionMismatch and still "unsupported:".
func TestHelloVersionMismatchSentinel(t *testing.T) {
	ep := testEndpoint(t)
	ln, err := ep.Listen()
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		rd := wire.NewReader(c)
		if _, err := rd.Next(); err != nil {
			return
		}
		_ = wire.Encode(c, &wire.Frame{Kind: wire.KindHelloAck, HelloAck: &wire.HelloAck{
			Op: wire.OpHello, OK: false,
			Error: &proto.Error{Code: proto.ErrUnsupported, Message: "server needs proto >= 2, this client speaks 1"},
		}})
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, err = DialMux(ctx, ep)
	if err == nil {
		t.Fatal("DialMux must fail on a refused hello")
	}
	if !errors.Is(err, ErrVersionMismatch) {
		t.Fatalf("error = %v, want ErrVersionMismatch", err)
	}
	if !hasPrefix(err.Error(), "unsupported:") {
		t.Fatalf("message = %q, want it to still start with \"unsupported:\"", err.Error())
	}
}

func hasPrefix(s, p string) bool { return len(s) >= len(p) && s[:len(p)] == p }

// Unlock sends op=unlock with the passphrase on the wire; an empty passphrase
// never leaves the client.
func TestUnlockSendsPassphrase(t *testing.T) {
	got := make(chan string, 1)
	ep := startFakeMux(t, baseInfo(), func(c net.Conn, mu *sync.Mutex, f *wire.Frame) {
		var body struct {
			Op         string `json:"op"`
			Passphrase string `json:"passphrase"`
		}
		if err := json.Unmarshal(f.Raw, &body); err != nil {
			t.Errorf("unlock body: %v", err)
			return
		}
		if body.Op == "unlock" {
			got <- body.Passphrase
		}
		mu.Lock()
		_ = wire.Encode(c, &wire.Frame{Kind: wire.KindResponse,
			Response: &wire.Response{ID: f.Request.ID, Resp: proto.Response{OK: true}}})
		mu.Unlock()
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s, err := DialMux(ctx, ep)
	if err != nil {
		t.Fatalf("DialMux: %v", err)
	}
	defer s.Close()

	resp, err := s.Unlock(ctx, "correct-horse")
	if err != nil || !resp.OK {
		t.Fatalf("Unlock: %+v err=%v", resp, err)
	}
	select {
	case pw := <-got:
		if pw != "correct-horse" {
			t.Fatalf("passphrase on the wire = %q", pw)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the server never saw the unlock request")
	}
	if _, err := s.Unlock(ctx, ""); err == nil {
		t.Fatal("Unlock with an empty passphrase must fail")
	}
}
