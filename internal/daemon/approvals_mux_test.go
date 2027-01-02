package daemon_test

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/wire"
)

// writeRaw sends one hand-built NDJSON request line (ops whose body is not a
// proto.Request: subscribe, decide with its approval id).
func (m *muxConn) writeRaw(line string) {
	m.t.Helper()
	if _, err := m.conn.Write([]byte(line + "\n")); err != nil {
		m.t.Fatalf("write: %v", err)
	}
}

type approvalPayload struct {
	Type     string          `json:"type"`
	ID       string          `json:"id"`
	Approval *proto.Approval `json:"approval"`
	By       string          `json:"by"`
	Decision string          `json:"decision"`
}

// waitResponse reads frames until the response with the given id shows up,
// collecting any approval events it passed on the way.
func (m *muxConn) waitResponse(id string) (proto.Response, []proto.Event) {
	m.t.Helper()
	var events []proto.Event
	for i := 0; i < 80; i++ {
		f := m.read()
		switch f.Kind {
		case wire.KindResponse:
			if f.Response != nil && f.Response.ID == id {
				return f.Response.Resp, events
			}
		case wire.KindEvent:
			if f.Event != nil && f.Event.Topic == wire.TopicApprovals {
				var p approvalPayload
				if err := json.Unmarshal(f.Event.Event, &p); err == nil {
					events = append(events, proto.Event{Type: p.Type, ID: p.ID, Approval: p.Approval, By: p.By, Decision: p.Decision})
				}
			}
		}
	}
	m.t.Fatalf("no response for %q", id)
	return proto.Response{}, events
}

// waitEvent reads frames until an approvals-topic event of the given type
// arrives.
func (m *muxConn) waitEvent(wantType string) proto.Event {
	m.t.Helper()
	for i := 0; i < 80; i++ {
		f := m.read()
		if f.Kind != wire.KindEvent || f.Event == nil || f.Event.Topic != wire.TopicApprovals {
			continue
		}
		var p approvalPayload
		if err := json.Unmarshal(f.Event.Event, &p); err != nil {
			m.t.Fatalf("event payload: %v (%s)", err, f.Event.Event)
		}
		if p.Type == wantType {
			return proto.Event{Type: p.Type, ID: p.ID, Approval: p.Approval, By: p.By, Decision: p.Decision}
		}
	}
	m.t.Fatalf("no %q event on the approvals topic", wantType)
	return proto.Event{}
}

// subscribeApprovals opens a subscription to the approvals topic and returns
// once the server accepted it.
func subscribeApprovals(t *testing.T, m *muxConn) {
	t.Helper()
	m.writeRaw(`{"id":"sub-ap","op":"subscribe","topics":["approvals"]}`)
	resp, _ := m.waitResponse("sub-ap")
	if !resp.OK {
		t.Fatalf("subscribe approvals: %+v", resp.Error)
	}
}

