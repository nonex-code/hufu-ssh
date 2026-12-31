package daemon

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/appdir"
	"github.com/nonex-code/hufu-ssh/internal/config"
	"github.com/nonex-code/hufu-ssh/internal/ipc"
	"github.com/nonex-code/hufu-ssh/internal/pairing"
	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/servconf"
	"github.com/nonex-code/hufu-ssh/internal/serverauth"
	"github.com/nonex-code/hufu-ssh/internal/wire"
	"github.com/nonex-code/hufu-ssh/internal/xfer"
)

// Options configures a daemon instance.
type Options struct {
	Config    *config.Config
	Endpoint  ipc.Endpoint
	VaultPath string
	Logger    *log.Logger
	AuditPath string
	// SessionInit enables the small shell setup that colours ls (an alias,
	// only when ls is not aliased already). Off in tests and for the CLI,
	// which never opens a shell.
	SessionInit bool
	// MaxConcurrent caps simultaneous remote operations.
	MaxConcurrent int
	// MFAPrompt asks the local human for keyboard-interactive answers. It is
	// set by the in-process agent (GUI modal or terminal); it is never
	// reachable over the wire.
	MFAPrompt MFAPrompt
	// OnHostKeyPinned persists a key trusted on first use (host aliases the AI
	// reaches without a window in the loop). nil keeps the pin in this process
	// only.
	OnHostKeyPinned func(alias, fingerprint string) error
	// OnConfigWrite applies one catalogue edit (OpConfigEdit) through the
	// agent that owns the vault: it calls fn with a fresh copy of the
	// catalogue, re-seals the vault and swaps the live catalogue in — the very
	// read-modify-write the window's editors use, serialised. A daemon without
	// it (a test server, a credential-free front end) refuses the edit.
	//
	// note carries the extra fields of the config_changed event (summary,
	// action); a writer that also publishes the event uses it, one that does
	// not (the embedded agent, which has no bus of its own) ignores it.
	OnConfigWrite func(fn func(*config.Config) error, note map[string]any) error
	// OnListen runs once the endpoint is accepting connections.
	OnListen func()
	// RedactTokens also masks well-known token shapes (Bearer creds, AWS
	// access keys) in output, logs and the audit trail. It is opt-in: a
	// false positive changes what the user sees. HUFU_REDACT_TOKENS=1 turns
	// it on without changing the caller.
	RedactTokens bool
	// EndpointGuard is how often the server checks that the endpoint socket is
	// still the one it bound. 0 uses defaultEndpointGuard. A negative value
	// disables the check (tests that forge the endpoint on purpose).
	EndpointGuard time.Duration
	// Network, when set, also serves network clients on a TLS listener (the
	// C/S mode). Nil = local endpoint only, which is today's daemon.
	Network *NetworkOptions
	// OwnVault makes this daemon hold the vault master key itself (the
	// "hufu-ssh serve" form): catalogue edits and first-use host-key pins are
	// sealed by the daemon, and vault_lock / unlock can drop and retake the
	// key. A daemon built by agent.Open leaves it false: agent holds the key.
	OwnVault bool
	VaultKey string
}

// defaultEndpointGuard is how often a unix-socket endpoint is re-checked
// against the file the server bound. A stolen endpoint is noticed within this
// window, and the server then stops instead of sharing the vault.
const defaultEndpointGuard = 30 * time.Second

// Server holds the only copy of the credentials in the whole system. The client
// process never sees them: it can only submit proto.Request values.
type Server struct {
	cfgMu   sync.RWMutex
	cfg     *config.Config
	ep      ipc.Endpoint
	log     *log.Logger
	logFile io.Closer
	ln      net.Listener
	idle    time.Duration
	// endpointGuard is the interval of the endpoint takeover check; <0 off.
	endpointGuard time.Duration
	// The network side (C/S mode) and the vault the server form holds.
	net         *NetworkOptions
	netLn       net.Listener
	netAddr     atomic.Value // string: the address the TLS listener bound
	vaultPath   string
	vaultMu     sync.Mutex
	vaultSaveMu sync.Mutex
	vaultKey    string
	locked      atomic.Bool
	epochs      map[string]string
	bus         *eventBus
	forwards    *forwardStore
	sessions    *sessionStore
	// schedules is the schedule store and scheduleTick / scheduleNow are the
	// loop's interval and clock (nil/zero in production: 30s and time.Now).
	schedules    *scheduleStore
	scheduleTick time.Duration
	scheduleNow  func() time.Time
	// forwardOpen opens one tunnel for forward_start; nil means the real
	// StartForward. A test replaces it with a fake.
	forwardOpen func(ctx context.Context, host, kind, listen, target string) (*Forward, error)
	// fsOpen opens the SFTP channel behind the fs_* ops of a session; nil
	// means the shell's own channel. A test hands in an os-backed remote.
	fsOpen func(se *session) (xfer.Remote, error)
	// jobs is the registry of server-side jobs (cluster_run, runbook_run) and
	// locks the per-host change lock; jobDispatch is nil in production (the
	// job's requests go through dispatch) and a fake transport in tests.
	jobs        *jobStore
	locks       *hostLocks
	jobDispatch jobDispatchFunc
	// sessionPTY starts the PTY of a new session; nil means the real SSH
	// shell (OpenShell). A test replaces it with a fake ptySession.
	sessionPTY    func(ctx context.Context, host string, cols, rows int) (ptySession, error)
	unlockLimiter *serverauth.Limiter
	sem           chan struct{}
	lastUse       atomic.Int64
	closed        chan struct{}
	closeOne      sync.Once
	audit         *auditLog
	hub           *approvalHub
	// sessionInit adds the ls alias to an interactive shell when it starts;
	// the probe's answer is cached per host.
	sessionInit   bool
	initMu        sync.Mutex
	initCache     map[string]string
	onListen      func()
	pinHostKey    func(alias, fingerprint string) error
	onConfigWrite func(fn func(*config.Config) error, note map[string]any) error
	// ownConfigWriter is true when onConfigWrite is this server's own writer
	// (ownConfigWrite): that path bumps the revision and publishes
	// config_changed itself. A writer handed in from outside (the embedded
	// agent's UpdateConfig) is published after the fact by writeConfig.
	ownConfigWriter bool
	// ownsVault is true when this daemon holds the vault itself (the `serve`
	// form: OwnVault + VaultPath). An embedded agent's daemon has it false: it
	// knows no vault path and no key, so unlock and vault_passwd belong to the
	// window process that started it.
	ownsVault bool
	mfaPrompt MFAPrompt
	pool      *connPool

	hostDialMu   sync.Mutex
	hostDialSems map[string]chan struct{}

	protected []string
	// protectedPrefixes are path prefixes that are off limits including their
	// dot-suffixed variants: the audit log and every audit.log.<stamp> archive.
	protectedPrefixes []string
	secretsMu         sync.RWMutex
	secrets           []string
	redactTokens      bool

	// Health samplers, one per live shell, keyed by session id and by shell.
	// A sampler starts with its session and is released when the session
	// closes; nothing survives a disconnect.
	healthMu   sync.Mutex
	healthSeq  atomic.Int64
	healthByID map[string]*healthSampler
	healthBySh map[*Shell]*healthSampler

	// Monitor writers: one per host that opted into persistence
	// (monitor.save). Nil until the first such host opens a session.
	monitorMu      sync.Mutex
	monitorWriters map[string]*monitorWriter

	// Monitor workers (monitor.mode "always"): watchCtx is the Serve context
	// they run under (nil before Serve), watchCancels maps a host alias to its
	// worker's cancel so SetConfig can start a new one and stop a stale one.
	watchMu      sync.Mutex
	watchCtx     context.Context
	watchCancels map[string]context.CancelFunc

	// Temporary connections the window opened without saving them. They are
	// resolved by hostFor alongside the catalogue, and are never written to it.
	temp tempHosts

	// AI host-confirmation leases: the moment a human's yes to a host's
	// 「AI 连接时需要确认」 prompt stops covering further AI/MCP requests.
	// Daemon memory only; SetConfig drops the ones whose host or window changed.
	aiLeaseMu sync.Mutex
	aiLeases  map[string]time.Time
}

