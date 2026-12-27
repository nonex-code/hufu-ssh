package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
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
	"github.com/nonex-code/hufu-ssh/internal/daemon"
	"github.com/nonex-code/hufu-ssh/internal/ipc"
	"github.com/nonex-code/hufu-ssh/internal/onagent"
	"github.com/nonex-code/hufu-ssh/internal/proto"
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
