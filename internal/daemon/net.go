package daemon

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"sync"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/config"
	"github.com/nonex-code/hufu-ssh/internal/opcap"
	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/serverauth"
	"github.com/nonex-code/hufu-ssh/internal/vault"
	"github.com/nonex-code/hufu-ssh/internal/wire"
)

// NetworkOptions wires the network side of the server (the C/S mode). A nil
// *NetworkOptions on Options means "local endpoint only", which is today's
// daemon.
type NetworkOptions struct {
	// Addr is the TCP address the TLS listener binds (host:port).
	Addr string
	// TLS is the server-side tls.Config from internal/serverauth: TLS 1.3,
	// client certificate required, checked against the device ledger.
	TLS *tls.Config
	// Lookup maps a client certificate to a paired device.
	Lookup serverauth.DeviceLookup
	// ServerID and Schema come from server.json (internal/servconf) and are
	// reported in hello and server_info.
	ServerID string
	Schema   int
	// RemoteUnlock is the effective allow_remote_unlock switch: true only when
	// server.json was trusted (POSIX 0600) and, on Windows, never until the ACL
	// check exists.
	RemoteUnlock bool
	// DataDir is the server's data directory (where server.json and
	// pair-pending.json live). The pairing handler writes to it.
	DataDir string
	// Ledger is the pairing ledger shared with the TLS lookup; a device that
	// pairs is added here so its next connection authenticates.
	Ledger *DeviceLedger
}

// helloDeadline bounds how long a network connection may take to send its
// hello frame before the server closes it.
const helloDeadline = 3 * time.Second

// localDevice is the identity of a local IPC connection: the socket's
// permissions (0700/0600) or the pipe SDDL are its authentication, so it is
// the machine's own user, holding every capability.
func localDevice() wire.DeviceIdentity {
	caps := make([]string, 0, len(serverauth.AllCaps))
	for _, c := range serverauth.AllCaps {
		caps = append(caps, string(c))
	}
	name := ""
	for _, k := range []string{"USERNAME", "USER", "LOGNAME"} {
		if v := os.Getenv(k); v != "" {
			name = v
			break
		}
	}
	return wire.DeviceIdentity{ID: "local", Name: name, Kind: wire.DeviceLocal, Caps: caps}
}

// deviceOfConn reads the authenticated device off the connection itself —
// never off a request field.
func (s *Server) deviceOfConn(conn net.Conn, network string) (wire.DeviceIdentity, error) {
	if network != ipcNetworkTLS() {
		return localDevice(), nil
	}
	tc, ok := conn.(*tls.Conn)
	if !ok {
		return wire.DeviceIdentity{}, errors.New("tls connection expected")
	}
	if s.net == nil || s.net.Lookup == nil {
		return wire.DeviceIdentity{}, errors.New("no device ledger on this server")
	}
	st := tc.ConnectionState()
	dev, ok := serverauth.DeviceOf(&st, s.net.Lookup)
	if !ok {
		return wire.DeviceIdentity{}, errors.New("device certificate is not in the ledger")
	}
	return wire.DeviceIdentity{ID: dev.ID, Name: dev.Name, Kind: dev.Kind, Caps: dev.Caps}, nil
}

// serverInfo is the one structure hello's answer and the server_info op both
// return.
func (s *Server) serverInfo(dev wire.DeviceIdentity) wire.ServerInfo {
	info := wire.ServerInfo{
		Proto:     wire.Proto,
		MinProto:  wire.MinProto,
		Server:    wire.ServerIdentity{Version: versionValue()},
		Unlocked:  !s.vaultLocked(),
		ProtoCaps: wire.ProtoCaps,
		Epoch:     s.epochs,
		Device:    dev,
	}
	if s.net != nil {
		info.Server.ServerID = s.net.ServerID
		info.Server.Schema = s.net.Schema
	}
	return info
}

// lockedMessage is the ErrLocked text a caller sees. It used to tell the
// operator to unlock on the server machine with `hufu-ssh serve`, which the
// single-instance endpoint lock then refuses (a second serve on the same
// endpoint is ErrEndpointInUse): the working ways are to restart serve and
// enter the passphrase again, or the unlock op when remote unlock is on.
const lockedMessage = "the vault is locked: restart `hufu-ssh serve` on the server machine (Ctrl-C, then enter the master passphrase there), or send `unlock` when remote unlock is enabled"