// MFAPrompt asks the local human for keyboard-interactive answers, usually an
// OTP. The answers stay in this process.
type MFAPrompt func(host, name, instruction string, questions []string, echos []bool) ([]string, error)

// New builds a daemon server. It does not start listening.
func New(opts Options) (*Server, error) {
	if opts.Config == nil {
		return nil, errors.New("daemon: nil config")
	}
	if opts.Logger == nil {
		opts.Logger = log.New(os.Stderr, "hufu-ssh[d] ", log.LstdFlags)
	}
	// An operator-facing daemon can keep a log file as well as stderr. The
	// doctor command reports this path, and structured records go to both
	// destinations unchanged.
	// The file is written through logSink (log.go), which rotates it under the
	// same policy as the audit trail (HUFU_LOG_MAX_BYTES /
	// HUFU_LOG_ROTATE_HOURS), so a long-running server cannot fill the disk
	// with its own log.
	var logFile io.Closer
	if path := strings.TrimSpace(os.Getenv("HUFU_LOG_FILE")); path != "" {
		if sink, err := newLogSink(path); err == nil {
			logFile = sink
			opts.Logger.SetOutput(io.MultiWriter(os.Stderr, sink))
		}
	}
	max := opts.MaxConcurrent
	if max <= 0 {
		max = opts.Config.Defaults.MaxConcurrent
	}
	if max <= 0 {
		max = 4
	}

	epochs := make(map[string]string, len(wire.Topics))
	for _, topic := range wire.Topics {
		epochs[topic] = newID()
	}
	s := &Server{
		cfg:           opts.Config,
		onListen:      opts.OnListen,
		pinHostKey:    opts.OnHostKeyPinned,
		onConfigWrite: opts.OnConfigWrite,
		ep:            opts.Endpoint,
		log:           opts.Logger,
		net:           opts.Network,
		vaultPath:     opts.VaultPath,
		vaultKey:      opts.VaultKey,
		epochs:        epochs,
		bus:           newEventBus(epochs),
		forwards:      newForwardStore(),
		sessions:      newSessionStore(),
		unlockLimiter: serverauth.NewLimiter(),
		endpointGuard: opts.EndpointGuard,
		logFile:       logFile,
		idle:          opts.Config.Defaults.IdleLock.Or(config.DefaultIdleLock),
		sem:           make(chan struct{}, max),
		closed:        make(chan struct{}),
		secrets:       append([]string{}, opts.Config.Secrets()...),
		redactTokens:  opts.RedactTokens || envBool("HUFU_REDACT_TOKENS", false),
	}

	auditPath := opts.AuditPath
	if auditPath == "" {
		auditPath = opts.Config.Defaults.AuditLog
	}
	if auditPath == "" {
		if p, err := appdir.AuditLogPath(); err == nil {
			auditPath = p
		}
	}
	s.protected = protectedPaths(opts.VaultPath, auditPath)
	if auditPath != "" {
		// The rotation archives live next to the active file as
		// audit.log.<stamp>; the whole prefix is denied, not just the file
		// that exists right now.
		s.protectedPrefixes = append(s.protectedPrefixes, filepath.Clean(auditPath))
	}
	// Server-side state the client has no business reading or overwriting: the
	// copilot transcripts and the monitor history. They live beside the vault,
	// so a server started with --vault /srv/hufu/vault keeps them under
	// /srv/hufu — the data directory is derived from the vault path, with the
	// per-user default as a second candidate for a vault stored elsewhere.
	seenState := map[string]bool{}
	addStateDirs := func(dir string) {
		if dir == "" || seenState[dir] {
			return
		}
		seenState[dir] = true
		s.protected = append(s.protected,
			filepath.Join(dir, "ai-sessions"),
			filepath.Join(dir, "monitor"),
		)
	}
	if opts.VaultPath != "" {
		addStateDirs(filepath.Dir(opts.VaultPath))
	}
	if dir, derr := appdir.Dir(); derr == nil {
		addStateDirs(dir)
	}
	// The daemon's own state files: the network identity and device ledger
	// (server.json), the TLS key (server.key), the pairing invitations
	// (pair-pending.json), the disposable runtime state (server-state.json)
	// and the job and schedule metadata. A paired device with exec must not be
	// able to read or overwrite any of them: a rewritten server.json could add
	// a device or turn remote unlock on, and server.key is the server's
	// identity (W8-I1). Only these files are denied, not the directory: the
	// vault may live inside a project checkout.
	stateDirs := make([]string, 0, 2)
	if opts.Network != nil && opts.Network.DataDir != "" {
		stateDirs = append(stateDirs, opts.Network.DataDir)
	}
	if opts.VaultPath != "" {
		stateDirs = append(stateDirs, filepath.Dir(opts.VaultPath))
	}
	for _, dir := range stateDirs {
		s.protected = append(s.protected, serverStateFiles(dir)...)
	}
	if jobs := jobStorePath(opts, auditPath); jobs != "" {
		s.protected = append(s.protected, jobs, jobs+".tmp")
	}
	if scheds := scheduleStorePath(opts, auditPath); scheds != "" {
		s.protected = append(s.protected, scheds, scheds+".tmp")
	}
	if home, err := os.UserHomeDir(); err == nil {
		s.protected = append(s.protected, filepath.Join(home, ".ssh"))
	}
	// Session recordings can hold terminal output (and therefore anything the
	// shell printed). The AI may read and upload local files, so keep casts out
	// of reach of client-supplied paths just like the audit trail.
	if rec := recordingConfig(); rec.dir != "" {
		s.protected = append(s.protected, rec.dir)
	}

	s.sessionInit = opts.SessionInit
	s.mfaPrompt = opts.MFAPrompt
	// The idle reaper: without a ticker nothing would ever call reap and the
	// ten-minute timeout would not exist (#392). It stops with the server.
	s.sessions.startReaper(s.closed)
	// Jobs: the metadata of a previous run is loaded here, so a job that was
	// running when the server stopped is reported as interrupted (#154).
	s.jobs = newJobStore(jobStorePath(opts, auditPath))
	s.locks = newHostLocks()
	// The schedules live beside jobs.json, so all of the server's own metadata
	// is in one directory (design #522).
	s.schedules = newScheduleStore(scheduleStorePath(opts, auditPath))
	s.initCache = map[string]string{}
	s.aiLeases = map[string]time.Time{}
	s.healthByID = map[string]*healthSampler{}
	s.healthBySh = map[*Shell]*healthSampler{}
	s.audit = newAuditLog(auditPath, s.log)
	s.audit.redact = s.redact
	// Every audit row that lands on disk goes out on the audit subscription
	// topic as written (subscribing needs the audit capability: opcap
	// TopicRequired).
	s.audit.onWrite = func(e auditEntry) {
		s.bus.publishValue(wire.TopicAudit, e)
	}
	// The transcripts and the monitor history this server actually writes
	// (W8-I4): the copilot sessions beside the audit trail, and the monitor
	// directory the config resolves to (HUFU_MONITOR_DIR, a host's
	// monitor.dir, or the per-user default) — not only the hardcoded
	// ~/.hufu-ssh candidates the addStateDirs block above adds.
	if dir := s.copilotSessionDir(); dir != "" {
		s.protected = append(s.protected, dir)
	}
	monitorDirs := map[string]bool{}
	monitorDirs[opts.Config.MonitorFor("").Dir] = true
	for _, alias := range opts.Config.Aliases() {
		monitorDirs[opts.Config.MonitorFor(alias).Dir] = true
	}
	for dir := range monitorDirs {
		if strings.TrimSpace(dir) != "" {
			s.protected = append(s.protected, dir)
		}
	}
	s.hub = newApprovalHub(opts.Config.ApprovalWait(), s.log)
	s.hub.redact = s.redact
	// Approvals also travel over the mux path: every subscriber of the
	// approvals topic (which needs the approve capability to subscribe at all)
	// sees the request, and any human-only device with approve may answer it.
	//
	// The events go out through one queue drained by one goroutine: publish
	// writes to the subscriber's socket, and a socket whose reader stopped
	// reading can block a write indefinitely (named pipes do that at once).
	// The request waiting for its approval must never ride on that write.
	// Order is kept (request before closed) because a single goroutine drains.
	approvalEvents := make(chan proto.Event, 64)
	go func() {
		for {
			select {
			case ev := <-approvalEvents:
				payload := map[string]any{"type": ev.Type}
				if ev.ID != "" {
					payload["id"] = ev.ID
				}
				if ev.Approval != nil {
					payload["approval"] = ev.Approval
				}
				if ev.By != "" {
					payload["by"] = ev.By
				}
				if ev.Decision != "" {
					payload["decision"] = ev.Decision
				}
				s.bus.publish(wire.TopicApprovals, payload)
			case <-s.closed:
				return
			}
		}
	}()
	s.hub.emit = func(ev proto.Event) {
		select {
		case approvalEvents <- ev:
		case <-s.closed:
		default: // queue full: subscribers are not reading; never block the ask
		}
	}
	s.hub.haveMux = func() bool { return s.bus.hasSubscriber(wire.TopicApprovals) }

	s.hostDialSems = map[string]chan struct{}{}
	s.pool = newConnPool(s.dialChain, func(h *config.Host) time.Duration {
		return s.config().KeepAlive(h)
	}, s.log)

	s.lastUse.Store(time.Now().UnixNano())
	if opts.OwnVault {
		// The server form holds the key itself, so it can seal a catalogue
		// edit or a first-use host-key pin without the window process.
		if s.onConfigWrite == nil {
			s.onConfigWrite = s.ownConfigWrite
			s.ownConfigWriter = true
		}
		if s.pinHostKey == nil {
			s.pinHostKey = s.ownPinHostKey
		}
		s.ownsVault = s.vaultPath != ""
		s.locked.Store(opts.VaultKey == "")
	}
	return s, nil
}

