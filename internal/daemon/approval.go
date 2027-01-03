package daemon

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"sort"
	"sync"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// approvalHub is the human-in-the-loop channel: front ends (the GUI) attach
// once and receive approval requests; the AI's call blocks until one answers.
//
// The daemon does not trust an attached front end for anything except a yes or
// a no, and it never sends it a credential.
type approvalHub struct {
	mu      sync.Mutex
	clients map[*approvalClient]struct{}
	pending map[string]*pendingApproval
	timeout time.Duration
	log     *log.Logger
	redact  func(string) string
	// emit publishes one approval event to the mux event bus (topic
	// approvals); haveMux reports whether any mux connection is subscribed to
	// that topic. Both are set by New; nil means "legacy attach only".
	emit    func(proto.Event)
	haveMux func() bool
}

// decisionMsg is what an answerer sends down the pending channel: the yes/no
// and who said it. code is set when the hub itself closes the ask (the vault
// was locked): the refusal carries that code instead of approval_denied.
type decisionMsg struct {
	allow bool
	by    string
	code  string
}

type approvalClient struct {
	conn net.Conn
	send chan proto.Event
	role string
}

// pendingApproval is the reply channel for one outstanding approval, so an
// answer from any front end reaches the ask that is waiting for it. ap is the
// request itself, kept so approval_list can show what is waiting.
type pendingApproval struct {
	ch chan decisionMsg
	ap proto.Approval
}

func newApprovalHub(timeout time.Duration, lg *log.Logger) *approvalHub {
	if timeout <= 0 {
		timeout = 120 * time.Second
	}
	return &approvalHub{
		clients: map[*approvalClient]struct{}{},
		pending: map[string]*pendingApproval{},
		timeout: timeout,
		log:     lg,
	}
}

// serve runs one attached connection until it closes. role is proto.RoleGUI
// or proto.RoleAgent; empty means GUI.
func (h *approvalHub) serve(conn net.Conn, role string) {
	if role == "" {
		role = proto.RoleGUI
	}
	c := &approvalClient{conn: conn, send: make(chan proto.Event, 16), role: role}
	h.mu.Lock()
	h.clients[c] = struct{}{}
	n := len(h.clients)
	h.mu.Unlock()
	h.logEvent(logInfo, "approval", "front end attached", "connected", n)

	defer func() {
		h.mu.Lock()
		delete(h.clients, c)
		left := len(h.clients)
		h.mu.Unlock()
		_ = conn.Close()
		// A detaching front end does NOT abort pending approvals: another
		// front end (or a mux subscriber) may still answer, and design #414
		// wants them to live until answered or timed out.
		h.logEvent(logInfo, "approval", "front end detached", "connected", left)
	}()

	enc := json.NewEncoder(conn)
	enc.SetEscapeHTML(false)
	// Acknowledge so the client knows the stream is live.
	_ = enc.Encode(proto.Response{OK: true, Action: proto.OpAttach})

	readerDone := make(chan struct{})
	go func() {
		defer close(readerDone)
		dec := json.NewDecoder(conn)
		for {
			var d proto.Decision
			if err := dec.Decode(&d); err != nil {
				return
			}
			if d.Op == proto.OpDecide {
				h.answer(d, "local")
			}
		}
	}()

	for {
		select {
		case ev := <-c.send:
			_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
			if err := enc.Encode(ev); err != nil {
				return
			}
		case <-readerDone:
			// Deliver anything still queued before leaving.
			for {
				select {
				case ev := <-c.send:
					_ = enc.Encode(ev)
				default:
					return
				}
			}
		}
	}
}

// ask publishes an approval request and waits for a decision, a timeout or the
// caller giving up. It returns the protocol error code when refused.
//
// The request goes to the desktop window when one is attached: its window is
// the human's, and the on-demand agent only draws dialogs when no GUI is
// running. With no front end at all the answer is immediate.
func (h *approvalHub) ask(ctx context.Context, ap proto.Approval) (allow bool, code string, by string) {
	h.mu.Lock()
	audience := h.audienceLocked()
	mux := h.haveMux != nil && h.haveMux()
	if len(audience) == 0 && !mux {
		h.mu.Unlock()
		return false, proto.ErrApprovalUnavailable, ""
	}
	ch := make(chan decisionMsg, 1)
	h.pending[ap.ID] = &pendingApproval{ch: ch, ap: ap}
	h.mu.Unlock()

	defer func() {
		h.mu.Lock()
		delete(h.pending, ap.ID)
		h.mu.Unlock()
		decision := "deny"
		if allow {
			decision = "allow"
		}
		closed := proto.Event{Type: proto.EventApprovalClosed, ID: ap.ID, By: by, Decision: decision}
		h.sendTo(audience, closed)
		if h.emit != nil {
			h.emit(closed)
		}
	}()

	req := proto.Event{Type: proto.EventApprovalRequest, ID: ap.ID, Approval: &ap}
	h.sendTo(audience, req)
	if h.emit != nil {
		h.emit(req)
	}

	timer := time.NewTimer(h.timeout)
	defer timer.Stop()

	select {
	case d := <-ch:
		if d.allow {
			return true, "", d.by
		}
		if d.code != "" {
			return false, d.code, d.by
		}
		return false, proto.ErrApprovalDenied, d.by
	case <-timer.C:
		h.logEvent(logWarn, "approval", "approval timed out",
			"id", ap.ID, "host", ap.Host, "timeout", h.timeout)
		return false, proto.ErrApprovalTimeout, ""
	case <-ctx.Done():
		return false, proto.ErrApprovalTimeout, ""
	}
}