// lockedRefuses reports whether a request must be refused because the vault
// is locked. The three ops that keep working are exactly the ones that ask
// about the server and the ones that can open it again.
func (s *Server) lockedRefuses(op string) bool {
	if !s.vaultLocked() {
		return false
	}
	switch op {
	case "server_info", "unlock", "vault_lock":
		return false
	}
	return true
}

// ipcNetworkTLS is the transport name of the TLS listener. It matches the name
// internal/ipc and internal/wire use; wire.LegacyAllowed refuses it.
func ipcNetworkTLS() string { return "tls" }

// muxConn is one mux connection as the served ops see it: the conn itself,
// the mutex every writer shares, the connection id (which owns the
// subscriptions it opened) and the authenticated device.
type muxConn struct {
	id      string
	conn    net.Conn
	writeMu *sync.Mutex
	dev     wire.DeviceIdentity
	sink    eventSink
	// local is true when the connection arrived on the local IPC transport
	// (unix socket or named pipe) rather than on the TLS listener. The local
	// transport is authenticated by the socket's own permissions, so the
	// local-only rules turn on it: unlock without allow_remote_unlock, and the
	// source a client declares in its hello (see source).
	local bool
	// source is the request source of this connection, settled once at hello
	// from the authenticated device — or, on the local transport only, from the
	// client name the hello declared (opcap.SourceForLocal). Never from a
	// request field.
	source string
}

// serveMux runs the mux path of a connection: the first frame must be a hello
// (within helloDeadline on a network connection), then requests carry ids and
// are answered with {id, done:true, resp}.
func (s *Server) serveMux(conn net.Conn, body io.Reader, first *wire.Frame, dev wire.DeviceIdentity, writeMu *sync.Mutex, local bool) {
	rd := wire.NewReader(body)
	if first.Kind != wire.KindHello || first.Hello == nil {
		_ = writeAck(conn, writeMu, &wire.HelloAck{Op: wire.OpHello, OK: false,
			Error: &proto.Error{Code: proto.ErrUsage, Message: "the first frame on this connection must be hello"}})
		return
	}
	if _, perr := wire.Negotiate(wire.Proto, wire.MinProto, first.Hello.Proto); perr != nil {
		_ = writeAck(conn, writeMu, &wire.HelloAck{Op: wire.OpHello, OK: false, Error: perr})
		s.serverLogEvent(logWarn, "daemon", "", "hello refused", "err", perr.Message)
		return
	}
	info := s.serverInfo(dev)
	if err := writeAck(conn, writeMu, &wire.HelloAck{Op: wire.OpHello, OK: true, ServerInfo: &info}); err != nil {
		return
	}
	// The hello deadline was for the first frame only; the connection may now
	// stay open as long as the client likes.
	_ = conn.SetDeadline(time.Now().Add(2 * time.Hour))

	// The source of the connection is settled here, once: the authenticated
	// device kind decides the source, except on the local transport where the
	// peer is the machine's own user and the hello may name the desktop window
	// (gui) or a script (cli). A TLS device cannot talk its way into gui: its
	// kind comes from the ledger and the client name is ignored there.
	src := opcap.SourceFor(dev.Kind)
	if local {
		src = opcap.SourceForLocal(first.Hello.Client.Name)
	}

	mc := &muxConn{id: newID(), conn: conn, writeMu: writeMu, dev: dev, local: local, source: src}
	mc.sink = func(f *wire.Frame) bool {
		writeMu.Lock()
		defer writeMu.Unlock()
		return wire.Encode(conn, f) == nil
	}
	defer s.bus.dropOwner(mc.id)
	defer s.sessions.detachOwner(mc.id)

	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	defer func() {
		cancel()
		wg.Wait()
	}()

	for {
		frame, err := rd.Next()
		if err != nil {
			return
		}
		switch frame.Kind {
		case wire.KindRequest:
			if frame.Request == nil || frame.Request.ID == "" {
				continue
			}
			// A frame carrying both id and sub is malformed: id belongs to a
			// request, sub to a stream or subscription.
			if hasSubField(frame.Raw) {
				_ = writeError(conn, writeMu, frame.Request.ID, proto.ErrUsage,
					"a frame may not carry both id and sub")
				return
			}
			req := frame.Request
			wg.Add(1)
			go func(id string, body proto.Request, raw json.RawMessage) {
				defer wg.Done()
				s.serveMuxRequest(ctx, mc, id, body, raw)
			}(req.ID, req.Request, frame.Raw)
		case wire.KindResponse, wire.KindStream, wire.KindEvent, wire.KindClosed:
			// Client-to-server frames of these kinds are ignored: streams and
			// subscriptions arrive in a later step.
		case wire.KindHello:
			// A second hello on the same connection is ignored.
		}
	}
}