// acquire returns a pooled connection plus the entry the caller must release
// (or drop) when done.
func (s *Server) acquire(ctx context.Context, h *config.Host, human bool) (*conn, []string, *poolEntry, error) {
	if s.pool == nil {
		c, path, err := s.dialChain(ctx, h, human)
		return c, path, nil, err
	}
	return s.pool.acquire(ctx, h, human)
}

// acquireHostDial caps simultaneous handshakes to one host. It is a queue, not
// a failure: a burst of AI calls waits its turn instead of opening a hundred
// sockets to the same machine.
func (s *Server) acquireHostDial(ctx context.Context, alias string) (func(), error) {
	limit := s.config().Defaults.MaxConcurrentPerHost
	if limit <= 0 {
		return func() {}, nil
	}
	s.hostDialMu.Lock()
	if s.hostDialSems == nil {
		s.hostDialSems = map[string]chan struct{}{}
	}
	sem := s.hostDialSems[alias]
	if sem == nil {
		sem = make(chan struct{}, limit)
		s.hostDialSems[alias] = sem
	}
	s.hostDialMu.Unlock()

	select {
	case sem <- struct{}{}:
		return func() { <-sem }, nil
	case <-ctx.Done():
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return nil, errf(proto.ErrTimeout,
				"timed out waiting for a free connection slot to %q (max_concurrent_per_host=%d): another handshake is still running",
				alias, limit)
		}
		return nil, errf(proto.ErrConnect, "waiting for a connection slot to %q was cancelled: %v", alias, ctx.Err())
	case <-s.closed:
		return nil, errors.New("daemon: shutting down")
	}
}

