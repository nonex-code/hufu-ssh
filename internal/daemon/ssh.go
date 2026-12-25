package daemon

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"

	"github.com/nonex-code/hufu-ssh/internal/config"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// dial opens an authenticated SSH connection. human says whether the caller can
// put a host key question in front of a person (the window's own calls) or
// whether it must trust an unpinned key on first use (anything over the socket).
// The returned conn owns every TCP connection in the jump chain and must be
// closed by the caller.
func (s *Server) dial(ctx context.Context, h *config.Host, human bool) (*conn, error) {
	c, _, err := s.dialChain(ctx, h, human)
	return c, err
}

// dialChain opens the ProxyJump chain (if any) and returns the final client,
// the jump aliases used, and the full connection. Every intermediate client is
// kept alive because the next hop's channel rides over it.
func (s *Server) dialChain(ctx context.Context, h *config.Host, human bool) (*conn, []string, error) {
	release, err := s.acquireHostDial(ctx, h.Alias)
	if err != nil {
		return nil, nil, err
	}
	defer release()

	chain, path, err := s.jumpChain(h)
	if err != nil {
		return nil, nil, err
	}

	first, err := s.dialDirect(ctx, chain[0], human)
	if err != nil {
		if chain[0].Alias != h.Alias {
			return nil, nil, hopError(chain[0].Alias, true, err)
		}
		return nil, nil, err
	}

	clients := []*ssh.Client{first}
	current := first
	for i, next := range chain[1:] {
		raw, err := current.DialContext(ctx, "tcp", next.Addr)
		if err != nil {
			closeClients(clients)
			code, msg := codeOf(err)
			if code == "" || code == proto.ErrInternal {
				code, msg = proto.ErrConnect, err.Error()
			}
			return nil, nil, hopError(next.Alias, i < len(chain)-2, errf(code, "connect %s: %s", next.Addr, msg))
		}
		cfg, timing, err := s.clientConfig(next, human, dialSource(ctx))
		if err != nil {
			_ = raw.Close()
			closeClients(clients)
			return nil, nil, hopError(next.Alias, i < len(chain)-2, err)
		}
		nc, err := s.handshake(ctx, raw, next, cfg, timing)
		if err != nil {
			closeClients(clients)
			return nil, nil, hopError(next.Alias, i < len(chain)-2, err)
		}
		clients = append(clients, nc)
		current = nc
	}

	return &conn{Client: current, closers: clients}, path, nil
}

// hopError labels a failure with the hop it happened on, which is the piece of
// information that turns "connect failed" into something actionable.
func hopError(alias string, isJump bool, err error) error {
	code, msg := codeOf(err)
	if code == "" || code == proto.ErrInternal {
		code, msg = proto.ErrConnect, err.Error()
	}
	if isJump {
		return errf(code, "jump host %q: %s", alias, msg)
	}
	return errf(code, "via jump %q: %s", alias, msg)
}

// jumpChain flattens the configured jump graph into the order to connect:
// outermost jump first, target last. It also detects a cycle that appeared
// after the catalogue was parsed (SetConfig can swap hosts while running).
func (s *Server) jumpChain(h *config.Host) ([]*config.Host, []string, error) {
	cfg := s.config()
	var hops []*config.Host
	seen := map[string]bool{h.Alias: true}

	var walk func(cur *config.Host) error
	walk = func(cur *config.Host) error {
		for _, alias := range cur.Jump {
			if seen[alias] {
				return errf(proto.ErrConfig, "jump cycle: %s -> %s", cur.Alias, alias)
			}
			seen[alias] = true
			jh, err := cfg.Host(alias)
			if err != nil {
				return errf(proto.ErrConfig, "host %q: jump host %q is not configured", cur.Alias, alias)
			}
			if err := walk(jh); err != nil {
				return err
			}
			hops = append(hops, jh)
		}
		return nil
	}
	if err := walk(h); err != nil {
		return nil, nil, err
	}

	path := make([]string, 0, len(hops))
	for _, hop := range hops {
		path = append(path, hop.Alias)
	}
	return append(hops, h), path, nil
}

func closeClients(clients []*ssh.Client) {
	for i := len(clients) - 1; i >= 0; i-- {
		if clients[i] != nil {
			_ = clients[i].Close()
		}
	}
}