// serveMuxRequest answers one request on the mux path.
func (s *Server) serveMuxRequest(ctx context.Context, mc *muxConn, id string, req proto.Request, raw json.RawMessage) {
	start := time.Now()
	conn, writeMu, dev := mc.conn, mc.writeMu, mc.dev
	reqID := newID()[:12]
	s.bumpLastUse()

	// The source of a network request is the authenticated device kind, never
	// the "source" field the client wrote: a paired mcp device that claims to
	// be a cli still follows the AI policy. On the local transport the hello's
	// client name chose between gui and cli when the connection opened (both
	// are human sources); a kind that maps to no source at all is refused
	// (fail closed). A muxConn built without serveMux (a unit test) has no
	// settled source yet, so its device kind is read then.
	src := mc.source
	if src == "" {
		src = opcap.SourceFor(dev.Kind)
	}
	if src == "" {
		resp := fail(proto.ErrAuth, "this device kind has no request source; refusing the request", req.Host)
		resp.Action = req.Op
		resp.DurationMs = time.Since(start).Milliseconds()
		s.record(ctx, req, resp, reqID)
		writeMu.Lock()
		_ = wire.Encode(conn, &wire.Frame{Kind: wire.KindResponse, Response: &wire.Response{ID: id, Resp: resp}})
		writeMu.Unlock()
		return
	}
	ctx = withRequestSource(ctx, src)
	ctx = withDevice(ctx, dev)
	ctx = withMuxStream(ctx, &muxStreamer{mc: mc, id: id})
	ctx, _ = withApproverSlot(ctx)

	resp, detail := s.muxDispatch(ctx, mc, id, req, raw)
	resp.Action = req.Op
	if resp.Host == "" {
		resp.Host = req.Host
	}
	resp.DurationMs = time.Since(start).Milliseconds()
	s.redactResponse(&resp)
	s.recordMux(ctx, mc, req, resp, detail, reqID)

	// server_info is answered with the hello structure (the same ServerInfo the
	// handshake carried); every other op answers with {id, done:true, resp}.
	if req.Op == "server_info" {
		info := s.serverInfo(dev)
		ack := &wire.HelloAck{Op: wire.OpHello, OK: resp.OK}
		if resp.OK {
			ack.ServerInfo = &info
		} else {
			ack.Error = resp.Error
		}
		_ = writeAck(conn, writeMu, ack)
		return
	}
	writeMu.Lock()
	err := wire.Encode(conn, &wire.Frame{Kind: wire.KindResponse, Response: &wire.Response{ID: id, Resp: resp}})
	writeMu.Unlock()
	if err != nil {
		s.serverLogEvent(logWarn, "daemon", "", "write response", "err", err)
	}
}

// muxDispatch applies the gates and runs one request. The second result is an
// optional audit Detail the handler wants on the row (the session ops use it).
func (s *Server) muxDispatch(ctx context.Context, mc *muxConn, id string, req proto.Request, raw json.RawMessage) (proto.Response, string) {
	dev := mc.dev
	if perr := s.muxGate(dev, req.Op); perr != nil {
		return proto.Response{Error: perr, Host: req.Host}, ""
	}
	if s.lockedRefuses(req.Op) {
		return fail(proto.ErrLocked, lockedMessage, req.Host), ""
	}
	switch req.Op {
	case "subscribe":
		return s.handleSubscribe(mc, id, raw), ""
	case "unsubscribe":
		return s.handleUnsubscribe(mc, raw), ""
	case "job_get", "job_list", "job_cancel", "cluster_run", "runbook_run":
		return s.handleJobOp(ctx, req, raw), ""
	case "session_open", "attach_session", "session_input", "session_resize", "session_lease", "session_close":
		return s.handleSessionOp(ctx, mc, req, raw)
	case "fs_list", "fs_stat", "fs_home", "fs_rename", "fs_mkdir", "fs_rm", "upload_dir", "download_dir", "write_string":
		return s.handleFSOp(ctx, mc, req, raw)
	case "forward_start", "forward_stop", "forward_list":
		resp := s.handleForwardOp(ctx, mc, req, raw)
		return resp, forwardAuditDetail(req.Op, resp)
	case "approval_list":
		return proto.Response{OK: true, Approvals: s.hub.pendingList()}, ""
	case "decide":
		return s.handleDecide(dev, raw), ""
	case "server_info":
		return proto.Response{OK: true, Host: req.Host}, ""
	case "unlock":
		return s.handleUnlock(dev, raw, mc.local), ""
	case "vault_lock":
		if err := s.lockVault(); err != nil {
			return fail(proto.ErrInternal, err.Error(), req.Host), ""
		}
		return proto.Response{OK: true, Host: req.Host}, ""
	}
	dctx, cancel := context.WithCancel(withDialSource(ctx, sourceFor(ctx, req)))
	defer cancel()
	resp := s.dispatch(dctx, req)
	// A catalogue edit names what it changed in the audit row's detail
	// (action + one-line summary). The summary never carries a secret value:
	// host_set_secret's summary names the field and the host only.
	detail := ""
	if req.Op == proto.OpConfigEdit && resp.Config != nil {
		detail = resp.Config.Action + ": " + resp.Config.Summary
	}
	return resp, detail
}