// release returns a pooled connection without closing it.
func (s *Server) release(e *poolEntry) {
	if s.pool != nil {
		s.pool.release(e)
	}
}

// drop closes a pooled connection that failed, so the next request redials.
func (s *Server) drop(e *poolEntry) {
	if s.pool != nil {
		s.pool.drop(e)
	}
}

// serverStateFiles are the files the server keeps for itself in its data
// directory: the network identity and device ledger (server.json), the TLS
// key (server.key), the pairing invitations (pair-pending.json) and the
// disposable runtime state (server-state.json), each with the ".tmp" sibling
// its atomic write goes through. A client — a paired device with exec — must
// neither read nor overwrite them: a rewritten server.json could add a device
// or turn remote unlock on, and server.key is the server's identity (W8-I1).
//
// The directory itself is not denied: an operator may keep the vault inside a
// project checkout (see protectedPaths).
func serverStateFiles(dir string) []string {
	if strings.TrimSpace(dir) == "" {
		return nil
	}
	files := []string{
		servconf.ServerPath(dir),
		servconf.KeyPath(dir),
		servconf.StatePath(dir),
		pairing.PendingPath(dir),
	}
	out := make([]string, 0, len(files)*2)
	for _, f := range files {
		out = append(out, f, f+".tmp")
	}
	return out
}

// protectedPaths is the deny-list for client supplied local paths. It is
// deliberately narrow: the vault itself (plus the files the operator tools use
// next to it) and the user's SSH directory. Protecting the whole config
// directory would break anyone who keeps their vault inside a project checkout.
func protectedPaths(vaultPath, auditPath string) []string {
	var out []string
	if vaultPath != "" {
		out = append(out,
			vaultPath,
			vaultPath+".tmp",
			vaultPath+".edit",
		)
	}
	if auditPath != "" {
		out = append(out, auditPath)
	}
	if home, err := os.UserHomeDir(); err == nil {
		out = append(out, filepath.Join(home, ".ssh"))
	}
	return out
}

// config is the live host catalogue. It can be swapped while the daemon runs,
// which is what lets the window add a host without restarting the agent.
func (s *Server) config() *config.Config {
	s.cfgMu.RLock()
	defer s.cfgMu.RUnlock()
	return s.cfg
}

// SetConfig replaces the catalogue. In-flight requests keep the pointer they
// took, which is fine: it stays valid, just older.
func (s *Server) SetConfig(cfg *config.Config) {
	s.cfgMu.Lock()
	old := s.cfg
	s.cfg = cfg
	s.cfgMu.Unlock()
	// A host removed, or whose AI switch/window changed, must not inherit the
	// previous human confirmation.
	s.clearStaleAILeases(old, cfg)
	// A password saved while the daemon runs must join the redaction set now,
	// not after a restart, or it can leak into stdout, the audit trail and logs.
	s.secretsMu.Lock()
	s.secrets = append([]string{}, cfg.Secrets()...)
	s.secretsMu.Unlock()
	// A saved host may point at a new address, user or jump chain. Reusing a
	// client dialled from the old catalogue would silently talk to the wrong
	// machine, so every entry is retired. In-flight requests keep their client
	// until they release it.
	if s.pool != nil {
		s.pool.closeAll()
	}
	// A host that became monitor.mode "always" gets its background worker now,
	// and one that stopped being always loses it (W8-H4).
	s.syncMonitorWorkers()
}

// TestHost dials a host that is not (or not yet) in the catalogue, as the
// connection form's test button does: TCP, host key and authentication.
func (s *Server) TestHost(ctx context.Context, h *config.Host) error {
	if h == nil {
		return errors.New("daemon: nil host")
	}
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
	}
	client, err := s.dial(ctx, h, true) // the form's test button has a human behind it
	if err != nil {
		return err
	}
	return client.Close()
}

