package main

import (
	"context"
	"crypto/ed25519"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"golang.org/x/term"

	"github.com/nonex-code/hufu-ssh/internal/agent"
	"github.com/nonex-code/hufu-ssh/internal/appdir"
	"github.com/nonex-code/hufu-ssh/internal/client"
	"github.com/nonex-code/hufu-ssh/internal/config"
	"github.com/nonex-code/hufu-ssh/internal/daemon"
	"github.com/nonex-code/hufu-ssh/internal/ipc"
	"github.com/nonex-code/hufu-ssh/internal/onagent"
	"github.com/nonex-code/hufu-ssh/internal/prompt"
	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/servconf"
	"github.com/nonex-code/hufu-ssh/internal/serverauth"
	"github.com/nonex-code/hufu-ssh/internal/update"
	"github.com/nonex-code/hufu-ssh/internal/version"
)

func cmdInit(args []string) int {
	spec := map[string]bool{"vault": true, "force": false}
	f, err := parseFlags(args, spec)
	if err != nil {
		fatalf("%v", err)
	}
	if len(f.pos) > 0 {
		fatalf("unexpected argument %q", f.pos[0])
	}
	vp, err := agent.DefaultVaultPath(f.str("vault", ""))
	if err != nil {
		fatalf("%v", err)
	}
	if f.bool("force") {
		if err := os.Remove(vp); err != nil && !os.IsNotExist(err) {
			fatalf("remove %s: %v", vp, err)
		}
	}
	if err := agent.CreateVault(vp, terminalPrompter); err != nil {
		fatalf("%v", err)
	}

	fmt.Fprintf(os.Stderr, `
vault: %s

Next steps:
  1. Add a server: "hufu-ssh config edit" (or use the desktop app's + button).
  2. Start the agent yourself with "hufu-ssh daemon". You will be asked for the
     master password once; the catalogue is only ever decrypted in memory.
  3. The agent only ever runs: hufu-ssh mcp  (or exec/upload/download)
`, vp)
	return 0
}

func cmdDaemon(args []string) int {
	spec := map[string]bool{
		"vault": true, "endpoint": true,
		"idle-lock": true, "no-idle-lock": false, "audit-log": true,
	}
	f, err := parseFlags(args, spec)
	if err != nil {
		fatalf("%v", err)
	}
	if len(f.pos) > 0 {
		fatalf("unexpected argument %q", f.pos[0])
	}
	return runServerForeground(f)
}

// cmdServe is the server form: the credential holder, run in the foreground on
// a server or a jump host, and — with --listen — reachable from paired client
// devices over TLS. Without --listen it serves the local endpoint only, the
// same way "hufu-ssh daemon" does.
func cmdServe(args []string) int {
	spec := map[string]bool{
		"vault": true, "endpoint": true,
		"idle-lock": true, "no-idle-lock": false, "audit-log": true,
		"listen": true, "allow-remote": false,
	}
	f, err := parseFlags(args, spec)
	if err != nil {
		fatalf("%v", err)
	}
	if len(f.pos) > 0 {
		fatalf("unexpected argument %q", f.pos[0])
	}
	if err := checkServeListen(f.str("listen", ""), f.bool("allow-remote")); err != nil {
		fatalf("%v", err)
	}
	return runServe(f)
}

// errListenNeedsAllowRemote is the refusal for a network bind without the
// explicit opt-in: exposing the credential holder to a network is a decision,
// not a default.
var errListenNeedsAllowRemote = errors.New("a non-loopback --listen needs --allow-remote")

// checkServeListen validates --listen / --allow-remote. Binding anything but
// loopback exposes the credential holder to the network, so it takes the
// explicit --allow-remote.
func checkServeListen(listen string, allowRemote bool) error {
	if listen == "" {
		return nil
	}
	host, port, err := net.SplitHostPort(listen)
	if err != nil || port == "" {
		return fmt.Errorf("--listen %q: want host:port", listen)
	}
	if !isLoopbackHost(host) && !allowRemote {
		return fmt.Errorf("--listen %s: %w", listen, errListenNeedsAllowRemote)
	}
	return nil
}

