package daemon

import (
	"context"
	"testing"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// The hub alone: an ask with a mux subscriber present waits, a first answer
// wins, a second one is refused, and the closed event names the answerer.
func TestHubAskAnswerOnce(t *testing.T) {
	h := newApprovalHub(2*time.Second, nil)
	h.haveMux = func() bool { return true }
	var events []proto.Event
	h.emit = func(ev proto.Event) { events = append(events, ev) }

	ap := proto.Approval{ID: "ap-1", Op: proto.OpExec, Host: "local", Command: "echo hi"}
	type result struct {
		allow bool
		code  string
		by    string
	}
	done := make(chan result, 1)
	go func() {
		a, c, b := h.ask(context.Background(), ap)
		done <- result{a, c, b}
	}()
	// wait until pending
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if len(h.pendingList()) == 1 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if len(h.pendingList()) != 1 {
		t.Fatal("approval never became pending")
	}
	if !h.answer(proto.Decision{Op: proto.OpDecide, ID: "ap-1", Allow: true}, "dev-1:alice") {
		t.Fatal("first answer must win")
	}
	if h.answer(proto.Decision{Op: proto.OpDecide, ID: "ap-1", Allow: false}, "dev-2:bob") {
		t.Fatal("second answer must be refused")
	}
	select {
	case r := <-done:
		if !r.allow || r.code != "" || r.by != "dev-1:alice" {
			t.Fatalf("ask result = %+v", r)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("ask never returned")
	}
	deadline = time.Now().Add(time.Second)
	for time.Now().Before(deadline) && len(events) < 2 {
		time.Sleep(5 * time.Millisecond)
	}
	if len(events) != 2 || events[0].Type != proto.EventApprovalRequest || events[1].Type != proto.EventApprovalClosed {
		t.Fatalf("emitted events = %+v", events)
	}
	if events[1].By != "dev-1:alice" || events[1].Decision != "allow" {
		t.Fatalf("closed event = %+v", events[1])
	}
}