// dialDirect opens one hop. It is not pooled: the caller either owns a
// long-lived human resource or the pool owns the whole chain.
func (s *Server) dialDirect(ctx context.Context, h *config.Host, human bool) (*ssh.Client, error) {
	cfg, timing, err := s.clientConfig(h, human, dialSource(ctx))
	if err != nil {
		return nil, err
	}

	dialTimeout := s.config().DialTimeout(h)
	d := net.Dialer{Timeout: dialTimeout}
	raw, err := d.DialContext(ctx, "tcp", h.Addr)
	if err != nil {
		return nil, classifyDialError(h, err, dialTimeout)
	}
	return s.handshake(ctx, raw, h, cfg, timing)
}

// authTiming keeps the socket deadline aligned with the phase currently on the
// wire. TCP and key exchange are bounded by handshake_timeout, authentication by
// auth_timeout, and a keyboard-interactive prompt (a human typing an OTP) stops
// the clock entirely: nobody can answer within a fixed 10s budget.
type authTiming struct {
	mu     sync.Mutex
	raw    net.Conn
	authTO time.Duration
	inAsk  bool
}

func (t *authTiming) attach(raw net.Conn) {
	t.mu.Lock()
	t.raw = raw
	t.mu.Unlock()
}

// beginAuth switches from the handshake budget to the authentication budget.
// HostKeyCallback runs after key exchange and before authentication, which makes
// it the exact point where the phase changes.
func (t *authTiming) beginAuth() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.raw == nil || t.inAsk {
		return
	}
	if t.authTO > 0 {
		_ = t.raw.SetDeadline(time.Now().Add(t.authTO))
	}
}

// beginAsk removes the deadline while the local human answers an MFA prompt; the
// server is not slow, the person is simply taking their time.
func (t *authTiming) beginAsk() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.inAsk = true
	if t.raw != nil {
		_ = t.raw.SetDeadline(time.Time{})
	}
}

func (t *authTiming) endAsk() {
	t.mu.Lock()
	t.inAsk = false
	t.mu.Unlock()
	t.beginAuth()
}

func (s *Server) clientConfig(h *config.Host, human bool, source string) (*ssh.ClientConfig, *authTiming, error) {
	timing := &authTiming{authTO: s.config().AuthTimeout(h)}
	auth, err := s.authMethods(h, timing)
	if err != nil {
		return nil, nil, err
	}
	hostKey, err := s.hostKeyCallbackForSource(h, human, source)
	if err != nil {
		return nil, nil, err
	}
	cfg := &ssh.ClientConfig{User: h.User, Auth: auth, HostKeyCallback: func(hostname string, remote net.Addr, key ssh.PublicKey) error {
		timing.beginAuth()
		return hostKey(hostname, remote, key)
	}}
	return cfg, timing, nil
}

// handshake performs the SSH version exchange, key exchange and authentication.
// The TCP socket already exists, so the context only has to tear it down if the
// caller gives up.
func (s *Server) handshake(ctx context.Context, raw net.Conn, h *config.Host, cfg *ssh.ClientConfig, timing *authTiming) (*ssh.Client, error) {
	handshakeTO := s.config().HandshakeTimeout(h)
	budget := handshakeTO
	if timing != nil {
		timing.attach(raw)
	}
	if budget > 0 {
		_ = raw.SetDeadline(time.Now().Add(budget))
	}

	stop := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = raw.Close()
		case <-stop:
		}
	}()

	conn, chans, reqs, err := ssh.NewClientConn(raw, h.Addr, cfg)
	close(stop)
	if err != nil {
		_ = raw.Close()
		return nil, classifyHandshake(h, err, budget)
	}
	_ = raw.SetDeadline(time.Time{})
	return ssh.NewClient(conn, chans, reqs), nil
}

