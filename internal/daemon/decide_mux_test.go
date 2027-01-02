package daemon_test

import (
	"testing"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/wire"
)

// decide through a typed proto.Request (what ipc.MuxSession.Decide sends):
// the approval id travels in Request.Approval and the answer in Request.Allow
// (a pointer, so an explicit false is expressible).
func TestDecideThroughProtoRequest(t *testing.T) {
	h := newHarnessCfg(t, harnessCfg{approval: "auto"})

	sub := dialMux(t, h.ep)
	if ack := sub.hello(wire.Proto); !ack.OK {
		t.Fatalf("hello: %+v", ack.Error)
	}
	subscribeApprovals(t, sub)

	ctl := dialMux(t, h.ep)
	if ack := ctl.hello(wire.Proto); !ack.OK {
		t.Fatalf("hello: %+v", ack.Error)
	}

	// First approval: answered with allow=true.
	done := make(chan proto.Response, 1)
	go func() {
		done <- h.call(t, proto.Request{Op: proto.OpExec, Host: "local",
			Command: []string{"echo", "hi"}, RequireApproval: true})
	}()
	reqEv := sub.waitEvent(proto.EventApprovalRequest)
	apID := reqEv.Approval.ID

	yes := true
	resp := ctl.do("c-yes", proto.Request{Op: proto.OpDecide, Approval: apID, Allow: &yes})
	if !resp.OK || resp.Error != nil {
		t.Fatalf("decide(allow=true) over a proto.Request: %+v", resp.Error)
	}
	// A second answer (allow=false) is refused: first answer wins.
	no := false
	again := ctl.do("c-again", proto.Request{Op: proto.OpDecide, Approval: apID, Allow: &no})
	if again.Error == nil || again.Error.Code != proto.ErrAlreadyDecided {
		t.Fatalf("second decide = %+v, want %s", again.Error, proto.ErrAlreadyDecided)
	}
	select {
	case er := <-done:
		if !er.OK {
			t.Fatalf("approved exec failed: %+v", er.Error)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the approved exec never returned")
	}
	sub.waitEvent(proto.EventApprovalClosed)

	// Second approval: answered with allow=false — the denial must reach the
	// blocked call as a denial, which only works if false was sent as false.
	done2 := make(chan proto.Response, 1)
	go func() {
		done2 <- h.call(t, proto.Request{Op: proto.OpExec, Host: "local",
			Command: []string{"echo", "no"}, RequireApproval: true})
	}()
	reqEv2 := sub.waitEvent(proto.EventApprovalRequest)
	apID2 := reqEv2.Approval.ID

	deny := false
	dresp := ctl.do("c-deny", proto.Request{Op: proto.OpDecide, Approval: apID2, Allow: &deny})
	if !dresp.OK || dresp.Error != nil {
		t.Fatalf("decide(allow=false) over a proto.Request: %+v", dresp.Error)
	}
	select {
	case er := <-done2:
		if er.Error == nil || er.Error.Code != proto.ErrApprovalDenied {
			t.Fatalf("denied exec = %+v, want %s", er.Error, proto.ErrApprovalDenied)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the denied exec never returned")
	}
}