// handleDecide answers one pending approval from a mux connection. The gate
// has already checked the capability table (decide needs approve and is
// human-only); the first answer wins and a later one gets
// approval_already_decided.
func (s *Server) handleDecide(dev wire.DeviceIdentity, raw json.RawMessage) proto.Response {
	var body struct {
		Approval string `json:"approval"`
		Allow    *bool  `json:"allow"`
	}
	if err := json.Unmarshal(raw, &body); err != nil || body.Approval == "" || body.Allow == nil {
		return fail(proto.ErrUsage, "decide needs approval (the approval id) and allow (true or false)", "")
	}
	if !s.hub.answer(proto.Decision{Op: proto.OpDecide, ID: body.Approval, Allow: *body.Allow}, identityOf(dev)) {
		return fail(proto.ErrAlreadyDecided,
			"approval "+body.Approval+" is no longer pending: it was already answered, or it timed out", "")
	}
	return proto.Response{OK: true}
}

// handleUnlock opens the vault. Two callers may do it:
//
//   - a local IPC connection (local=true): the socket's permissions or the
//     pipe SDDL are its authentication, so the machine's own user may unlock
//     the vault the server is holding — no remote-unlock switch applies. This
//     is the way the desktop window unlocks a `serve` daemon now that the
//     window is a mux client.
//   - a paired device on the TLS listener: only while the server's
//     server.allow_remote_unlock switch is on (and the device is human with
//     admin, which the capability gate checked).
//
// The passphrase is read from the raw request line ("passphrase") and is never
// logged, never audited and never kept beyond the unlock.
//
// # create:true — the first vault
//
// A local connection may also send "create":true, which, when the vault file
// does not exist yet, seals a fresh empty catalogue with the passphrase it was
// given and unlocks it. That is how a daemon started without a vault
// (`server embedded --no-unlock`, a web-first install) gets its first vault
// from the window. create is honoured on the local transport only: a network
// device may neither find out whether a vault exists nor choose its passphrase.
// When the vault already exists create is ignored and the call is an ordinary
// unlock.
func (s *Server) handleUnlock(dev wire.DeviceIdentity, raw json.RawMessage, local bool) proto.Response {
	var body struct {
		Passphrase string `json:"passphrase"`
		Create     bool   `json:"create"`
	}
	if err := json.Unmarshal(raw, &body); err != nil || body.Passphrase == "" {
		return fail(proto.ErrUsage, "unlock needs a passphrase", "")
	}
	if !local {
		if body.Create {
			return fail(proto.ErrBlocked,
				"create is only honoured on the local IPC connection: a network device may not create the vault or pick its passphrase", "")
		}
		if s.net == nil || !s.net.RemoteUnlock {
			return fail(proto.ErrBlocked,
				"remote unlock is disabled on this server (allow_remote_unlock is off, or server.json is not trusted); unlock it locally with the desktop window or on the server machine", "")
		}
	}
	if !s.ownsVault {
		return fail(proto.ErrUnsupported,
			"this daemon holds no vault (a daemon started by the window's agent keeps the key in that process), so there is nothing to unlock here", "")
	}
	if s.unlockLimiter != nil && !s.unlockLimiter.Allow(dev.ID) {
		return fail(proto.ErrBlocked,
			fmt.Sprintf("too many unlock attempts; retry in %s", s.unlockLimiter.RetryAfter(dev.ID).Round(time.Second)), "")
	}
	if body.Create {
		if _, err := os.Stat(s.vaultPath); err != nil {
			if !os.IsNotExist(err) {
				return fail(proto.ErrInternal, "stat vault: "+err.Error(), "")
			}
			plain, perr := config.EmptyPayload()
			if perr != nil {
				return fail(proto.ErrInternal, "create vault: "+perr.Error(), "")
			}
			if serr := vault.Save(s.vaultPath, plain, body.Passphrase); serr != nil {
				return fail(proto.ErrConfig, "create vault: "+serr.Error(), "")
			}
			s.serverLogEvent(logInfo, "daemon", "", "vault created by a local unlock", "path", s.vaultPath)
		}
	}
	if err := s.unlockVault(body.Passphrase); err != nil {
		return fail(proto.ErrAuth, "wrong master password (or the vault is corrupted)", "")
	}
	return proto.Response{OK: true}
}