func classifyDialError(h *config.Host, err error, timeout time.Duration) error {
	msg := strings.ToLower(err.Error())
	switch {
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, os.ErrDeadlineExceeded),
		strings.Contains(msg, "i/o timeout"), strings.Contains(msg, "timed out"):
		return errf(proto.ErrTimeout,
			"connect %s: timed out after %s (check the network/firewall, or raise defaults.dial_timeout)", h.Addr, timeout)
	case strings.Contains(msg, "connection refused"):
		return errf(proto.ErrConnect,
			"connect %s: connection refused (is sshd running, and is defaults.addr/port right?)", h.Addr)
	case strings.Contains(msg, "no such host"), strings.Contains(msg, "name or service not known"),
		strings.Contains(msg, "temporary failure in name resolution"):
		return errf(proto.ErrConnect,
			"connect %s: name resolution failed (check the host name and DNS)", h.Addr)
	case strings.Contains(msg, "permission denied"):
		return errf(proto.ErrConnect,
			"connect %s: permission denied (a local firewall or privilege restriction refused the socket)", h.Addr)
	default:
		return errf(proto.ErrConnect, "connect %s: %v", h.Addr, err)
	}
}

func classifyHandshake(h *config.Host, err error, budget time.Duration) error {
	var hk hostKeyError
	if errors.As(err, &hk) {
		return hk
	}
	var mm *HostKeyMismatchError
	if errors.As(err, &mm) {
		return mm
	}
	var unk *UnknownHostKeyError
	if errors.As(err, &unk) {
		return unk
	}
	msg := err.Error()
	switch {
	case strings.Contains(msg, "unable to authenticate"),
		strings.Contains(msg, "no supported methods remain"),
		strings.Contains(msg, "keyboard-interactive"),
		strings.Contains(msg, "permission denied"):
		return errf(proto.ErrAuth,
			"%s: authentication failed for user %q (check auth.key/auth.password and the remote authorized_keys): %v", h.Addr, h.User, err)
	case strings.Contains(msg, "i/o timeout"), errors.Is(err, context.DeadlineExceeded):
		return errf(proto.ErrTimeout,
			"%s: SSH handshake/authentication timed out after %s (check handshake_timeout/auth_timeout)", h.Addr, budget)
	default:
		return errf(proto.ErrConnect, "%s: %v", h.Addr, err)
	}
}

func (s *Server) authMethods(h *config.Host, timing *authTiming) ([]ssh.AuthMethod, error) {
	var methods []ssh.AuthMethod
	switch h.Auth.Type {
	case "key":
		signer, err := loadSigner(h.Auth.Key, h.Auth.Passphrase)
		if err != nil {
			return nil, errf(proto.ErrConfig, "host %q: %v", h.Alias, err)
		}
		if h.Auth.Cert != "" {
			signer, err = loadCertSigner(h.Auth.Cert, signer)
			if err != nil {
				return nil, errf(proto.ErrConfig, "host %q: %v", h.Alias, err)
			}
		}
		methods = append(methods, ssh.PublicKeys(signer))
	case "password":
		if h.Auth.Password != "" {
			methods = append(methods, ssh.Password(h.Auth.Password))
		}
	case "keyboard-interactive":
		// The prompt is the method; nothing is pre-seeded.
	default:
		return nil, errf(proto.ErrConfig, "host %q: unsupported auth type %q", h.Alias, h.Auth.Type)
	}

	// A server behind MFA often offers keyboard-interactive after (or instead
	// of) the primary method. Only the local agent can answer it, so the
	// challenge is installed when a local prompt exists.
	if h.Auth.Type == "keyboard-interactive" || s.mfaPrompt != nil {
		methods = append(methods, ssh.KeyboardInteractive(s.keyboardInteractive(h, timing)))
	}
	if len(methods) == 0 {
		return nil, errf(proto.ErrConfig, "host %q: auth.type=%s has no usable method", h.Alias, h.Auth.Type)
	}
	return methods, nil
}

// keyboardInteractive routes MFA/OTP questions to the local agent. The answers
// are never logged, never written to the audit trail and never sent to the
// client: they exist only in this process for the duration of the handshake.
func (s *Server) keyboardInteractive(h *config.Host, timing *authTiming) ssh.KeyboardInteractiveChallenge {
	return func(name, instruction string, questions []string, echos []bool) ([]string, error) {
		if s.mfaPrompt == nil {
			return nil, errf(proto.ErrAuth,
				"host %q requires keyboard-interactive (MFA), but no local prompt is available: unlock the desktop app and try again", h.Alias)
		}
		if timing != nil {
			timing.beginAsk()
			defer timing.endAsk()
		}
		answers, err := s.mfaPrompt(h.Alias, name, instruction, questions, echos)
		if err != nil {
			return nil, errf(proto.ErrAuth, "host %q: MFA prompt failed: %v", h.Alias, err)
		}
		if len(answers) != len(questions) {
			return nil, errf(proto.ErrAuth, "host %q: MFA prompt returned %d answers for %d questions", h.Alias, len(answers), len(questions))
		}
		return answers, nil
	}
}