// pendingList returns every approval still waiting for an answer, in id
// order (deterministic; proto.Approval carries no creation time, so the order
// says nothing about age). It is the answer to the approval_list op.
func (h *approvalHub) pendingList() []proto.Approval {
	h.mu.Lock()
	type entry struct {
		id string
		ap proto.Approval
	}
	out := make([]entry, 0, len(h.pending))
	for id, p := range h.pending {
		out = append(out, entry{id: id, ap: p.ap})
	}
	h.mu.Unlock()
	sort.Slice(out, func(i, j int) bool { return out[i].id < out[j].id })
	aps := make([]proto.Approval, 0, len(out))
	for _, e := range out {
		aps = append(aps, e.ap)
	}
	return aps
}

// answer delivers one decision to the waiting ask and reports whether this
// answer won: the first one does, a later one gets approval_already_decided
// from the caller. by names who answered ("device_id:device_name", or "local"
// for a locally attached front end).
func (h *approvalHub) answer(d proto.Decision, by string) bool {
	h.mu.Lock()
	p, ok := h.pending[d.ID]
	if !ok {
		h.mu.Unlock()
		return false
	}
	// First answer wins: the pending entry is taken out of the map under the
	// lock, so a second answer (however close behind) finds nothing to take.
	delete(h.pending, d.ID)
	h.mu.Unlock()
	p.ch <- decisionMsg{allow: d.Allow, by: by} // buffered (1): never blocks
	return true
}

// abortPending refuses every approval still waiting, with code as the refusal
// and who as the one who closed it (the closed event says so), and reports how
// many it closed. Locking the vault does this (lockVault): decide and
// approval_list sit behind the lock gate (net.go lockedRefuses), so a pending
// approval could only hang until its timeout. The entry leaves the map under
// the lock, so a decide racing this finds nothing and gets
// approval_already_decided.
func (h *approvalHub) abortPending(code, by string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := 0
	for id, p := range h.pending {
		select {
		case p.ch <- decisionMsg{allow: false, by: by, code: code}: // buffered (1)
			delete(h.pending, id)
			n++
		default:
		}
	}
	return n
}

// audienceLocked returns the front ends that should see a new approval: every
// attached GUI, or every agent when no GUI is attached. h.mu must be held.
func (h *approvalHub) audienceLocked() []*approvalClient {
	var guis, agents []*approvalClient
	for c := range h.clients {
		if c.role == proto.RoleAgent {
			agents = append(agents, c)
		} else {
			guis = append(guis, c)
		}
	}
	if len(guis) > 0 {
		return guis
	}
	return agents
}

func (h *approvalHub) sendTo(clients []*approvalClient, ev proto.Event) {
	for _, c := range clients {
		select {
		case c.send <- ev:
		default: // a stalled front end must not block the daemon
		}
	}
}

// closeAll drops every front end, which is what locking does.
func (h *approvalHub) logEvent(level, module, msg string, kv ...any) {
	if h == nil || h.log == nil {
		return
	}
	clean := make([]any, len(kv))
	copy(clean, kv)
	if h.redact != nil {
		for i := 1; i < len(clean); i += 2 {
			clean[i] = h.redact(fmt.Sprint(clean[i]))
		}
	}
	logEvent(h.log, level, module, "", msg, clean...)
}

func (h *approvalHub) closeAll() {
	h.mu.Lock()
	clients := make([]*approvalClient, 0, len(h.clients))
	for c := range h.clients {
		clients = append(clients, c)
	}
	h.mu.Unlock()
	for _, c := range clients {
		_ = c.conn.Close()
	}
}

func newID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return hex.EncodeToString([]byte(time.Now().Format(time.RFC3339Nano)))
	}
	return hex.EncodeToString(b[:])
}