// RunHuman runs one command for the window, in-process: the monitor pane and
// other human-only views use it. The AI's socket protocol does not reach it.
func (s *Server) RunHuman(ctx context.Context, alias, command string, timeout time.Duration) (string, string, error) {
	h, err := s.hostFor(alias)
	if err != nil {
		return "", "", err
	}
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	client, _, entry, err := s.acquire(ctx, h, true) // the monitor pane has a human behind it
	if err != nil {
		return "", "", err
	}
	defer s.release(entry)

	res := s.runCommand(ctx, client, command, "", false, 256<<10, false)
	if res.broken {
		s.drop(entry)
	}
	if res.timedOut {
		return res.stdout, res.stderr, fmt.Errorf("timed out after %s", timeout)
	}
	if res.runErr != nil {
		return res.stdout, res.stderr, res.runErr
	}
	return res.stdout, res.stderr, nil
}

// Serve listens and handles requests until the context is cancelled, a lock or
// shutdown request arrives, or the idle timer fires.
func (s *Server) Serve(ctx context.Context) error {
	// The endpoint names where clients reach this server. A local IPC path is
	// listened on; a tls:// endpoint is not a local socket at all (and must
	// never be treated as one — that would create a file named "host:port").
	var ln net.Listener
	if s.ep.Network != ipc.NetworkTLS {
		var err error
		ln, err = s.ep.Listen()
		if err != nil {
			return fmt.Errorf("listen on %s: %w", s.ep, err)
		}
		s.ln = ln
	}
	closeLocal := func() {
		if ln != nil {
			_ = ln.Close()
		}
	}
	if s.net != nil && strings.TrimSpace(s.net.Addr) != "" {
		if s.net.TLS == nil {
			closeLocal()
			return errors.New("daemon: a network listener needs a TLS config")
		}
		raw, lerr := net.Listen("tcp", s.net.Addr)
		if lerr != nil {
			closeLocal()
			return fmt.Errorf("listen on %s: %w", s.net.Addr, lerr)
		}
		s.netLn = tls.NewListener(raw, s.net.TLS)
		s.netAddr.Store(raw.Addr().String())
	}
	if ln == nil && s.netLn == nil {
		return fmt.Errorf("daemon: nothing to listen on (endpoint %s, no network listener)", s.ep)
	}
	if s.onListen != nil {
		s.onListen()
	}
	s.startEndpointGuard()

	go func() {
		<-ctx.Done()
		s.Shutdown()
	}()
	go s.watchIdle()
	// Hosts whose monitor.mode is "always" get a background worker (no
	// session, no audit row per sample): server-side monitoring for
	// unattended servers.
	s.startMonitorWorkers(ctx)
	// The scheduler: a saved schedule whose slot has come starts its read-only
	// run as a job (design #522). It stops with ctx / the server.
	s.startScheduler(ctx)

	errCh := make(chan error, 2)
	var wg sync.WaitGroup
	accept := func(l net.Listener, transport string) {
		defer wg.Done()
		for {
			conn, err := l.Accept()
			if err != nil {
				select {
				case <-s.closed:
					return
				default:
				}
				if ne, ok := err.(net.Error); ok && ne.Timeout() {
					continue
				}
				errCh <- err
				return
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				s.serveConn(conn, transport)
			}()
		}
	}
	if ln != nil {
		wg.Add(1)
		go accept(ln, s.ep.Network)
	}
	if s.netLn != nil {
		wg.Add(1)
		go accept(s.netLn, ipcNetworkTLS())
	}
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case err := <-errCh:
		s.Shutdown()
		<-done
		return err
	}
}

// Shutdown stops accepting connections and removes the endpoint.
func (s *Server) Shutdown() {
	s.closeOne.Do(func() {
		close(s.closed)
		if s.ln != nil {
			_ = s.ln.Close()
		}
		if s.netLn != nil {
			_ = s.netLn.Close()
		}
		if s.hub != nil {
			s.hub.closeAll()
		}
		if s.pool != nil {
			s.pool.closeAll()
		}
		// The PTYs go with the server: a session whose server stopped is over.
		s.sessions.closeAll()
		// So do the tunnels: a forward outlives a client, never the server.
		s.closeAllForwards()
		s.stopMonitorWorkers()
		if s.logFile != nil {
			_ = s.logFile.Close()
		}
	})
}

func (s *Server) watchIdle() {
	if s.idle <= 0 {
		return
	}
	t := time.NewTicker(15 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-s.closed:
			return
		case <-t.C:
			last := time.Unix(0, s.lastUse.Load())
			if time.Since(last) >= s.idle {
				s.serverLogEvent(logInfo, "daemon", "", "idle, locking and exiting",
					"idle", s.idle.Round(time.Second))
				s.Shutdown()
				return
			}
		}
	}
}