// serveLegacy runs the proto 1 path: one JSON request in, one JSON response
// out, exactly the bytes the CLI and the window have always exchanged. It is
// allowed on local IPC transports only.
func (s *Server) serveLegacy(conn net.Conn, bc *bufConn, raw json.RawMessage, network string) {
	if !wire.LegacyAllowed(network) {
		s.serverLogEvent(logWarn, "daemon", "", "legacy request refused on a network connection")
		return
	}
	var req proto.Request
	if err := json.Unmarshal(raw, &req); err != nil {
		s.serverLogEvent(logWarn, "daemon", "", "malformed request", "err", err)
		return
	}
	s.bumpLastUse()

	// A front end (the GUI) attaches once and keeps the connection open for
	// approval events, so it gets no deadline.
	if req.Op == proto.OpAttach {
		_ = conn.SetDeadline(time.Time{})
		s.hub.serve(bc, req.Role)
		return
	}
	if s.lockedRefuses(req.Op) {
		// A request refused because the vault is locked is still a request the
		// front end made: it lands in the trail like any other refusal, the way
		// the mux path's recordMux writes one (W8-A4).
		resp := fail(proto.ErrLocked, lockedMessage, req.Host)
		resp.Action = req.Op
		s.record(context.Background(), req, resp, newID()[:12])
		enc := json.NewEncoder(conn)
		enc.SetEscapeHTML(false)
		_ = enc.Encode(resp)
		return
	}
	release, err := s.acquireSlot(context.Background())
	if err != nil {
		return
	}
	resp := s.handle(bc, req)
	release()

	enc := json.NewEncoder(conn)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(resp); err != nil {
		s.serverLogEvent(logWarn, "daemon", "", "write response", "err", err)
	}
}

// bufConn lets the legacy path keep its json.Decoder on a connection whose
// first line has already been read through a buffered reader.
type bufConn struct {
	net.Conn
	r io.Reader
}

func (c *bufConn) Read(p []byte) (int, error) { return c.r.Read(p) }

// hasSubField reports whether the raw frame carries a "sub" field: such a
// frame is a stream or subscription frame, never a request.
func hasSubField(raw json.RawMessage) bool {
	var h struct {
		Sub string `json:"sub"`
	}
	if err := json.Unmarshal(raw, &h); err != nil {
		return false
	}
	return h.Sub != ""
}

func writeAck(conn net.Conn, mu *sync.Mutex, ack *wire.HelloAck) error {
	if mu != nil {
		mu.Lock()
		defer mu.Unlock()
	}
	return wire.Encode(conn, &wire.Frame{Kind: wire.KindHelloAck, HelloAck: ack})
}

func writeError(conn net.Conn, mu *sync.Mutex, id, code, msg string) error {
	if mu != nil {
		mu.Lock()
		defer mu.Unlock()
	}
	return wire.Encode(conn, &wire.Frame{Kind: wire.KindResponse,
		Response: &wire.Response{ID: id, Resp: proto.Response{Error: &proto.Error{Code: code, Message: msg}}}})
}

// opFromRaw reads the "op" field of a raw frame without decoding the rest.
func opFromRaw(raw json.RawMessage) string {
	var h struct {
		Op string `json:"op"`
	}
	_ = json.Unmarshal(raw, &h)
	return h.Op
}
