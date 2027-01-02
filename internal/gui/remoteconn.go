package gui

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/ipc"
	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/wire"
)

// remoteDialTimeout bounds one dial + hello of a paired remote server. The
// window stays usable while it runs: the state band says "重连中".
const remoteDialTimeout = 15 * time.Second

// remoteConn is the serverConn of a paired remote server: one mux session to
// it (internal/ipc.DialMux: the pin, the device certificate and the hello all
// happen there) and the state the picker, the band and the capability gates
// read. The embedded server keeps placeholderConn: its local IPC path and the
// in-process attach stream are unchanged.
type remoteConn struct {
	addr string

	mu       sync.Mutex
	state    ConnState
	reason   string
	caps     []string
	version  string
	unlocked bool
	asked    map[string]bool // approval ids this connection brought in

	sess *ipc.MuxSession
	sub  *ipc.Subscription
}

// newRemoteConn is a paired remote server that has not been dialed yet: the
// entry starts offline and connectRemote moves it along.
func newRemoteConn(addr string) *remoteConn {
	return &remoteConn{addr: addr, state: ConnOffline, asked: map[string]bool{}}
}

func (rc *remoteConn) State() ConnState {
	rc.mu.Lock()
	defer rc.mu.Unlock()
	return rc.state
}

func (rc *remoteConn) Reason() string {
	rc.mu.Lock()
	defer rc.mu.Unlock()
	return rc.reason
}

func (rc *remoteConn) Pending() int {
	rc.mu.Lock()
	defer rc.mu.Unlock()
	return len(rc.asked)
}

// Caps is the device capability list the server's hello carried, or nil when
// no hello has answered yet. The capability gates read this first, so the
// window degrades on what the server actually granted, never on what
// servers.json remembers.
func (rc *remoteConn) Caps() []string {
	rc.mu.Lock()
	defer rc.mu.Unlock()
	if len(rc.caps) == 0 {
		return nil
	}
	return append([]string(nil), rc.caps...)
}

// Version is the server version from hello ("" when not connected).
func (rc *remoteConn) Version() string {
	rc.mu.Lock()
	defer rc.mu.Unlock()
	return rc.version
}

// set publishes one state: the band and the picker read it on the next frame.
func (rc *remoteConn) set(st ConnState, reason string, caps []string, version string, unlocked bool) {
	rc.mu.Lock()
	rc.state, rc.reason = st, reason
	if caps != nil {
		rc.caps = caps
	}
	if version != "" {
		rc.version = version
	}
	rc.unlocked = unlocked
	rc.mu.Unlock()
}

// connStateFromDialError maps a failed dial / hello onto the state the band
// shows. It is a pure function so the mapping is testable without a server.
//
//   - ErrAuthFailed: the server answered and refused us (pin mismatch, revoked
//     or unknown device, or this machine is not paired at all) -> 未认证;
//   - ErrNoDaemon: nothing accepted the connection -> 离线;
//   - unsupported: the protocol versions do not meet -> 版本不匹配;
//   - anything else: 离线 with the error's own words (never a bare "failed").
func connStateFromDialError(err error) (ConnState, string) {
	if err == nil {
		return ConnConnected, ""
	}
	msg := err.Error()
	switch {
	case errors.Is(err, ipc.ErrAuthFailed):
		return ConnUnauth, msg
	case errors.Is(err, ipc.ErrNoDaemon):
		return ConnOffline, msg
	case errors.Is(err, ipc.ErrVersionMismatch), strings.HasPrefix(msg, proto.ErrUnsupported+":"):
		return ConnVersionMismatch, msg
	}
	return ConnOffline, msg
}

// connStateFromHello is the state a completed hello puts the connection in:
// a locked server's vault is a state of its own (reads still work), and an
// open vault is simply connected.
func connStateFromHello(info wire.ServerInfo) ConnState {
	if !info.Unlocked {
		return ConnLocked
	}
	return ConnConnected
}