func loadSigner(path, passphrase string) (ssh.Signer, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read private key: %w", err)
	}
	if passphrase != "" {
		signer, err := ssh.ParsePrivateKeyWithPassphrase(b, []byte(passphrase))
		if err != nil {
			return nil, fmt.Errorf("parse encrypted private key: %w", err)
		}
		return signer, nil
	}
	signer, err := ssh.ParsePrivateKey(b)
	if err != nil {
		var missing *ssh.PassphraseMissingError
		if errors.As(err, &missing) {
			return nil, errors.New("private key is encrypted: set auth.passphrase (env: or file: indirection recommended)")
		}
		return nil, fmt.Errorf("parse private key: %w", err)
	}
	return signer, nil
}

func loadCertSigner(certPath string, key ssh.Signer) (ssh.Signer, error) {
	b, err := os.ReadFile(certPath)
	if err != nil {
		return nil, fmt.Errorf("read certificate: %w", err)
	}
	pub, _, _, _, err := ssh.ParseAuthorizedKey(b)
	if err != nil {
		return nil, fmt.Errorf("parse certificate: %w", err)
	}
	cert, ok := pub.(*ssh.Certificate)
	if !ok {
		return nil, errors.New("auth.cert is not an SSH certificate")
	}
	return ssh.NewCertSigner(cert, key)
}

// UnknownHostKeyError is a first meeting: the host presents a key that is not
// pinned anywhere yet. A front end can show the fingerprint and, if the human
// agrees, pin it into the host's host_key.
type UnknownHostKeyError struct {
	Host        string
	Fingerprint string
}

func (e *UnknownHostKeyError) Error() string {
	return fmt.Sprintf("first connection to %s: host key is not pinned yet (presented %s)", e.Host, e.Fingerprint)
}

// hostKeyCallback builds the verification policy for a host. The modes are the
// ones config documents; the important one is the default, TOFU: a host nobody
// has verified yet is either shown to the human at the window or, when no window
// is in the loop, trusted on first use and recorded. Either way a machine with
// no ~/.ssh and no known_hosts connects.
//
// human says whether the caller can ask a person (the window's own dialogs go
// through OpenShell, OpenFiles, StartForward, RunHuman and TestHost); anything
// that arrives over the socket cannot, and is an AI or a script.
func (s *Server) hostKeyCallback(h *config.Host, human bool) (ssh.HostKeyCallback, error) {
	return s.hostKeyCallbackForSource(h, human, "")
}

// hostKeyCallbackForSource is hostKeyCallback with the caller's source, so a
// trust-on-first-use line says ai/cli/mcp instead of always claiming the GUI.
func (s *Server) hostKeyCallbackForSource(h *config.Host, human bool, source string) (ssh.HostKeyCallback, error) {
	mode := strings.TrimSpace(h.HostKey)
	unknown := s.firstMeeting(h, human, source)
	switch {
	case mode == config.HostKeyInsecure:
		s.serverLogEvent(logWarn, "ssh", "", "host key verification is disabled",
			"host", h.Alias, "host_key", config.HostKeyInsecure)
		return ssh.InsecureIgnoreHostKey(), nil

	case strings.HasPrefix(mode, "SHA256:"):
		return pinnedCallback(splitPins(mode)), nil

	case mode == "" || mode == config.HostKeyTOFU:
		return knownHostsCallback(nil, unknown), nil

	default:
		path := mode
		if path == config.HostKeyKnownHosts {
			path = s.config().Defaults.KnownHosts
		}
		if path == "" {
			return knownHostsCallback(nil, unknown), nil
		}
		if _, err := os.Stat(path); err != nil {
			if !errors.Is(err, fs.ErrNotExist) {
				return nil, errf(proto.ErrHostKey, "stat %s: %v", path, err)
			}
			// No catalogue yet: nothing is pinned, so this is a first meeting.
			return knownHostsCallback(nil, unknown), nil
		}
		inner, err := knownhosts.New(path)
		if err != nil {
			return nil, errf(proto.ErrHostKey, "parse %s: %v", path, err)
		}
		return knownHostsCallback(inner, unknown), nil
	}
}

