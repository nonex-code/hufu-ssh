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
	// id is the registry entry id this connection belongs to (set by
	// loadServers); ownerID falls back to the address form when a test does not
	// set it.
	id string

	mu       sync.Mutex
	state    ConnState
	reason   string
	caps     []string
	version  string
	unlocked bool
	asked    map[string]bool // approval ids this connection brought in

	sess *ipc.MuxSession
	sub  *ipc.Subscription

	// The automatic re-dial: how many attempts have failed in a row, and the
	// pending timer (nil when none). Guarded by mu.
	attempt int
	timer   *time.Timer
	// closed is set when the window itself closed the session, so the end of
	// the event stream is not reported as the server going away.
	closed bool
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

// remoteSubscribe is the one call that opens a topic subscription on the mux
// session. It is a package variable so a test can answer without a server
// (remoteDo and remoteDecide are the same seam).
var remoteSubscribe = func(ctx context.Context, sess *ipc.MuxSession, topics []string) (*ipc.Subscription, error) {
	return sess.Subscribe(ctx, topics, nil)
}

// subscribeApprovals opens the approvals topic and pulls the approvals already
// waiting, so the inbox is complete the moment the server is (design #115).
// Connect calls it after the hello, and a successful unlock calls it again: a
// vault that was locked had no approval stream before (W8 A1).
func (rc *remoteConn) subscribeApprovals(ctx context.Context, a *App) {
	rc.mu.Lock()
	sess := rc.sess
	rc.mu.Unlock()
	if sess == nil {
		return
	}
	sub, err := remoteSubscribe(ctx, sess, []string{wire.TopicApprovals})
	if err != nil {
		// The connection is up; without the approvals topic the inbox simply
		// gets no new rows.
		rc.mu.Lock()
		rc.reason = err.Error()
		rc.mu.Unlock()
		return
	}
	rc.mu.Lock()
	rc.sub = sub
	rc.mu.Unlock()
	go rc.drain(a, sub)

	if resp, derr := remoteDo(ctx, sess, proto.Request{Op: "approval_list"}); derr == nil && resp.OK {
		for _, ap := range resp.Approvals {
			ap := ap
			rc.mu.Lock()
			rc.asked[ap.ID] = true
			rc.mu.Unlock()
			a.onMain(func() { a.addPending(ap, rc.ownerID()) })
		}
	}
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
	// The connection is up: the backoff starts over for the next failure, and
	// a stream ending means the server went away again.
	rc.resetRetry()
	rc.mu.Lock()
	rc.closed = false
	rc.mu.Unlock()
	info := sess.Info
	caps := append([]string(nil), info.Device.Caps...)
	rc.mu.Lock()
	rc.sess = sess
	rc.mu.Unlock()
	rc.set(connStateFromHello(info), "", caps, info.Server.Version, info.Unlocked)

	rc.subscribeApprovals(ctx, a)
	return nil
}

// drain turns the approvals topic into the window's own pending list: the same
// a.pending the embedded attach stream feeds, so the popup, the inbox page and
// the picker's count all read one list.
func (rc *remoteConn) drain(a *App, sub *ipc.Subscription) {
	for ev := range sub.Events {
		if ev.Err != nil {
			// Continuity lost (the topic's epoch moved, or the session died):
			// the stream is over, and the window must stop saying it is
			// connected.
			rc.lost(a, ev.Err.Error())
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
			a.onMain(func() { a.addPending(ap, rc.ownerID()) })
		case proto.EventApprovalClosed:
			id, by, decision := pe.ID, pe.By, pe.Decision
			rc.mu.Lock()
			delete(rc.asked, id)
			rc.mu.Unlock()
			a.onMain(func() {
				a.noteAnswered(by, decision)
				a.dropPending(id)
			})
		}
	}
	// The channel closes when the session ends. A close the window asked for
	// (Close, on teardown) means nothing to say; anything else is the server
	// going away while the band still said 已连接.
	rc.lost(a, "")
}

// lost puts the connection back to offline when its event stream ends without
// the window asking for it (#521): the band then says so and offers 重连, and
// the backoff dials again for as long as this server is the one in front.
func (rc *remoteConn) lost(a *App, reason string) {
	rc.mu.Lock()
	closed := rc.closed
	rc.mu.Unlock()
	if closed {
		return
	}
	if reason == "" {
		reason = tr("与服务端的事件流已断开")
	}
	rc.set(ConnOffline, reason, nil, "", false)
	rc.scheduleRetry(func() { a.onMain(func() { a.redialRemote(rc.addr) }) })
	a.onMain(func() { a.invalidate() })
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
	// Our own close: the end of the event stream is not the server going away.
	rc.closed = true
	rc.mu.Unlock()
	rc.resetRetry()
	if sub != nil {
		_ = sub.Close()
	}
	if sess != nil {
		_ = sess.Close()
	}
}

// scheduleRetry queues the next dial after the backoff (2s, 5s, then 15s). A
// pending timer is replaced, never stacked.
func (rc *remoteConn) scheduleRetry(redial func()) {
	rc.mu.Lock()
	if rc.timer != nil {
		rc.timer.Stop()
		rc.timer = nil
	}
	d := backoffFor(rc.attempt)
	rc.attempt++
	rc.timer = time.AfterFunc(d, func() {
		rc.mu.Lock()
		rc.timer = nil
		rc.mu.Unlock()
		redial()
	})
	rc.mu.Unlock()
}