// serveConn runs one connection. The first frame decides the path (the rule
// lives in internal/wire): a hello or an id is the mux path (proto 2); anything
// else is the legacy one-shot path (proto 1), which only a local IPC transport
// may use — wire.LegacyAllowed is the gate and is checked right there.
func (s *Server) serveConn(conn net.Conn, transport string) {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(2 * time.Hour))

	if tc, ok := conn.(*tls.Conn); ok {
		// Complete the handshake here so the device identity is known before
		// a single request is read.
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
		if err := tc.Handshake(); err != nil {
			s.serverLogEvent(logWarn, "daemon", "", "tls handshake failed", "err", err)
			return
		}
		_ = conn.SetDeadline(time.Now().Add(helloDeadline))
	}

	br := bufio.NewReaderSize(conn, 64<<10)
	// The first frame is read with a JSON decoder, not a line reader: a proto 1
	// client (the 0.3.1 CLI, the window) writes one JSON object with no
	// trailing newline and then waits for its answer. Decode reads exactly one
	// value; whatever it buffered beyond it is handed on through Buffered().
	dec := json.NewDecoder(br)
	var raw json.RawMessage
	if err := dec.Decode(&raw); err != nil {
		// A bare connect-and-close is how clients check "is an agent
		// running?"; it is not an error worth logging.
		if !errors.Is(err, io.EOF) {
			s.serverLogEvent(logWarn, "daemon", "", "malformed request", "err", err)
		}
		return
	}
	frame, ferr := wire.DecodeLine(raw)
	if ferr != nil {
		s.serverLogEvent(logWarn, "daemon", "", "malformed request", "err", ferr)
		return
	}
	rest := io.MultiReader(dec.Buffered(), br)
	// A pairing request is the other pre-authentication operation (with
	// hello): the connection has no device certificate yet, so it is one bare
	// JSON line ({"op":"pair",...}) rather than a mux request. It is answered
	// only on the network transport — a local socket has nothing to pair.
	if path, _ := wire.PathFor(frame.Kind); path == wire.PathLegacy && opFromRaw(frame.Raw) == "pair" {
		if !wire.LegacyAllowed(transport) {
			s.servePair(conn, frame.Raw, &sync.Mutex{})
			return
		}
		s.serverLogEvent(logWarn, "daemon", "", "pairing is only for network connections")
		return
	}
	if path, _ := wire.PathFor(frame.Kind); path == wire.PathLegacy {
		if !wire.LegacyAllowed(transport) {
			s.serverLogEvent(logWarn, "daemon", "", "legacy frame refused on a network connection", "transport", transport)
			return
		}
		s.serveLegacy(conn, &bufConn{Conn: conn, r: rest}, frame.Raw, transport)
		return
	}
	// Mux path: the device comes from the connection (device certificate, or
	// the local socket's own permissions), never from a request field.
	dev, derr := s.deviceOfConn(conn, transport)
	if derr != nil {
		_ = writeAck(conn, nil, &wire.HelloAck{Op: wire.OpHello, OK: false,
			Error: &proto.Error{Code: proto.ErrAuth, Message: derr.Error()}})
		return
	}
	s.serveMux(conn, rest, frame, dev, &sync.Mutex{}, transport != ipcNetworkTLS())
}

// acquireSlot queues a request when the daemon is already at MaxConcurrent.
// The wait is bounded by ctx and by shutdown, so a locked agent cannot leave
// clients hanging forever.
func (s *Server) acquireSlot(ctx context.Context) (func(), error) {
	if s.sem == nil {
		return func() {}, nil
	}
	select {
	case s.sem <- struct{}{}:
		return func() { <-s.sem }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-s.closed:
		return nil, errors.New("daemon: shutting down")
	}
}

func (s *Server) handle(conn net.Conn, req proto.Request) proto.Response {
	start := time.Now()
	reqID := newID()[:12]
	// The dial path only sees a context, so the source rides along on it and
	// the host-key callback can attribute a first-use trust to its real actor.
	ctx, cancel := context.WithCancel(withDialSource(
		withRequestID(context.Background(), reqID), sourceFor(nil, req)))
	defer cancel()
	ctx, _ = withApproverSlot(ctx)

	// If the client goes away (Ctrl-C, crashed agent), stop the remote work.
	watchDone := make(chan struct{})
	defer close(watchDone)
	go func() {
		buf := make([]byte, 1)
		for {
			if _, err := conn.Read(buf); err != nil {
				cancel()
				return
			}
			select {
			case <-watchDone:
				return
			default:
			}
		}
	}()

	resp := s.dispatch(ctx, req)
	resp.Action = req.Op
	if resp.Host == "" {
		resp.Host = req.Host
	}
	resp.DurationMs = time.Since(start).Milliseconds()
	s.redactResponse(&resp)
	s.record(ctx, req, resp, reqID)
	return resp
}

func (s *Server) dispatch(ctx context.Context, req proto.Request) (resp proto.Response) {
	defer func() {
		if r := recover(); r != nil {
			resp = proto.Response{Error: &proto.Error{
				Code:    proto.ErrInternal,
				Message: fmt.Sprintf("daemon panic: %v", r),
				Host:    req.Host,
			}}
		}
	}()

	// A model-facing request on the legacy/in-process path is held to the same
	// capability table a paired ai/mcp device is held to (W8-B2).
	if perr := legacyModelGate(ctx, req); perr != nil {
		return proto.Response{Error: perr, Host: req.Host}
	}

	switch req.Op {
	case proto.OpExec:
		return s.handleExec(ctx, req)
	case "script_list", "script_save", "script_delete", "script_import", "script_export",
		"settings_get", "settings_set",
		"completer_abbr_add", "completer_abbr_delete", "completer_prefs", "completer_clear_host",
		"ai_session_list", "ai_session_delete":
		if sharedOps[req.Op] {
			return s.handleSharedOp(ctx, req)
		}
		return fail(proto.ErrUnsupported, fmt.Sprintf("unknown op %q", req.Op), req.Host)
	case proto.OpUpload:
		return s.handleUpload(ctx, req)
	case proto.OpDownload:
		return s.handleDownload(ctx, req)
	case proto.OpHosts:
		return s.handleHosts(ctx, req)
	case proto.OpPing:
		return s.handlePing(ctx, req)
	case proto.OpHealth:
		return s.handleHealth(ctx, req)
	case proto.OpAlertsQuery:
		return s.handleAlertsQuery(req)
	case proto.OpScheduleList, proto.OpScheduleSave, proto.OpScheduleDelete:
		return s.handleScheduleOp(ctx, req)
	case proto.OpMonitorHistory:
		return s.handleMonitorHistory(ctx, req)
	case proto.OpMonitorPurge:
		return s.handleMonitorPurge(ctx, req)
	case proto.OpConfigEdit:
		return s.handleConfigEdit(ctx, req)
	case proto.OpAuditQuery:
		return s.handleAuditQuery(ctx, req)
	case proto.OpCopilotSend:
		return s.handleCopilotSend(ctx, req)
	case proto.OpSample:
		return s.handleSample(ctx, req)
	case proto.OpConfigGet:
		return s.handleConfigGet(req)
	case proto.OpTempHostSave, proto.OpTempHostGet, proto.OpTempHostForget,
		proto.OpTempHostSetPassword, proto.OpTempHostTrust:
		return s.handleTempHostOp(req)
	case proto.OpVaultPasswd:
		return s.handleVaultPasswd(req)
	case proto.OpHostTest:
		return s.handleHostTest(ctx, req)
	case proto.OpOpsStatusGet, proto.OpOpsStatusSave:
		return s.handleOpsStatusOp(req)
	case proto.OpAISessionSave, proto.OpAISessionRead:
		return s.handleAISessionOp(req)
	case proto.OpAIMemorySave:
		return s.handleAIMemorySave(req)
	case proto.OpCompleterState, proto.OpCompleterImport, proto.OpCompleterRecordsGet, proto.OpCompleterRecordAdd:
		return s.handleCompleterOp(req)
	case proto.OpScriptShow:
		return s.handleScriptShow(req)
	case proto.OpAIModels:
		return s.handleAIModels(ctx, req)
	case proto.OpPolicyList, proto.OpPolicySave, proto.OpPolicyDelete:
		return s.handlePolicyOp(ctx, req)
	case proto.OpDeviceList, proto.OpDeviceRevoke:
		return s.handleDeviceOp(ctx, req)
	case proto.OpLock:
		go func() {
			time.Sleep(50 * time.Millisecond)
			s.Shutdown()
		}()
		return ok(req.Op, req.Host)
	default:
		// An op the daemon has no handler for — one the table lists but no code
		// implements, or one nobody ever knew — is unsupported (exit 1), the
		// same answer the mux path's gate gives; usage is for a malformed
		// argument of an op that does exist (W8-B1).
		return fail(proto.ErrUnsupported, fmt.Sprintf("unknown op %q", req.Op), req.Host)
	}
}