// firstMeeting decides what an unpinned host means. With a human in the loop the
// connection stops and the window offers the fingerprint for pinning; without
// one the key is accepted on first use and recorded, otherwise an AI could never
// work on a machine nobody is sitting at.
func (s *Server) firstMeeting(h *config.Host, human bool, source string) func(hostname string, key ssh.PublicKey) error {
	return func(hostname string, key ssh.PublicKey) error {
		fingerprint := ssh.FingerprintSHA256(key)
		if human {
			return &UnknownHostKeyError{Host: hostname, Fingerprint: fingerprint}
		}
		s.trustOnFirstUse(h, fingerprint, source)
		return nil
	}
}

// trustOnFirstUse records a key trusted on first use. The audit trail always
// gets a line, and a TOFU host keeps the pin in the catalogue so the next
// connection is verified instead of trusted again. A known_hosts host is left
// alone: that file belongs to OpenSSH, so the acceptance lasts one connection.
func (s *Server) trustOnFirstUse(h *config.Host, fingerprint, source string) {
	s.audit.write(auditForSource(source, auditEntry{
		Time: time.Now().UTC().Format(time.RFC3339Nano),
		Op:   "host_key_trust", Host: h.Alias, Detail: fingerprint, OK: true,
	}))
	s.serverLogEvent(logWarn, "ssh", "", "host key trusted on first use",
		"host", h.Alias, "fingerprint", fingerprint)
	if mode := strings.TrimSpace(h.HostKey); mode != "" && mode != config.HostKeyTOFU {
		return
	}
	if s.tempHost(h.Alias) != nil {
		// A temporary connection has no catalogue entry to pin into: the pin
		// lives exactly as long as the connection does.
		if err := s.TrustTempHostKey(h.Alias, fingerprint); err != nil {
			s.serverLogEvent(logWarn, "ssh", "", "could not pin the temporary host key",
				"host", h.Alias, "err", err)
		}
		return
	}
	if s.pinHostKey == nil {
		return
	}
	if err := s.pinHostKey(h.Alias, fingerprint); err != nil {
		s.serverLogEvent(logWarn, "ssh", "", "could not save the trust-on-first-use pin",
			"host", h.Alias, "err", err)
	}
}

// knownHostsCallback turns a known_hosts verifier into the structured errors a
// front end acts on. A nil inner verifier means "nothing pinned yet", which is
// what unknown handles.
func knownHostsCallback(inner ssh.HostKeyCallback, unknown func(string, ssh.PublicKey) error) ssh.HostKeyCallback {
	return func(hostname string, remote net.Addr, key ssh.PublicKey) error {
		if inner == nil {
			return unknown(hostname, key)
		}
		err := inner(hostname, remote, key)
		if err == nil {
			return nil
		}
		var ke *knownhosts.KeyError
		if errors.As(err, &ke) {
			if len(ke.Want) == 0 {
				return unknown(hostname, key)
			}
			return &HostKeyMismatchError{
				Host: hostname,
				Got:  ssh.FingerprintSHA256(key),
				Want: ssh.FingerprintSHA256(ke.Want[0].Key),
			}
		}
		return hostKeyError{err}
	}
}

// pinnedCallback accepts any of the pinned fingerprints. Several pins are kept
// because a host may present a different key type (ed25519, rsa) on different
// connections, and every type has its own fingerprint.
func pinnedCallback(pins []string) ssh.HostKeyCallback {
	return func(hostname string, _ net.Addr, key ssh.PublicKey) error {
		got := ssh.FingerprintSHA256(key)
		for _, want := range pins {
			if subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1 {
				return nil
			}
		}
		return &HostKeyMismatchError{Host: hostname, Got: got, Want: strings.Join(pins, ", ")}
	}
}

// splitPins parses a comma separated host_key pin list, dropping blanks.
func splitPins(v string) []string {
	parts := strings.Split(v, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}