// resetRetry stops a pending retry and starts the backoff over: the human
// asked to dial now, so the next failure pauses for the short first step.
func (rc *remoteConn) resetRetry() {
	rc.mu.Lock()
	if rc.timer != nil {
		rc.timer.Stop()
		rc.timer = nil
	}
	rc.attempt = 0
	rc.mu.Unlock()
}

// remoteDo is the one call that sends a plain request on the mux session. It is
// a package variable so a test can answer without a server (remoteDecide is
// the same seam for decide).
var remoteDo = func(ctx context.Context, sess *ipc.MuxSession, req proto.Request) (proto.Response, error) {
	return sess.Do(ctx, req)
}

// LockVault asks the server to drop the vault key: the vault goes back to
// locked while the process and the listener stay up (proto 2: vault_lock, admin
// and human-only). It is a plain request, so Do carries it unchanged.
func (rc *remoteConn) LockVault() error {
	rc.mu.Lock()
	sess := rc.sess
	rc.mu.Unlock()
	if sess == nil {
		return errRemoteNotConnected
	}
	ctx, cancel := context.WithTimeout(context.Background(), remoteAnswerTimeout)
	defer cancel()
	resp, err := remoteDo(ctx, sess, proto.Request{Op: "vault_lock"})
	if err != nil {
		return err
	}
	if resp.Error != nil {
		return errors.New(resp.Error.Code + ": " + resp.Error.Message)
	}
	rc.set(ConnLocked, "", nil, "", false)
	return nil
}

// remoteUnlockCall is the one call that sends a passphrase to the server: the
// mux session's Unlock puts {op:"unlock", passphrase} on the connection
// (internal/ipc: MuxSession.Unlock). It is a package variable so a test can
// answer without a server.
var remoteUnlockCall = func(ctx context.Context, sess *ipc.MuxSession, passphrase string) (proto.Response, error) {
	return sess.Unlock(ctx, passphrase)
}

// Unlock opens the server's vault. The passphrase goes straight onto the
// connection and is not kept: the caller clears its own field right after.
func (rc *remoteConn) Unlock(passphrase string) error {
	rc.mu.Lock()
	sess := rc.sess
	rc.mu.Unlock()
	if sess == nil {
		return errRemoteNotConnected
	}
	ctx, cancel := context.WithTimeout(context.Background(), remoteAnswerTimeout)
	defer cancel()
	resp, err := remoteUnlockCall(ctx, sess, passphrase)
	if err != nil {
		return err
	}
	if resp.Error != nil {
		return errors.New(resp.Error.Code + ": " + resp.Error.Message)
	}
	// The server's vault is open now: the connection reads as connected again
	// (the caps and the version came with the hello and stay).
	rc.set(ConnConnected, "", nil, "", true)
	return nil
}

// remoteUnlock asks the server to open its vault with the passphrase the human
// typed in the band. Only a device with admin is offered the prompt (the band
// checks); the server decides in the end (allow_remote_unlock, human-only).
func (a *App) remoteUnlock() {
	e := a.currentServer()
	if e == nil {
		return
	}
	rc, ok := e.conn.(*remoteConn)
	if !ok {
		return
	}
	pw := a.unlockPass
	// Never keep the passphrase: the field is cleared before the request goes
	// out, so a failed unlock leaves nothing behind.
	a.unlockPass = ""
	a.unlockPrompt = false
	a.invalidate()
	if pw == "" {
		a.unlockNote = tr("解锁没有送到服务端：") + tr("口令为空")
		a.invalidate()
		return
	}
	go func() {
		err := rc.Unlock(pw)
		a.onMain(func() {
			if err != nil {
				a.unlockNote = tr("解锁没有送到服务端：") + err.Error()
				a.invalidate()
				return
			}
			a.unlockNote = ""
			a.invalidate()
		})
		if err != nil {
			return
		}
		// A locked vault had no approvals stream (the server could not read
		// the catalogue, so nothing could ask). Unlocking opens it: subscribe
		// and pull what is already waiting (W8 A1).
		ctx, cancel := context.WithTimeout(context.Background(), remoteAnswerTimeout)
		defer cancel()
		rc.subscribeApprovals(ctx, a)
	}()
}

// askUnlock shows the passphrase row under the band's locked state: the one
// place the prompt belongs is next to the sentence that says the vault is
// locked (MEMORY #1), not a dialog of its own.
func (a *App) askUnlock() {
	a.unlockPrompt = true
	a.unlockNote = ""
	a.invalidate()
}

// cancelUnlock hides the prompt and forgets anything typed.
func (a *App) cancelUnlock() {
	a.unlockPrompt = false
	a.unlockPass = ""
	a.invalidate()
}

// remoteLockVault is the settings page's 锁定服务端 vault: the vault goes back
// to locked and the next hello says so (the band shows it).
func (a *App) remoteLockVault() {
	e := a.currentServer()
	if e == nil {
		return
	}
	rc, ok := e.conn.(*remoteConn)
	if !ok {
		return
	}
	if err := rc.LockVault(); err != nil {
		a.unlockNote = tr("锁库没有送到服务端：") + err.Error()
		a.invalidate()
		return
	}
	a.unlockNote = ""
	a.invalidate()
}

// ownerID is the server id an approval from this connection is filed under:
// the registry entry it belongs to, or the address form a test builds.
func (rc *remoteConn) ownerID() string {
	if rc.id != "" {
		return rc.id
	}
	return "tls:" + rc.addr
}

// newRemoteConnFor is newRemoteConn for a registry entry: the connection
// remembers which entry it belongs to, so an approval it brings in is filed
// under that server (W8 UI-1).
func newRemoteConnFor(id, addr string) *remoteConn {
	rc := newRemoteConn(addr)
	rc.id = id
	return rc
}