// handleHosts answers OpHosts. Requests from AI/MCP only see the hosts whose
// 「允许 AI 操作」 is on: a host the user turned off for AI is invisible to the
// model, not merely unlisted. Human CLI and GUI requests list the full
// catalogue, temporary connections included (marked temporary).
func (s *Server) handleHosts(ctx context.Context, req proto.Request) proto.Response {
	cfg := s.config()
	aiFiltered := aiPolicyApplies(ctx, req)
	saved := cfg.Aliases()
	sort.Strings(saved)
	out := make([]proto.HostInfo, 0, len(saved))
	for _, a := range saved {
		h := cfg.Hosts[a]
		if aiFiltered && !cfg.AIHostAllowed(h) {
			continue
		}
		out = append(out, hostInfoOf(cfg, h, false))
	}
	// Temporary connections are listed too: the AI's ssh_hosts has to see the
	// host the human just opened. The flag says it is not in the catalogue, so
	// a model never treats it as something that will still be there later.
	for _, a := range s.tempAliases() {
		h := s.tempHost(a)
		if aiFiltered && !cfg.AIHostAllowed(h) {
			continue
		}
		out = append(out, hostInfoOf(cfg, h, true))
	}
	// Clusters travel with the host list: the catalogue's clusters in name
	// order, each with its members resolved against the catalogue (explicit
	// members first, then the hosts the selector matches). AI/MCP callers see
	// them trimmed the same way the host list is: a host they may not touch
	// must not leak through a cluster's members, declaration or roles.
	clusters := clusterInfos(cfg)
	if aiFiltered {
		clusters = filterClustersForAI(cfg, clusters)
	}
	rev := cfg.ConfigRev
	return proto.Response{OK: true, Hosts: out, Clusters: clusters, Rev: &rev}
}

// clusterInfos is the wire view of the configured clusters: name order, the
// members resolved with config.ResolveClusterMembers (so the client sees the
// same member list the daemon would act on), and the declaration beside them
// so a client can tell explicit members from selector matches.
func clusterInfos(cfg *config.Config) []proto.ClusterInfo {
	names := cfg.ClusterNames()
	if len(names) == 0 {
		return nil
	}
	hosts := cfg.HostMetas()
	out := make([]proto.ClusterInfo, 0, len(names))
	for _, name := range names {
		cl := cfg.Clusters[name]
		members := config.ResolveClusterMembers(cl, hosts)
		if members == nil {
			members = []string{}
		}
		var roles map[string]string
		if len(cl.Roles) > 0 {
			roles = make(map[string]string, len(cl.Roles))
			for alias, role := range cl.Roles {
				roles[alias] = role
			}
		}
		out = append(out, proto.ClusterInfo{
			Name:     name,
			Members:  members,
			Declared: append([]string(nil), cl.Members...),
			Tags:     append([]string(nil), cl.Tags...),
			Group:    cl.Group,
			Keyword:  cl.Keyword,
			Roles:    roles,
			Notes:    cl.Notes,
		})
	}
	return out
}

// hostInfoOf is the catalogue entry a front end sees. temporary marks a host
// that lives in this process only. The AI switches are the effective values
// (AIHostAllowed/AIHostNeedsConfirm/AIHostConfirmWindow), so a front end can
// render them without re-deriving the fallbacks.
func hostInfoOf(cfg *config.Config, h *config.Host, temporary bool) proto.HostInfo {
	elevate := ""
	if h.Elevate != nil {
		elevate = h.Elevate.Mode
	}
	aiState := config.HostAIAllow
	if !cfg.AIHostAllowed(h) {
		aiState = config.HostAIDeny
	}
	return proto.HostInfo{
		Alias:           h.Alias,
		Addr:            h.Addr,
		User:            h.User,
		Auth:            h.Auth.Type,
		HostKey:         h.HostKey,
		Workdir:         h.Workdir,
		Elevate:         elevate,
		Group:           h.Group,
		Favorite:        h.Favorite,
		Tags:            append([]string(nil), h.Tags...),
		Notes:           h.Notes,
		Jump:            append([]string(nil), h.Jump...),
		Temporary:       temporary,
		AI:              aiState,
		AIConfirm:       cfg.AIHostNeedsConfirm(h),
		AIConfirmWindow: int(cfg.AIHostConfirmWindow(h) / time.Second),
	}
}