// isLoopbackHost reports whether host names this machine only. An empty host
// (":7443") binds every interface, so it is not loopback.
func isLoopbackHost(host string) bool {
	if host == "" {
		return false
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// cmdServer is the server form's subcommand group. There is one subcommand
// today: "embedded", the local server a desktop client starts for itself.
func cmdServer(args []string) int {
	if len(args) == 0 {
		fatalf("usage: hufu-ssh server embedded [--vault PATH] [--endpoint ADDR]")
	}
	switch args[0] {
	case "embedded":
		return cmdServerEmbedded(args[1:])
	default:
		fatalf("unknown server subcommand %q (want \"embedded\")", args[0])
		return proto.ExitUsage
	}
}

// cmdServerEmbedded is the single-machine form (zero config): the client
// starts it on demand when nothing is listening on the local endpoint. It is
// the same program as "hufu-ssh agent --auto" — same prompt chain, same idle
// lock, same lifetime — and the old name stays because a client spawned by an
// older build still asks for it. It never listens on the network: --listen is
// not in its flag table, so it is refused as an unknown flag. Diagnostics go
// to ~/.hufu-ssh/agent.log, the file the on-demand agent already writes.
// embeddedFlags is the whole flag surface of the embedded server. --listen is
// deliberately absent: the single-machine form never listens on the network,
// so asking for one is an unknown-flag error rather than a silent no-op.
var embeddedFlags = map[string]bool{
	"vault": true, "endpoint": true,
	"idle-lock": true, "no-idle-lock": false, "audit-log": true,
}

func cmdServerEmbedded(args []string) int {
	f, err := parseFlags(args, embeddedFlags)
	if err != nil {
		fatalf("server embedded: %v", err)
	}
	if len(f.pos) > 0 {
		fatalf("unexpected argument %q", f.pos[0])
	}
	lg := log.New(openAgentLog(), "hufu-ssh server embedded: ", log.LstdFlags)
	return runAutoAgent(f, lg)
}

// openAgentLog opens ~/.hufu-ssh/agent.log for the embedded server. A failure
// is not fatal: stderr is still a destination (and is already the agent log
// when a client spawned us).
func openAgentLog() io.Writer {
	f, err := os.OpenFile(onagent.AgentLogPath(), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return os.Stderr
	}
	return f
}

// runServerForeground is the shared body of "serve" and "daemon": unlock, log
// the effective settings, serve until interrupted or idle-locked.
func runServerForeground(f *flags) int {
	ep, err := endpointFor(f)
	if err != nil {
		fatalf("%v", err)
	}
	vp, err := agent.DefaultVaultPath(f.str("vault", ""))
	if err != nil {
		fatalf("%v", err)
	}

	var override time.Duration
	if v := f.str("idle-lock", ""); v != "" {
		d, perr := time.ParseDuration(v)
		if perr != nil {
			fatalf("--idle-lock: %v", perr)
		}
		override = d
	}

	lg := log.New(os.Stderr, "hufu-ssh: ", log.LstdFlags)
	a, err := agent.Open(agent.Options{
		VaultPath:       vp,
		Endpoint:        ep,
		Logger:          lg,
		Prompt:          terminalPrompter,
		AuditPath:       f.str("audit-log", ""),
		IdleLock:        override,
		DisableIdleLock: f.bool("no-idle-lock"),
	})
	if err != nil {
		fatalf("%v", err)
	}

	if runtime.GOOS != "windows" {
		if fi, err := os.Stat(vp); err == nil && fi.Mode().Perm()&0o077 != 0 {
			lg.Printf("warning: %s is readable by other users (mode %04o)", vp, fi.Mode().Perm())
		}
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	cfg := a.Config()
	lg.Printf("vault %s unlocked", vp)
	lg.Printf("endpoint %s", a.Endpoint)
	lg.Printf("%d host(s) available", len(a.Hosts))
	if len(a.Hosts) == 0 {
		lg.Printf("no hosts configured yet: add one with \"hufu-ssh config edit\" (or the desktop app), then restart the daemon")
	}
	lg.Printf("upload roots: %s", strings.Join(cfg.Defaults.UploadRoots, ", "))
	lg.Printf("download roots: %s", strings.Join(cfg.Defaults.DownloadRoots, ", "))
	lg.Printf("idle lock: %s", time.Duration(cfg.Defaults.IdleLock))
	lg.Printf("ready; press Ctrl-C to lock")

	if err := a.Serve(ctx); err != nil {
		lg.Printf("stopped: %v", err)
		return 1
	}
	lg.Printf("stopped, keys dropped")
	return 0
}

// terminalPrompter prefers HUFU_MASTER_PASSWORD so the daemon can run
// unattended, otherwise it reads from the console without echo.
func terminalPrompter(what string) (string, error) {
	if v := os.Getenv("HUFU_MASTER_PASSWORD"); v != "" {
		return v, nil
	}
	fd := int(os.Stdin.Fd())
	if !term.IsTerminal(fd) {
		return "", fmt.Errorf("stdin is not a terminal: set HUFU_MASTER_PASSWORD to run unattended")
	}
	fmt.Fprintf(os.Stderr, "hufu-ssh %s: ", what)
	b, err := term.ReadPassword(fd)
	fmt.Fprintln(os.Stderr)
	if err != nil {
		return "", fmt.Errorf("read password: %w", err)
	}
	if len(b) == 0 {
		return "", fmt.Errorf("empty password")
	}
	return string(b), nil
}

// --- doctor / replay ---------------------------------------------------------

type diagReport struct {
	Version  string `json:"version"`
	Vault    string `json:"vault"`
	Config   string `json:"config"`
	Endpoint string `json:"endpoint"`
	// User is the account the endpoint name is derived from on Windows
	// (the pipe is \\.\pipe\hufu-ssh-agent-<user>), so a front end started
	// under another account shows up here at once.
	User     string `json:"user,omitempty"`
	AuditLog string `json:"audit_log"`
	LogPath  string `json:"log_path"`
	Daemon   string `json:"daemon"`
	Hosts    int    `json:"hosts,omitempty"`
	Error    string `json:"error,omitempty"`
}

// cmdDoctor prints the facts a support request needs: version, paths, endpoint,
// log target and whether a daemon answers. It never unlocks the vault.
func cmdDoctor(args []string) int {
	spec := map[string]bool{"vault": true, "endpoint": true, "json": false}
	f, err := parseFlags(args, spec)
	if err != nil {
		fatalf("%v", err)
	}
	if len(f.pos) > 0 {
		fatalf("unexpected argument %q", f.pos[0])
	}
	ep, err := endpointFor(f)
	if err != nil {
		fatalf("%v", err)
	}
	vp, err := agent.DefaultVaultPath(f.str("vault", ""))
	if err != nil {
		fatalf("%v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	rep := collectDiagnostics(ctx, ep, vp, probeAgent)
	if f.bool("json") {
		enc := json.NewEncoder(os.Stdout)
		enc.SetEscapeHTML(false)
		enc.SetIndent("", "  ")
		if err := enc.Encode(rep); err != nil {
			fatalf("%v", err)
		}
		return 0
	}
	fmt.Print(diagText(rep))
	return 0
}

func collectDiagnostics(ctx context.Context, ep ipc.Endpoint, vaultPath string, probe func(context.Context, ipc.Endpoint) (string, int, error)) diagReport {
	rep := diagReport{
		Version: version.Value,
		Vault:   vaultPath,
		// The catalogue is sealed inside the vault, so the vault file is the
		// config file; report the directory that holds it (window state, audit
		// log, recordings) instead of printing the same path on two lines.
		Config:   filepath.Dir(vaultPath),
		Endpoint: ep.String(),
		User:     onagent.CurrentUser(),
		LogPath:  os.Getenv("HUFU_LOG_FILE"),
	}
	if rep.LogPath == "" {
		rep.LogPath = "stderr"
	}
	if p, err := appdir.AuditLogPath(); err == nil {
		rep.AuditLog = p
	}
	if probe != nil {
		status, hosts, err := probe(ctx, ep)
		rep.Daemon, rep.Hosts = status, hosts
		if err != nil {
			rep.Error = err.Error()
		}
	}
	return rep
}

func diagText(r diagReport) string {
	var b strings.Builder
	fmt.Fprintf(&b, "hufu-ssh %s\n", r.Version)
	fmt.Fprintf(&b, "vault: %s\n", r.Vault)
	fmt.Fprintf(&b, "config dir: %s\n", r.Config)
	fmt.Fprintf(&b, "endpoint: %s\n", r.Endpoint)
	if r.User != "" {
		fmt.Fprintf(&b, "user: %s\n", r.User)
	}
	fmt.Fprintf(&b, "audit log: %s\n", r.AuditLog)
	fmt.Fprintf(&b, "log: %s\n", r.LogPath)
	if r.Hosts > 0 {
		fmt.Fprintf(&b, "daemon: %s (%d hosts)\n", r.Daemon, r.Hosts)
	} else {
		fmt.Fprintf(&b, "daemon: %s\n", r.Daemon)
	}
	if r.Error != "" {
		fmt.Fprintf(&b, "error: %s\n", r.Error)
	}
	return b.String()
}

// probeAgent is the doctor's connection check: one host list call, no unlock.
func probeAgent(ctx context.Context, ep ipc.Endpoint) (string, int, error) {
	resp := client.Call(ctx, ep, proto.Request{Op: proto.OpHosts, Source: proto.SourceCLI})
	if resp.Error != nil {
		if resp.Error.Code == proto.ErrDaemonDown {
			return "not running", 0, nil
		}
		return "error", 0, fmt.Errorf("%s: %s", resp.Error.Code, resp.Error.Message)
	}
	return "running", len(resp.Hosts), nil
}

// cmdReplay hands a cast to asciinema instead of reimplementing a player.
func cmdReplay(args []string) int {
	f, err := parseFlags(args, map[string]bool{})
	if err != nil {
		fatalf("%v", err)
	}
	if len(f.pos) != 1 {
		fatalf("usage: hufu-ssh replay <recording.cast>")
	}
	exe, argv, err := daemon.ReplayCommand(f.pos[0])
	if err != nil {
		fatalf("%v", err)
	}
	cmd := exec.Command(exe, argv...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		fatalf("replay: %v", err)
	}
	return 0
}

// cmdRollback restores the executable saved by the last update. It is the
// manual escape hatch when the new build cannot start at all.
func cmdRollback(args []string) int {
	f, err := parseFlags(args, map[string]bool{})
	if err != nil {
		fmt.Fprintf(os.Stderr, "hufu-ssh: %v\n", err)
		return 1
	}
	if len(f.pos) > 0 {
		fmt.Fprintf(os.Stderr, "hufu-ssh: unexpected argument %q (usage: hufu-ssh rollback)\n", f.pos[0])
		return 1
	}
	return cmdRollbackWith(update.Rollback)
}

// cmdRollbackWith takes the rollback function so the failure path is testable
// without touching the running test binary.
func cmdRollbackWith(rollback func() error) int {
	if err := rollback(); err != nil {
		fmt.Fprintf(os.Stderr, "hufu-ssh: rollback: %v\n", err)
		return 1
	}
	fmt.Fprintln(os.Stderr, "hufu-ssh: previous executable restored; restart the app")
	return 0
}

// runServe is the "serve" body. It unlocks the vault itself (OwnVault: the
// daemon keeps the master key, so it can drop it on vault_lock and take it
// again on unlock without the window process), optionally listens for devices
// over TLS, and serves until interrupted.
func runServe(f *flags) int {
	ep, err := endpointFor(f)
	if err != nil {
		fatalf("%v", err)
	}
	vp, err := agent.DefaultVaultPath(f.str("vault", ""))
	if err != nil {
		fatalf("%v", err)
	}
	var override time.Duration
	if v := f.str("idle-lock", ""); v != "" {
		d, perr := time.ParseDuration(v)
		if perr != nil {
			fatalf("--idle-lock: %v", perr)
		}
		override = d
	}
	lg := log.New(os.Stderr, "hufu-ssh: ", log.LstdFlags)

	netOpts, err := buildNetworkOptions(vp, f.str("listen", ""), lg)
	if err != nil {
		fatalf("%v", err)
	}
	if runtime.GOOS != "windows" {
		if fi, err := os.Stat(vp); err == nil && fi.Mode().Perm()&0o077 != 0 {
			lg.Printf("warning: %s is readable by other users (mode %04o)", vp, fi.Mode().Perm())
		}
	}

	plain, pw, err := agent.Unlock(vp, terminalPrompter, lg)
	if err != nil {
		fatalf("%v", err)
	}
	cfg, err := config.Parse(plain, filepath.Dir(vp))
	if err != nil {
		fatalf("config: %v", err)
	}
	switch {
	case f.bool("no-idle-lock"):
		cfg.Defaults.IdleLock = -1
	case override != 0:
		cfg.Defaults.IdleLock = config.Duration(override)
	}
	srv, err := daemon.New(daemon.Options{
		Config:      cfg,
		Endpoint:    ep,
		VaultPath:   vp,
		Logger:      lg,
		AuditPath:   f.str("audit-log", ""),
		MFAPrompt:   prompt.MFA,
		SessionInit: true,
		Network:     netOpts,
		OwnVault:    true,
		VaultKey:    pw,
	})
	if err != nil {
		fatalf("%v", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	lg.Printf("vault %s unlocked", vp)
	lg.Printf("endpoint %s", ep)
	if netOpts != nil {
		lg.Printf("listening on tls://%s (server_id %s)", netOpts.Addr, netOpts.ServerID)
		if netOpts.RemoteUnlock {
			lg.Printf("remote unlock: enabled (allow_remote_unlock=true)")
		} else {
			lg.Printf("remote unlock: disabled (allow_remote_unlock=false)")
		}
	}
	lg.Printf("%d host(s) available", len(cfg.Aliases()))
	lg.Printf("idle lock: %s", time.Duration(cfg.Defaults.IdleLock))
	lg.Printf("ready; press Ctrl-C to lock")
	if err := srv.Serve(ctx); err != nil {
		lg.Printf("stopped: %v", err)
		return 1
	}
	lg.Printf("stopped, keys dropped")
	return 0
}

// buildNetworkOptions wires the network side of serve from the server's own
// files: server.json (device ledger, remote-unlock switch, server id) and
// server.key (the server's identity; generated on first use). It returns nil
// when --listen was not given: the local endpoint only.
func buildNetworkOptions(vaultPath, listen string, lg *log.Logger) (*daemon.NetworkOptions, error) {
	if strings.TrimSpace(listen) == "" {
		return nil, nil
	}
	dir := filepath.Dir(vaultPath)
	load, err := servconf.LoadServer(dir)
	if err != nil {
		return nil, fmt.Errorf("server.json: %w", err)
	}
	if load.Warning != "" {
		lg.Printf("warning: %s", load.Warning)
	}
	srv := load.Server
	if srv == nil {
		srv, err = servconf.NewServer(version.Value)
		if err != nil {
			return nil, err
		}
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, err
		}
		if err := servconf.SaveServer(dir, srv); err != nil {
			return nil, err
		}
		lg.Printf("created %s (server_id %s)", servconf.ServerPath(dir), srv.ServerID)
	}
	key, keyLoad, created, err := serverauth.LoadOrGenerateServerKey(servconf.KeyPath(dir))
	if err != nil {
		return nil, fmt.Errorf("server key: %w", err)
	}
	if created {
		lg.Printf("generated server key %s", servconf.KeyPath(dir))
	}
	if keyLoad.Warning != "" {
		lg.Printf("warning: %s", keyLoad.Warning)
	}
	id, err := serverauth.NewIdentity(key, "hufu-ssh", time.Now())
	if err != nil {
		return nil, err
	}
	ledger := load.TrustedDevices()
	lookup := func(pub ed25519.PublicKey) (serverauth.Device, bool) {
		for _, d := range ledger {
			if d.Revoked {
				continue
			}
			p, ok := parseDevicePubKey(d.PubKey)
			if !ok || !p.Equal(pub) {
				continue
			}
			return serverauth.Device{ID: d.ID, Name: d.Name, Kind: d.Kind, Caps: d.Caps}, true
		}
		return serverauth.Device{}, false
	}
	tlsCfg, err := serverauth.ServerTLSConfig(id, lookup)
	if err != nil {
		return nil, err
	}
	remote := load.RemoteUnlockAllowed()
	if runtime.GOOS == "windows" && remote {
		// Until the Windows ACL check exists, a server.json mode cannot be
		// verified, so the remote-unlock switch is never honoured there.
		remote = false
		lg.Printf("warning: allow_remote_unlock is ignored on windows until the ACL check exists")
	}
	return &daemon.NetworkOptions{
		Addr:         listen,
		TLS:          tlsCfg,
		Lookup:       lookup,
		ServerID:     srv.ServerID,
		Schema:       srv.Schema,
		RemoteUnlock: remote,
	}, nil
}

// parseDevicePubKey reads a device's Ed25519 public key from server.json. The
// canonical form is standard base64 of the 32-byte key, optionally prefixed
// with "ed25519:"; hex and PEM are accepted too.
func parseDevicePubKey(s string) (ed25519.PublicKey, bool) {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "ed25519:")
	if strings.HasPrefix(s, "-----BEGIN") {
		block, _ := pem.Decode([]byte(s))
		if block == nil {
			return nil, false
		}
		if pub, err := x509.ParsePKIXPublicKey(block.Bytes); err == nil {
			if ed, ok := pub.(ed25519.PublicKey); ok {
				return ed, true
			}
		}
		return nil, false
	}
	if raw, err := base64.StdEncoding.DecodeString(s); err == nil && len(raw) == ed25519.PublicKeySize {
		return ed25519.PublicKey(raw), true
	}
	if raw, err := hex.DecodeString(s); err == nil && len(raw) == ed25519.PublicKeySize {
		return ed25519.PublicKey(raw), true
	}
	return nil, false
}