// Approvals travel over the mux path: a subscriber sees approval_request, the
// pending list shows it, a human-only decide answers it (first answer wins,
// the second is approval_already_decided), the blocked call goes through, and
// approval_closed names who answered.
func TestApprovalsOverMux(t *testing.T) {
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

	done := make(chan proto.Response, 1)
	go func() {
		done <- h.call(t, proto.Request{Op: proto.OpExec, Host: "local",
			Command: []string{"echo", "hi"}, RequireApproval: true})
	}()

	reqEv := sub.waitEvent(proto.EventApprovalRequest)
	if reqEv.Approval == nil || reqEv.Approval.ID == "" {
		t.Fatalf("approval_request carries no approval: %+v", reqEv)
	}
	apID := reqEv.Approval.ID

	// approval_list shows the pending approval.
	ctl.writeRaw(`{"id":"c-list","op":"approval_list"}`)
	listResp, _ := ctl.waitResponse("c-list")
	if !listResp.OK {
		t.Fatalf("approval_list: %+v", listResp.Error)
	}
	found := false
	for _, ap := range listResp.Approvals {
		if ap.ID == apID {
			found = true
		}
	}
	if !found {
		t.Fatalf("approval_list lacks %q: %+v", apID, listResp.Approvals)
	}

	// First answer wins.
	ctl.writeRaw(`{"id":"c-yes","op":"decide","approval":"` + apID + `","allow":true}`)
	yes, _ := ctl.waitResponse("c-yes")
	if !yes.OK {
		t.Fatalf("decide: %+v", yes.Error)
	}
	// A second answer gets approval_already_decided.
	ctl.writeRaw(`{"id":"c-again","op":"decide","approval":"` + apID + `","allow":false}`)
	again, _ := ctl.waitResponse("c-again")
	if again.Error == nil || again.Error.Code != proto.ErrAlreadyDecided {
		t.Fatalf("second decide = %+v, want %s", again.Error, proto.ErrAlreadyDecided)
	}

	var execResp proto.Response
	select {
	case execResp = <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the approved exec never returned")
	}
	if !execResp.OK {
		t.Fatalf("approved exec failed: %+v", execResp.Error)
	}

	closed := sub.waitEvent(proto.EventApprovalClosed)
	if closed.ID != apID || closed.Decision != "allow" {
		t.Fatalf("approval_closed = %+v", closed)
	}
	if !strings.HasPrefix(closed.By, "local") {
		t.Fatalf("approval_closed.by = %q, want the answering device", closed.By)
	}

	// The audit row names the device and who answered.
	row := lastAuditEntry(t, h)
	if row == nil {
		t.Fatal("no audit entry written")
	}
	for _, key := range []string{"device_id", "device_name", "device_kind", "caps", "user", "approval_by"} {
		if _, ok := row[key]; !ok {
			t.Fatalf("audit row lacks %q: %v", key, row)
		}
	}
	if row["device_kind"] != "local" || row["device_id"] != "local" {
		t.Fatalf("audit identity = %v/%v", row["device_id"], row["device_kind"])
	}
	if by, _ := row["approval_by"].(string); !strings.HasPrefix(by, "local") {
		t.Fatalf("approval_by = %v, want the answering device", row["approval_by"])
	}
}

// Nobody subscribed and no front end attached: approval_unavailable, exit 5.
func TestApprovalUnavailableWithoutAnyFrontEnd(t *testing.T) {
	h := newHarnessCfg(t, harnessCfg{approval: "auto"})
	resp := h.call(t, proto.Request{Op: proto.OpExec, Host: "local",
		Command: []string{"echo", "hi"}, RequireApproval: true})
	if resp.Error == nil || resp.Error.Code != proto.ErrApprovalUnavailable {
		t.Fatalf("error = %+v, want %s", resp.Error, proto.ErrApprovalUnavailable)
	}
	if got := resp.ExitCodeFor(); got != proto.ExitBlocked {
		t.Fatalf("exit = %d, want %d", got, proto.ExitBlocked)
	}
}

// Someone is subscribed but nobody answers: approval_timeout, exit 124.
func TestApprovalTimeoutOnMux(t *testing.T) {
	h := newHarnessCfg(t, harnessCfg{approval: "auto", approvalAfter: "1s"})
	sub := dialMux(t, h.ep)
	if ack := sub.hello(wire.Proto); !ack.OK {
		t.Fatalf("hello: %+v", ack.Error)
	}
	subscribeApprovals(t, sub)

	done := make(chan proto.Response, 1)
	go func() {
		done <- h.call(t, proto.Request{Op: proto.OpExec, Host: "local",
			Command: []string{"echo", "hi"}, RequireApproval: true})
	}()
	sub.waitEvent(proto.EventApprovalRequest)

	var resp proto.Response
	select {
	case resp = <-done:
	case <-time.After(15 * time.Second):
		t.Fatal("the exec never timed out")
	}
	if resp.Error == nil || resp.Error.Code != proto.ErrApprovalTimeout {
		t.Fatalf("error = %+v, want %s", resp.Error, proto.ErrApprovalTimeout)
	}
	if got := resp.ExitCodeFor(); got != proto.ExitTimeout {
		t.Fatalf("exit = %d, want %d", got, proto.ExitTimeout)
	}
}

// lastAuditEntry reads the last JSON object of the harness audit log (the
// harness keeps it beside its work directory).
func lastAuditEntry(t *testing.T, h *harness) map[string]any {
	t.Helper()
	path := filepath.Join(filepath.Dir(h.workDir), "audit.log")
	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("open audit log %s: %v", path, err)
	}
	defer f.Close()
	var last string
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for sc.Scan() {
		if line := strings.TrimSpace(sc.Text()); line != "" {
			last = line
		}
	}
	if last == "" {
		return nil
	}
	var row map[string]any
	if err := json.Unmarshal([]byte(last), &row); err != nil {
		t.Fatalf("audit line: %v", err)
	}
	return row
}