func (s *Server) handlePing(ctx context.Context, req proto.Request) proto.Response {
	h, err := s.hostFor(req.Host)
	if err != nil {
		return fail(proto.ErrUnknownHost, err.Error(), req.Host)
	}
	if denied := s.aiHostGate(ctx, req, h); denied != nil {
		return *denied
	}
	ctx, cancel := context.WithTimeout(ctx, s.config().Timeout(h))
	defer cancel()

	run := func(client *conn) runResult {
		session, err := client.NewSession()
		if err != nil {
			return runResult{runErr: err, broken: isConnError(err)}
		}
		defer session.Close()
		// Cheap round trip proving the channel works, no output required.
		if _, err := session.Output("true"); err != nil {
			return runResult{runErr: err, broken: isConnError(err)}
		}
		return runResult{}
	}
	jumpPath, res, err := s.runWithReconnect(ctx, h, run)
	if err != nil {
		resp := failErr(err, req.Host)
		resp.JumpPath = jumpPath
		return resp
	}
	if res.timedOut {
		return fail(proto.ErrTimeout, fmt.Sprintf("ping timed out after %s", s.config().Timeout(h)), req.Host)
	}
	if res.runErr != nil {
		return fail(proto.ErrRemote, res.runErr.Error(), req.Host)
	}
	resp := ok(proto.OpPing, req.Host)
	resp.Remote = h.Addr
	resp.JumpPath = jumpPath
	return resp
}

func ok(action, host string) proto.Response {
	return proto.Response{OK: true, Action: action, Host: host}
}

func fail(code, msg, host string) proto.Response {
	return proto.Response{
		OK:    false,
		Host:  host,
		Error: &proto.Error{Code: code, Message: strings.TrimSpace(msg), Host: host},
	}
}

// redactResponse scrubs every known secret from anything leaving the daemon.
func (s *Server) redactResponse(r *proto.Response) {
	if r.Error != nil {
		r.Error.Message = s.redact(r.Error.Message)
	}
	r.Stdout = s.redact(r.Stdout)
	r.Stderr = s.redact(r.Stderr)
	r.Local = s.redact(r.Local)
	r.Remote = s.redact(r.Remote)
}

func (s *Server) redact(in string) string {
	for _, sec := range s.secretList() {
		if sec != "" {
			in = strings.ReplaceAll(in, sec, "***")
		}
	}
	if s.redactTokens {
		in = redactTokenPatterns(in)
	}
	return in
}

// secretList is the snapshot-taking half of redact: anyone scrubbing a value
// that leaves the process must read the list under the lock, because SetConfig
// replaces it whenever a password is saved while the daemon runs.
func (s *Server) secretList() []string {
	s.secretsMu.RLock()
	defer s.secretsMu.RUnlock()
	return s.secrets
}

func (s *Server) record(ctx context.Context, req proto.Request, resp proto.Response, reqID string) {
	// The source is settled once here from the context: on the network path it
	// came from the authenticated device, never from the request body.
	req.Source = sourceFor(ctx, req)
	entry := auditFromRequest(req, resp, s.redact)
	// Six identity fields: the connection's device (or "local" for the legacy
	// IPC path) and who answered the approval, when one was asked.
	auditDeviceFor(ctx, &entry)
	s.audit.write(entry)
	s.logRequest(req, entry, resp, reqID)
}

// logRequest is the daemon-log half of record, split out so a caller that
// builds its own audit entry (recordMux, for the session ops) logs the same
// line.
func (s *Server) logRequest(req proto.Request, entry auditEntry, resp proto.Response, reqID string) {
	s.serverLogEvent(logInfo, "daemon", reqID, "request",
		"op", req.Op,
		"host", req.Host,
		"source", entry.Source,
		"actor", entry.Actor,
		"tool", entry.Tool,
		"elevated", resp.Elevated,
		"ok", resp.OK,
		"exit_code", entry.ExitCode,
		"error_code", entry.ErrorCode,
		"approval", resp.Approval,
		"duration_ms", resp.DurationMs,
		"bytes", resp.Bytes,
	)
}

// startEndpointGuard watches the endpoint socket for a takeover. Another
// process (an older hufu-ssh window, say) can unlink the socket file and bind
// its own; from then on every new client reaches that process instead of this
// server, while this one keeps running with the vault open. Two writers on one
// vault is the one state we refuse to stay in: notice it, leave a trace in the
// audit log, and stop listening.
func (s *Server) startEndpointGuard() {
	interval := s.endpointGuard
	if interval == 0 {
		interval = defaultEndpointGuard
	}
	if interval < 0 {
		return
	}
	want, ok := endpointIdentity(s.ep.Addr)
	if !ok {
		return // not a unix socket (a pipe cannot be replaced this way)
	}
	go func() {
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-s.closed:
				return
			case <-t.C:
			}
			got, ok := endpointIdentity(s.ep.Addr)
			if ok && got == want {
				continue
			}
			s.reportEndpointStolen(want, got, ok)
			s.Shutdown()
			return
		}
	}()
}

// reportEndpointStolen records the takeover in the audit trail and the log.
func (s *Server) reportEndpointStolen(want, got string, present bool) {
	detail := fmt.Sprintf("endpoint %s now resolves to %s (was %s): another process replaced the socket; stopping the listener",
		s.ep.Addr, got, want)
	if !present {
		detail = fmt.Sprintf("endpoint %s is gone (was %s): another process removed the socket; stopping the listener",
			s.ep.Addr, want)
	}
	s.audit.write(auditEntry{
		Time:   time.Now().UTC().Format(time.RFC3339Nano),
		Op:     "endpoint_stolen",
		Actor:  "system",
		Source: proto.SourceServer,
		Detail: s.redact(detail),
		OK:     false,
	})
	s.serverLogEvent(logWarn, "daemon", "", "endpoint stolen, stopping", "endpoint", s.ep.Addr)
}

// NetworkAddr is the address the TLS listener actually bound (host:port): with
// ":0" in Network.Addr this is the only way to learn the port. Empty while no
// network listener is running.
func (s *Server) NetworkAddr() string {
	if v, ok := s.netAddr.Load().(string); ok {
		return v
	}
	return ""
}