// Connect dials the server and performs the hello exchange, then subscribes to
// the approvals topic. The hello's device capabilities and unlocked flag are
// what the window turns into its state and its capability gates.
func (rc *remoteConn) Connect(ctx context.Context, a *App) error {
	sess, err := ipc.DialMux(ctx, ipc.FromAddr(ipc.NetworkTLS+"://"+rc.addr))
	if err != nil {
		st, reason := connStateFromDialError(err)
		rc.set(st, reason, nil, "", false)
		return err
	}
	info := sess.Info
	caps := append([]string(nil), info.Device.Caps...)
	rc.mu.Lock()
	rc.sess = sess
	rc.mu.Unlock()
	rc.set(connStateFromHello(info), "", caps, info.Server.Version, info.Unlocked)

	sub, err := sess.Subscribe(ctx, []string{wire.TopicApprovals}, nil)
	if err != nil {
		// The connection is up (the state above stays true); without the
		// approvals topic the inbox simply gets no new rows.
		rc.mu.Lock()
		rc.reason = err.Error()
		rc.mu.Unlock()
		return nil
	}
	rc.mu.Lock()
	rc.sub = sub
	rc.mu.Unlock()
	go rc.drain(a, sub)

	// The subscription only carries what happens from now on: the approvals
	// already waiting come from approval_list, so the inbox is complete the
	// moment the connection is (design #115).
	if resp, derr := sess.Do(ctx, proto.Request{Op: "approval_list"}); derr == nil && resp.OK {
		for _, ap := range resp.Approvals {
			ap := ap
			rc.mu.Lock()
			rc.asked[ap.ID] = true
			rc.mu.Unlock()
			a.onMain(func() { a.addPending(ap) })
		}
	}
	return nil
}

// drain turns the approvals topic into the window's own pending list: the same
// a.pending the embedded attach stream feeds, so the popup, the inbox page and
// the picker's count all read one list.
func (rc *remoteConn) drain(a *App, sub *ipc.Subscription) {
	for ev := range sub.Events {
		if ev.Err != nil {
			// Continuity lost (the topic's epoch moved): stop rather than
			// pretend the stream is intact.
			rc.mu.Lock()
			rc.reason = ev.Err.Error()
			rc.mu.Unlock()
			return
		}
		var pe proto.Event
		if err := json.Unmarshal(ev.Payload, &pe); err != nil {
			continue
		}
		switch pe.Type {
		case proto.EventApprovalRequest:
			if pe.Approval == nil {
				continue
			}
			ap := *pe.Approval
			rc.mu.Lock()
			rc.asked[ap.ID] = true
			rc.mu.Unlock()
			a.onMain(func() { a.addPending(ap) })
		case proto.EventApprovalClosed:
			id := pe.ID
			rc.mu.Lock()
			delete(rc.asked, id)
			rc.mu.Unlock()
			a.onMain(func() { a.dropPending(id) })
		}
	}
}

// errRemoteNotConnected is the answer when the connection is gone before the
// decision could be sent: nothing was sent, so the approval stays pending.
var errRemoteNotConnected = errors.New("not connected to the server")

// remoteAnswerTimeout bounds one decide request.
const remoteAnswerTimeout = 15 * time.Second

// remoteDecide is the one call that puts a decision on the wire: the mux
// session's Decide sends {op:"decide", approval, allow} on the connection
// (internal/ipc: MuxSession.Decide, #501). It is a package variable so a test
// can answer without a server.
var remoteDecide = func(ctx context.Context, sess *ipc.MuxSession, id string, allow bool) (proto.Response, error) {
	return sess.Decide(ctx, id, allow)
}

// Owns reports whether the approval id came in on this connection.
func (rc *remoteConn) Owns(id string) bool {
	rc.mu.Lock()
	defer rc.mu.Unlock()
	return rc.asked[id]
}

// Answer sends one decision for an approval this connection brought in. A
// refused answer (approval_already_decided, approval_denied, ...) comes back
// as the server's own error code, so the inbox can say who won the race.
func (rc *remoteConn) Answer(id string, allow bool) error {
	rc.mu.Lock()
	sess := rc.sess
	rc.mu.Unlock()
	if sess == nil {
		return errRemoteNotConnected
	}
	ctx, cancel := context.WithTimeout(context.Background(), remoteAnswerTimeout)
	defer cancel()
	resp, err := remoteDecide(ctx, sess, id, allow)
	if err != nil {
		return err
	}
	if resp.Error != nil {
		return errors.New(resp.Error.Code + ": " + resp.Error.Message)
	}
	return nil
}

// Close ends the session and the subscription.
func (rc *remoteConn) Close() {
	rc.mu.Lock()
	sub, sess := rc.sub, rc.sess
	rc.sub, rc.sess = nil, nil
	rc.mu.Unlock()
	if sub != nil {
		_ = sub.Close()
	}
	if sess != nil {
		_ = sess.Close()
	}
}
