// Command hufu-ssh is one program: the desktop window, the AI-facing CLI, the
// MCP server and the credential-holding agent. Which one runs depends on the
// arguments; the window opens when there are none.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"runtime/debug"
	"strings"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/agent"
	"github.com/nonex-code/hufu-ssh/internal/appdir"
	"github.com/nonex-code/hufu-ssh/internal/client"
	"github.com/nonex-code/hufu-ssh/internal/config"
	"github.com/nonex-code/hufu-ssh/internal/daemon"
	"github.com/nonex-code/hufu-ssh/internal/gui"
	"github.com/nonex-code/hufu-ssh/internal/ipc"
	"github.com/nonex-code/hufu-ssh/internal/onagent"
	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/update"
	"github.com/nonex-code/hufu-ssh/internal/version"
	"github.com/nonex-code/hufu-ssh/internal/vtlib"
)

func main() {
	// Nothing may vanish without a trace: a panic on the way up is written to
	// ~/.hufu-ssh/crash.log (the window has no console to print to) and the
	// process leaves with status 3. Fatal errors that cannot be recovered at
	// all (a concurrent map write, a panic in a goroutine nobody recovers) go
	// to the same file through the runtime's own crash output.
	defer func() {
		if r := recover(); r != nil {
			gui.RecordCrash("main", r, debug.Stack())
			os.Exit(3)
		}
	}()
	gui.EnableFatalCrashOutput()
	// An install upgraded from the pre-rename build keeps its vault: move
	// ~/.ai-ssh to ~/.hufu-ssh once, before anything reads it.
	_ = appdir.Migrate()
	// A previous update keeps the old binary beside this one. If this build is
	// too broken to print its version, restore the working copy before any
	// window or daemon tries to use it.
	if err := update.StartupCheck(nil); err != nil {
		fmt.Fprintf(os.Stderr, "hufu-ssh: %v\n", err)
		if errors.Is(err, update.ErrRolledBack) {
			return
		}
	}
	args := os.Args[1:]
	if len(args) == 0 {
		// Double-clicking the binary opens the window, with no console.
		os.Exit(cmdGUI(nil))
	}
	if args[0] != "gui" {
		attachConsole()
	}
	os.Exit(run(args))
}

func run(args []string) int {
	if len(args) == 0 {
		return cmdGUI(nil)
	}
	cmd, rest := args[0], args[1:]
	switch cmd {
	case "gui":
		return cmdGUI(rest)
	case "exec":
		return cmdExec(rest)
	case "upload":
		return cmdUpload(rest)
	case "download":
		return cmdDownload(rest)
	case "hosts":
		return cmdHosts(rest)
	case "ping":
		return cmdPing(rest)
	case "monitor":
		return cmdMonitor(rest)
	case "cluster":
		return cmdCluster(rest)
	case "container":
		return cmdContainer(rest)
	case "facts":
		return cmdFacts(rest)
	case "check":
		return cmdCheck(rest)
	case "safe":
		return cmdSafe(rest)
	case "run":
		return cmdRun(rest)
	case "agent":
		return cmdAgent(rest)
	case "daemon":
		return cmdDaemon(rest)
	case "serve":
		return cmdServe(rest)
	case "server":
		// "server pair" and "server device ..." live in paircli.go; everything
		// else under "server" stays with daemoncmd.go (the embedded server).
		if rc, handled := cmdServerPairDevice(rest); handled {
			return rc
		}
		if rc, handled := cmdServerBackupRestore(rest); handled {
			return rc
		}
		return cmdServer(rest)
	case "connect":
		return cmdConnect(rest)
	case "doctor", "diag":
		return cmdDoctor(rest)
	case "replay":
		return cmdReplay(rest)
	case "rollback":
		return cmdRollback(rest)
	case "mcp":
		return cmdMCP(rest)
	case "init":
		return cmdInit(rest)
	case "passwd":
		return cmdPasswd(rest)
	case "config":
		return cmdConfig(rest)
	case "audit":
		return cmdAudit(rest)
	case "version", "--version", "-v":
		fmt.Printf("hufu-ssh %s\n", version.Value)
		return 0
	case "help", "--help", "-h":
		usage(os.Stdout)
		return 0
	default:
		usage(os.Stderr)
		return failResp(cmd, proto.ErrUsage, fmt.Sprintf("unknown command %q", cmd))
	}
}

func usage(w *os.File) {
	fmt.Fprint(w, `hufu-ssh `+version.Value+` - Hufu, an SSH client for AI agents; credentials never leave the local agent.

  hufu-ssh
        Open the desktop window (same as "hufu-ssh gui"). This is the only
        program to install: the window, the CLI, MCP and the agent are one
        binary.

  hufu-ssh gui [--vault PATH] [--endpoint ADDR]
        Open the desktop window explicitly.

  hufu-ssh mcp [--endpoint ADDR] [--expose-addr] [--flat-tools]
        Speak the Model Context Protocol on stdin/stdout and forward tool calls
        to the agent. Contains no credentials: safe for an AI host to spawn.
        If no agent is running, one is started and the user is asked for the
        master password. stdout carries the protocol only; logs go to stderr.

  hufu-ssh init [--vault PATH] [--force]
        Create the encrypted vault now (first unlock does this automatically).

  hufu-ssh passwd [--vault PATH] [--endpoint ADDR]
        Change the master password. Lock the window or stop "hufu-ssh daemon"
        first: a running agent keeps the old password and would undo the change
        on its next save. The window's 设置 › 安全 does it without locking.

  hufu-ssh config show [--vault PATH]
        Print the decrypted catalogue as JSON, with literal secrets masked.
  hufu-ssh config edit [--vault PATH] [--editor CMD]
        Edit the catalogue in $EDITOR; it is re-sealed when you save and quit.
  hufu-ssh config import <file|-> [--vault PATH]
        Replace the catalogue with a JSON file (stdin when the file is -).

  hufu-ssh connect <pair-url> [--name NAME] [--data-dir DIR]
        Redeem a pairing URL on this device: check the server's pin, send the
        one-time secret, and on success write device.key and servers.json
        (both 0600) under the data directory.

  hufu-ssh server pair --device NAME --kind desktop|cli|mcp|ai|agent
                       --caps a,b --addr HOST:PORT [--data-dir DIR]
        (on the server machine) Issue a one-time pairing invitation: prints
        one JSON object with the pairing URL, the server pin and the expiry.
  hufu-ssh server device list | revoke <id> [--data-dir DIR]
        (on the server machine) Show the pairing ledger (server.json) or
        revoke one device; a revoked device is refused at its next handshake.
  hufu-ssh server backup --out FILE [--data-dir DIR] [--no-ai-sessions]
                        [--no-facts] [--monitor-days N]
        Archive one server data directory (server.json, the vault as ciphertext
        — no master passphrase is needed —, audit.log and its archives,
        policies/, runbooks/, ops-status.json, scheduler/, ai-sessions/, facts/, monitor/
        and MANIFEST.json with every sha256). server-state.json is never carried.
        --no-ai-sessions and --no-facts leave those directories out;
        --monitor-days N keeps monitor files dated within N days (default 30,
        0 = all).
  hufu-ssh server restore FILE --data-dir DIR [--force]
        Unpack a backup into a data directory. Refuses a directory a server is
        using (the endpoint lock inside it, or a server answering on the endpoint
        when the target already holds a vault or server.json — stop the server
        first, or pass --force and read the warning) and a non-empty target
        without --force; checks every file against
        MANIFEST.json before writing; rebuilds 0700 directories and 0600 files;
        never restores server-state.json; never starts a server (the vault is
        unlocked by the next serve). Prints one JSON object with the counts and
        a note that ai-sessions transcripts and monitor/ raw output are inside.

  hufu-ssh hosts [--endpoint ADDR]
        List configured aliases (no credentials).

  hufu-ssh ping <host> [--timeout SECONDS]
        Verify connectivity, authentication and host key.

  hufu-ssh monitor <host> [--endpoint ADDR]
        Print the host's health snapshot as JSON (CPU, load, memory, disk,
        network, TCP, processes; the same payload as the ssh_health tool).
  hufu-ssh cluster ls [--endpoint ADDR]
  hufu-ssh cluster show <name> [--endpoint ADDR]
  hufu-ssh cluster monitor <name> [--concurrency N] [--timeout S] [--endpoint ADDR]
  hufu-ssh cluster diff <name> [--concurrency N] [--timeout S] [--endpoint ADDR]
        Clusters are named sets of hosts kept in the vault's catalogue (explicit
        members plus a selector on tags / group / keyword). ls prints every
        cluster with its resolved members, show prints one cluster in full, and
        monitor reads one health snapshot per member concurrently
        (--concurrency, default 5, at most 32; --timeout seconds per host,
        default 20) and prints the cluster monitor matrix as JSON. diff
        collects the facts of every member the same way (--concurrency default
        5, at most 32; --timeout seconds per host, default 60) and prints the
        cross-host comparison as JSON: os.id, os.version_id, os.kernel,
        os.arch and sshd.version, the value of each host and whether they
        agree (ok is false when a member could not report).
  hufu-ssh cluster run <cluster> (--cmd "<command>" | --runbook <id|file>) [--dry-run]
                          [--concurrency N] [--fail-fast] [--batch-size N] [--pause S]
                          [--timeout S] [--report-dir DIR] [--endpoint ADDR]
        Run one task on every member of a cluster: a shell command or a runbook
        (one run per host, through the same OpExec path, approval gate and
        audit trail as a hand-run command). Prints the batch matrix as JSON.
  hufu-ssh container ps <host> [--all] [--backend docker|podman] [--endpoint ADDR]
  hufu-ssh container logs <host> <name> [--tail 200] [--backend docker|podman]
                          [--endpoint ADDR]
  hufu-ssh container images <host> [--backend docker|podman] [--endpoint ADDR]
  hufu-ssh container start|stop|restart|rm <host> <name> [--backend docker|podman]
                          [--confirm] [--dry-run] [--endpoint ADDR]
  hufu-ssh container k8s get <host> <resource> [--namespace NS] [--name N]
                          [--kubeconfig PATH] [--endpoint ADDR]
  hufu-ssh container k8s logs <host> <pod> [--namespace NS] [--container C]
                          [--tail 200] [--kubeconfig PATH] [--endpoint ADDR]
  hufu-ssh container k8s describe <host> <resource> <name> [--namespace NS]
                          [--kubeconfig PATH] [--endpoint ADDR]
  hufu-ssh container k8s scale <host> <resource> <name> --replicas N
                          [--namespace NS] [--kubeconfig PATH] [--confirm] [--dry-run] [--endpoint ADDR]
  hufu-ssh container k8s rollout restart <host> <resource> <name>
                          [--namespace NS] [--kubeconfig PATH] [--confirm] [--dry-run] [--endpoint ADDR]
  hufu-ssh container k8s delete <host> <resource> <name> [--namespace NS]
                          [--kubeconfig PATH] [--confirm] [--dry-run] [--endpoint ADDR]
        Container and cluster view (issue #12). The container reads (ps, logs,
        images) are read-only; start/stop/restart/rm are plan-first: without
        --confirm they print the plan and run only a read-only guard (does the
        container exist, what state); --confirm sends the real command with
        RequireApproval, so a human approves it and a denied approval exits 5.
        rm never carries -f. The k8s subcommands: get/logs/describe are
        read-only kubectl; scale/rollout restart/delete are plan-first with the
        same --confirm/RequireApproval rule. The resource allowlists keep
        secrets and configmaps out (namespaces and nodes are not deletable);
        --kubeconfig is a path only (hufu-ssh never reads, stores or uploads
        its content). Every command is an ordinary exec on the host (docker or
        podman, probed once when --backend is omitted), so policy, approval and
        the audit trail still apply; the raw remote output arrives in the JSON
        reply's stdout.

  hufu-ssh container compose ls <host> [--dir D] [--backend docker|podman] [--endpoint ADDR]
  hufu-ssh container compose ps <host> <project> [--dir D] [--backend ...]
  hufu-ssh container compose logs <host> <project> [--tail 200] [--dir D] [--backend ...]
  hufu-ssh container compose up|down|restart <host> <project> [--dir D]
                          [--confirm] [--dry-run] [--backend docker|podman] [--endpoint ADDR]
        docker-compose support: list the projects (docker compose ls, falling
        back to docker-compose ls), then ps/logs (read-only) or up/down/restart
        (plan-first: without --confirm only a compose ls guard and the plan;
        --confirm sends the verb with RequireApproval; down never passes -v).
        up needs --dir (the directory holding the compose file).

  hufu-ssh facts <host> [--refresh|--last] [--endpoint ADDR]
        Collect one snapshot of operational facts (OS, sshd version and
        effective configuration, package version, reboot state, accounts,
        authorized keys, audit services, listening sockets, firewall) and
        cache it under ~/.hufu-ssh/facts/<host>.json. The collection is an
        ordinary exec, so policy, approval and audit still apply. --last
        prints the cached snapshot without contacting the host.

  hufu-ssh check <host> --pack NAME [--facts FILE] [--endpoint ADDR]
  hufu-ssh check <host> --profile NAME [--facts FILE] [--endpoint ADDR]
        Evaluate a policy pack against the host's facts and print one JSON
        object with findings[] (PASS/FAIL/WARN/SKIP per check) and the counts.
        A pack or a profile is found in ./.hufu/policies, then
        ~/.hufu-ssh/policies, then the packs built into the binary, so adding a
        check is a file, not a rebuild. --facts FILE evaluates a saved snapshot
        offline and never dials the host. A failing finding is a result, not a
        process error: the exit code is 0 once the check ran.

  hufu-ssh safe list
  hufu-ssh safe <name> --host H --args '{...}' [--confirm] [--dry-run] [--endpoint ADDR]
        Plan (and, with --confirm, execute) one ssh_safe_* action. Without
        --confirm the dry-run prints the plan and runs only the read-only guard
        on the host; --confirm sends the real script with RequireApproval, so a
        human still approves it and a policy block or a denied approval exits 5.

  hufu-ssh run <host> <file|id> [--dry-run] [--report DIR] [--endpoint ADDR]
  hufu-ssh run list
        Run a multi-step runbook (steps of kind safe, check or facts). Every
        step is an ordinary exec, so policy, approval and audit still apply
        one step at a time; the session id is the run id. A runbook is found
        by path, in ./.hufu/runbooks, ~/.hufu-ssh/runbooks or the built-in
        runbooks. --dry-run prints each step's plan and runs only the
        read-only guards. On a failure with on_failure=rollback, the executed
        steps are undone in LIFO order only when their runtime backup path was
        echoed; the rest is reported as manual and is not executed.

  hufu-ssh monitor history <host> [--since 6h] [--until 1h] [--step 1m]
                             [--range 1h|24h|7d|all] [--purge] [--endpoint ADDR]
        Read the monitoring history saved under ~/.hufu-ssh/monitor (off
        unless monitor.save is on, HUFU_MONITOR_SAVE=1 or it was started from
        the window). With no saved history the answer is ok with
        coverage.state="not_running" and no series. --purge deletes the host's
        saved history: it is its own operation (monitor_purge) and goes
        through the approval gate and the audit trail, unlike the read-only
        history query. The panel's clear button does the same.

  hufu-ssh exec <host> [--workdir DIR] [--timeout SECONDS] [--max-bytes N]
                          [--tail] [--sudo] [--pty] [--endpoint ADDR]
                          -- <command...>
  hufu-ssh exec --hosts a,b,c [--concurrency N] [--fail-fast] [--output FILE]
                          [flags as above] -- <command...>
  hufu-ssh exec --tag env=prod [--group NAME] [--keyword TEXT] ... -- <command...>
        Run a command. Output is JSON; nothing is ever written to a TTY.
        --sudo runs it through the host's configured sudo/su policy; the
        credential never leaves the agent. --pty forces a terminal (su, or
        sudo with requiretty) and merges stderr into stdout.
        With --hosts/--tag/--group the command runs on every selected host
        (default 5 at a time) and a per-host result matrix is printed; the
        target list is announced on stderr before anything runs. In batch mode
        the targets come from the flags only, so the command must follow
        "--": a host positional there is a usage error.
        --fail-fast stops scheduling new hosts after the first failure;
        --output also writes the matrix to a file.

  hufu-ssh upload <host> <local> <remote> [--mkdir] [--mode 0644] [--verify]
  hufu-ssh download <host> <remote> <local> [--mode 0644] [--verify]
        Transfer a single file over SFTP. A failed transfer is retried
        automatically and continues from the destination bytes only when they
        are a verified sha256 prefix of the source; anything else restarts the
        copy, so a resumed file is never spliced together from two contents.

  hufu-ssh serve [--vault PATH] [--endpoint ADDR] [--idle-lock 30m] [--no-idle-lock]
                 [--listen HOST:PORT] [--web] [--web-addr ADDR] [--allow-remote]
        The server form: hold the vault and serve clients in the foreground, on
        a server or a jump host. --listen HOST:PORT adds the TLS listener for
        paired devices; --web adds the browser entry (the embedded front end
        and the WebSocket /mux bridge, --web-addr defaults to 127.0.0.1:7444).
        Anything but a loopback address on either takes --allow-remote.

  hufu-ssh server web-token --device NAME --kind desktop|cli|agent|ai|mcp --caps a,b
                 [--data-dir DIR] [--vault PATH] [--json]
        Issue (or rotate) the bearer token a browser device holds: adds the
        device to the ledger and stores only its SHA-256; the token is printed
        once. Revoke it with "server device revoke <id>".

  hufu-ssh server embedded [--vault PATH] [--endpoint ADDR] [--idle-lock 30m] [--no-unlock]
        The single-machine form: the local server a desktop client starts for
        itself when nothing is listening. Same program as "agent --auto"; never
        listens on the network; diagnostics go to ~/.hufu-ssh/agent.log.
        --no-unlock starts it locked, waiting for a local client's unlock
        (create:true seals the first vault).

  hufu-ssh daemon [--vault PATH] [--endpoint ADDR] [--idle-lock 30m]
        Alias of "hufu-ssh serve": run the server in the foreground yourself,
        for servers and debugging. Normally the CLI/MCP start it on demand.

  hufu-ssh doctor [--vault PATH] [--endpoint ADDR] [--json] [--strict]
        Print version, vault/config paths, endpoint, audit log, log target and
        whether a daemon is answering. Alias: diag. Never unlocks the vault.
        --strict exits 1 when a health check fails (the default always exits 0).

  hufu-ssh replay <recording.cast>
        Play a recorded shell session with asciinema (it must be installed).

  hufu-ssh rollback
        Restore the executable kept as .old when the last update failed to
        start. No effect (and an error) when no backup exists.

  hufu-ssh agent --auto
        Alias of "hufu-ssh server embedded": the on-demand agent the CLI/MCP
        start. It asks for the master password (window, terminal, or askpass)
        and exits when idle.

  hufu-ssh audit query [--since S] [--until S] [--host H] [--actor A]
                     [--source S] [--op O] [--tool T] [--session S]
                     [--result ok|failed|denied] [--device D]
                     [--format json|jsonl|csv] [--limit N] [--cursor C]
                     [--audit-log PATH] [--out FILE]
        Read the local audit trail (audit.log and its rotated archives): nothing
        is dialled and the vault is never opened. Prints one JSON object
        {ok, action, audit:{format, entries[] or csv, next_cursor, truncated}};
        an empty match answers entries:[] and exits 0, a usage error (an
        unreadable bound, an unknown result or format, a cursor this trail did
        not issue) exits 1. --format csv answers the nineteen export columns
        as text in the audit.csv field. --out FILE also writes the page as text
        (CSV or JSONL) to FILE.

Exit codes: 0 ok, 1 usage, 2 unlock/connect/auth (including a locked vault),
            3 remote command failed, 4 transfer failed, 5 blocked by policy,
            6 daemon unavailable, 124 timeout.

Every reply is one JSON object on stdout. Diagnostics go to stderr.
`)
}

// emit prints the response and converts it to a process exit code.
func emit(resp proto.Response) int {
	if err := client.Print(os.Stdout, resp); err != nil {
		fmt.Fprintf(os.Stderr, "hufu-ssh: write response: %v\n", err)
		return proto.ExitUsage
	}
	return resp.ExitCodeFor()
}

func failResp(op, code, msg string) int {
	return emit(proto.Response{
		OK:     false,
		Action: op,
		Error:  &proto.Error{Code: code, Message: msg},
	})
}

func endpointFor(f *flags) (ipc.Endpoint, error) {
	if v := f.str("endpoint", ""); v != "" {
		return ipc.FromAddr(v), nil
	}
	return ipc.Default()
}

var endpointSpec = map[string]bool{"endpoint": true}

// ensureAgent starts the agent when nothing is listening. It never unlocks:
// the agent asks the human, and this process stays credential free.
func ensureAgent(ctx context.Context, ep ipc.Endpoint) error {
	// Autostart is a local-IPC contract: the agent it starts is this process's
	// own binary, unlocked by the human at this terminal. A tls:// endpoint is
	// a server that runs somewhere else (or was started explicitly here) —
	// hufu-ssh never starts it, it just dials and reports what happened.
	if ep.Network == ipc.NetworkTLS {
		return nil
	}
	vp, err := agent.DefaultVaultPath("")
	if err != nil {
		return err
	}
	return onagent.Ensure(ctx, onagent.Options{
		VaultPath: vp,
		Endpoint:  ep,
		Logger:    log.New(os.Stderr, "hufu-ssh: ", log.LstdFlags),
	})
}

// callAgent is the one path from a CLI command to the agent: make sure one is
// listening, then send the request.
//
// The probe Ensure does and the dial the request does are two separate steps,
// and an agent can disappear between them: the desktop window takes the
// endpoint over (the old agent stops before the window binds the same name),
// the idle lock fires, or the agent exits. Reporting "daemon is not running"
// there is wrong: the endpoint comes back on its own a moment later, or a
// fresh Ensure names the real reason (vault locked, no prompt channel, ...).
// Both waits below are bounded, and only a request that was never sent is
// retried: a request whose answer was lost may already have run.
func callAgent(ctx context.Context, ep ipc.Endpoint, req proto.Request) proto.Response {
	// A network endpoint gets one attempt: there is nothing local to start and
	// no handover to wait out (that dance belongs to the local IPC endpoint).
	if ep.Network == ipc.NetworkTLS {
		resp, err := callOnce(ctx, ep, req)
		if err != nil {
			return daemonUnreachable(ep, req, err)
		}
		return resp
	}
	if err := ensureAgent(ctx, ep); err != nil {
		return unlockRequired(req, err)
	}
	resp, err := callOnce(ctx, ep, req)
	if err == nil {
		return resp
	}
	// Only a dial that reached nobody is retried: no byte was sent, so the
	// request cannot have run. A send or read that broke off may already have
	// been executed by the agent, and exec and container ops are not
	// idempotent, so that answer is reported instead of resent.
	if !errors.Is(err, ipc.ErrNoDaemon) {
		return daemonUnreachable(ep, req, err)
	}
	// Wait the handover out without starting anything: a second agent started
	// now would open a second unlock prompt and lose the bind.
	if waitEndpoint(ctx, ep, takeoverWait) {
		if again, err := callOnce(ctx, ep, req); err == nil {
			return again
		} else if !errors.Is(err, ipc.ErrNoDaemon) {
			return daemonUnreachable(ep, req, err)
		}
	}
	// Still nothing listening: treat this as a fresh call. Starting an agent
	// here either serves the request or returns the real reason it cannot.
	if err := ensureAgent(ctx, ep); err != nil {
		return unlockRequired(req, err)
	}
	resp, err = callOnce(ctx, ep, req)
	if err != nil {
		return daemonUnreachable(ep, req, err)
	}
	return resp
}

// takeoverWait bounds how long callAgent waits for an endpoint that answered
// the probe and then vanished. A handover (see daemon's OpLock) leaves the
// pipe absent for a few milliseconds; a restarted agent is slower but close.
const takeoverWait = time.Second

// callOnce is client.Call with the transport error kept separate, so the
// caller can tell a dial that reached nobody (ipc.ErrNoDaemon) from a send or
// read that broke off after the request may already have run.
func callOnce(ctx context.Context, ep ipc.Endpoint, req proto.Request) (proto.Response, error) {
	if req.Source == "" {
		req.Source = proto.SourceCLI
	}
	resp, err := ipc.RoundTrip(ctx, ep, req)
	if err != nil {
		return proto.Response{}, err
	}
	if resp.Action == "" {
		resp.Action = req.Op
	}
	if resp.Host == "" {
		resp.Host = req.Host
	}
	return resp, nil
}

// daemonUnreachable is client.Call's reply for a request that got no answer.
func daemonUnreachable(ep ipc.Endpoint, req proto.Request, err error) proto.Response {
	// A server that answered and refused us (pin mismatch, revoked device, a
	// hello refusal) is an auth failure — exit 2 — not "the daemon is down".
	// A server that refused our protocol version is unsupported (exit 1), not
	// daemon_unavailable (exit 6).
	code := proto.ErrDaemonDown
	switch {
	case errors.Is(err, ipc.ErrAuthFailed):
		code = proto.ErrAuth
	case errors.Is(err, ipc.ErrVersionMismatch):
		code = proto.ErrUnsupported
	}
	return proto.Response{
		OK:     false,
		Action: req.Op,
		Host:   req.Host,
		Error: &proto.Error{
			Code:    code,
			Message: fmt.Sprintf("%v (endpoint %s)", err, ep),
			Host:    req.Host,
		},
	}
}

// unlockRequired is the reply for a request that could reach no agent and
// could start none: the human has to unlock the vault first.
func unlockRequired(req proto.Request, err error) proto.Response {
	return proto.Response{
		OK:     false,
		Action: req.Op,
		Host:   req.Host,
		Error: &proto.Error{
			Code:    proto.ErrUnlockRequired,
			Message: unlockMessage(err),
			Host:    req.Host,
		},
	}
}

// waitEndpoint polls until the endpoint answers or d elapses. It starts
// nothing, so waiting out a handover cannot open a prompt.
func waitEndpoint(ctx context.Context, ep ipc.Endpoint, d time.Duration) bool {
	until := time.Now().Add(d)
	for {
		if onagent.Listening(ctx, ep) {
			return true
		}
		if ctx.Err() != nil || !time.Now().Before(until) {
			return false
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(50 * time.Millisecond):
		}
	}
}

func unlockMessage(err error) string {
	switch {
	case errors.Is(err, onagent.ErrNoAutostart):
		return "vault 已锁定，且自动启动 agent 被禁用 (HUFU_NO_AUTOSTART)：请先运行 hufu-ssh daemon"
	case errors.Is(err, onagent.ErrTimeout):
		return "等待解锁超时：没有 agent 在运行，用户也没有完成主密码输入。请运行 hufu-ssh daemon，或设置 HUFU_MASTER_PASSWORD / HUFU_ASKPASS"
	}
	return fmt.Sprintf("vault 已锁定，且无法拉起解锁窗口：%v。请运行 hufu-ssh daemon，或设置 HUFU_MASTER_PASSWORD / HUFU_ASKPASS", err)
}

// cmdGUI opens the desktop window. It never attaches to a console: launching
// from Explorer must not flash one.
func cmdGUI(args []string) int {
	spec := map[string]bool{"vault": true, "endpoint": true, "version": true}
	f, err := parseFlags(args, spec)
	if err != nil {
		fmt.Fprintf(os.Stderr, "hufu-ssh: %v\n", err)
		return 1
	}
	if len(f.pos) > 0 {
		fmt.Fprintf(os.Stderr, "hufu-ssh: unexpected argument %q\n", f.pos[0])
		return 1
	}
	vp, err := agent.DefaultVaultPath(f.str("vault", ""))
	if err != nil {
		fmt.Fprintf(os.Stderr, "hufu-ssh: %v\n", err)
		return 1
	}
	var ep ipc.Endpoint
	if v := f.str("endpoint", ""); v != "" {
		ep = ipc.FromAddr(v)
	}
	// The terminal library is embedded in self-contained builds (make build /
	// make dist); extracting it here keeps the first session instant instead of
	// downloading at that moment.
	if err := vtlib.Ensure(); err != nil {
		log.Printf("terminal library: %v", err)
	}
	// The window has no console: point the runtime's crash output at crash.log
	// as well, so even a fatal error leaves a stack behind.
	gui.EnableFatalCrashOutput()
	if err := gui.Run(gui.Options{
		VaultPath: vp,
		Endpoint:  ep,
		Version:   f.str("version", version.Value),
	}); err != nil {
		fmt.Fprintf(os.Stderr, "hufu-ssh: %v\n", err)
		return 1
	}
	return 0
}

// cmdAgent is the on-demand agent. It is started by ensureAgent, not by hand.
func cmdAgent(args []string) int {
	spec := map[string]bool{
		"auto": false, "vault": true, "endpoint": true,
		"audit-log": true, "idle-lock": true, "no-idle-lock": false,
	}
	f, err := parseFlags(args, spec)
	if err != nil {
		fmt.Fprintf(os.Stderr, "hufu-ssh: %v\n", err)
		return 1
	}
	if !f.bool("auto") {
		fmt.Fprintln(os.Stderr, "hufu-ssh: the agent starts on demand; use \"hufu-ssh serve\" for a foreground server")
		return proto.ExitUsage
	}
	return runAutoAgent(f, log.New(os.Stderr, "hufu-ssh agent: ", log.LstdFlags))
}

// runAutoAgent is the on-demand (embedded) agent: it unlocks through the
// prompt window, the terminal or an askpass helper, serves requests and exits
// when idle. It is shared by "agent --auto" (the name an older client still
// spawns) and "server embedded".
func runAutoAgent(f *flags, lg *log.Logger) int {
	vp, err := agent.DefaultVaultPath(f.str("vault", ""))
	if err != nil {
		fmt.Fprintf(os.Stderr, "hufu-ssh: %v\n", err)
		return 1
	}
	ep, err := endpointFor(f)
	if err != nil {
		fmt.Fprintf(os.Stderr, "hufu-ssh: %v\n", err)
		return 1
	}
	var idle time.Duration
	if v := f.str("idle-lock", ""); v != "" {
		d, perr := time.ParseDuration(v)
		if perr != nil {
			fmt.Fprintf(os.Stderr, "hufu-ssh: --idle-lock: %v\n", perr)
			return 1
		}
		idle = d
	}
	err = gui.RunAuto(gui.AutoOptions{
		VaultPath:       vp,
		Endpoint:        ep,
		AuditPath:       f.str("audit-log", ""),
		IdleLock:        idle,
		DisableIdleLock: f.bool("no-idle-lock"),
		Logger:          lg,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "hufu-ssh agent: %v\n", err)
		return 1
	}
	return 0
}

func cmdHosts(args []string) int {
	f, err := parseFlags(args, endpointSpec)
	if err != nil {
		return failResp(proto.OpHosts, proto.ErrUsage, err.Error())
	}
	ep, err := endpointFor(f)
	if err != nil {
		return failResp(proto.OpHosts, proto.ErrConfig, err.Error())
	}
	return emit(callAgent(context.Background(), ep, proto.Request{Op: proto.OpHosts}))
}

func cmdPing(args []string) int {
	spec := map[string]bool{"endpoint": true, "timeout": true}
	f, err := parseFlags(args, spec)
	if err != nil {
		return failResp(proto.OpPing, proto.ErrUsage, err.Error())
	}
	if len(f.pos) != 1 {
		return failResp(proto.OpPing, proto.ErrUsage, "usage: hufu-ssh ping <host>")
	}
	ep, err := endpointFor(f)
	if err != nil {
		return failResp(proto.OpPing, proto.ErrConfig, err.Error())
	}
	req := proto.Request{Op: proto.OpPing, Host: f.pos[0], Timeout: f.int("timeout", 0)}
	return emit(callAgent(context.Background(), ep, req))
}

func cmdExec(args []string) int {
	spec := map[string]bool{
		"endpoint": true, "timeout": true, "max-bytes": true,
		"workdir": true, "tail": false, "sudo": false, "pty": false,
		"hosts": true, "tag": true, "group": true, "keyword": true,
		"concurrency": true, "fail-fast": false, "output": true,
	}
	if batchSelected(args) {
		return cmdExecBatchArgs(args, spec)
	}
	f, err := parseFlags(args, spec)
	if err != nil {
		return failResp(proto.OpExec, proto.ErrUsage, err.Error())
	}
	// --hosts/--tag/... are batch-only. Accepting them on a single-host line
	// and then ignoring the value would silently drop, say, --output.
	if name := batchOnlyExecFlag(f); name != "" {
		return failResp(proto.OpExec, proto.ErrUsage,
			fmt.Sprintf("--%s is only valid with a batch selection (--hosts or --tag)", name))
	}
	if len(f.pos) < 2 {
		return failResp(proto.OpExec, proto.ErrUsage,
			"usage: hufu-ssh exec <host> [flags] -- <command...>")
	}
	ep, err := endpointFor(f)
	if err != nil {
		return failResp(proto.OpExec, proto.ErrConfig, err.Error())
	}
	req := proto.Request{
		Op:       proto.OpExec,
		Host:     f.pos[0],
		Command:  []string{shellJoin(f.pos[1:])},
		Workdir:  f.str("workdir", ""),
		Timeout:  f.int("timeout", 0),
		MaxBytes: f.int64("max-bytes", 0),
		Tail:     f.bool("tail"),
		Elevate:  f.bool("sudo"),
		PTY:      f.bool("pty"),
	}
	return emit(callAgent(context.Background(), ep, req))
}

// batchOnlyExecFlags are parsed by cmdExec so a batch line works, but mean
// nothing for a single host.
var batchOnlyExecFlags = []string{
	"hosts", "tag", "group", "keyword", "concurrency", "fail-fast", "output",
}

// batchOnlyExecFlag names the first batch-only flag present on a single-host
// command line, if any.
func batchOnlyExecFlag(f *flags) string {
	for _, name := range batchOnlyExecFlags {
		if f.seen[name] {
			return name
		}
	}
	return ""
}

// batchSelected reports whether argv selects a batch. Only flags before the
// "--" separator count: everything after it is the command, even when it
// happens to look like a flag.
func batchSelected(args []string) bool {
	for _, a := range args {
		if a == "--" {
			return false
		}
		if !isFlag(a) {
			continue
		}
		name := strings.TrimLeft(a, "-")
		if eq := strings.IndexByte(name, '='); eq >= 0 {
			name = name[:eq]
		}
		switch name {
		case "hosts", "tag", "group", "keyword":
			return true
		}
	}
	return false
}

// splitFlagsAndCommand cuts argv at the first "--".
func splitFlagsAndCommand(args []string) (head, command []string, ok bool) {
	for i, a := range args {
		if a == "--" {
			return args[:i], args[i+1:], true
		}
	}
	return args, nil, false
}

// cmdExecBatchArgs parses a batch command line strictly. The target set comes
// from the flags only and the command must follow "--": parsing
// `exec web1 --tag env=prod -- uptime` as a batch would quietly rewrite the
// command to "web1 uptime" and run it on hosts the caller only meant to filter,
// which is how a destructive command ends up somewhere nobody aimed it.
// shellJoin re-quotes the argv after "--" into one shell command line, so the
// daemon receives what the user actually wrote. The wire protocol carries a
// []string but the remote side runs one shell string; joining with plain
// spaces turned `exec h -- sh -c "echo A; echo B"` into `sh -c echo A; echo B`,
// which silently dropped the quoted segment (and with it the first half of any
// multi-statement command, every pipe and every shell variable). The daemon's
// side of the same contract is strings.Join(req.Command, " "), so a single
// pre-quoted element is what keeps the two halves honest.
func shellJoin(argv []string) string {
	parts := make([]string, len(argv))
	for i, a := range argv {
		parts[i] = shellQuoteArg(a)
	}
	return strings.Join(parts, " ")
}

// shellQuoteArg quotes only when needed: a plain word stays bare, anything the
// shell would interpret goes into single quotes with the usual '\” escape.
func shellQuoteArg(s string) string {
	if s == "" {
		return "''"
	}
	for _, r := range s {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			continue
		}
		switch r {
		case '.', '/', '_', '-', ':', '@', '^', '+', ',':
			continue
		}
		return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
	}
	return s
}

func cmdExecBatchArgs(args []string, spec map[string]bool) int {
	head, command, hasSep := splitFlagsAndCommand(args)
	f, err := parseFlags(head, spec)
	if err != nil {
		return failResp(proto.OpExec, proto.ErrUsage, err.Error())
	}
	if len(f.pos) > 0 {
		return failResp(proto.OpExec, proto.ErrUsage,
			"usage: hufu-ssh exec [--hosts a,b] [--tag env=prod] [--group NAME] -- <command...>: "+
				"a host positional cannot be combined with a batch selection ("+
				strings.Join(f.pos, " ")+" would run as part of the command)")
	}
	if !hasSep || len(command) == 0 {
		return failResp(proto.OpExec, proto.ErrUsage,
			"usage: hufu-ssh exec [--hosts a,b] [--tag env=prod] [--group NAME] -- <command...>")
	}
	return cmdExecBatch(f, command)
}

// batchSpecFromFlags is the pure part of `exec --hosts/--tag`: the CLI parses
// the selection the same way the window does, so tests can pin it down.
func batchSpecFromFlags(f *flags) daemon.BatchTargetSpec {
	return daemon.BatchTargetSpec{
		Hosts:   splitList(f.str("hosts", "")),
		Tags:    config.ParseTags(f.str("tag", "")),
		Group:   f.str("group", ""),
		Keyword: f.str("keyword", ""),
	}
}

func batchOptionsFromFlags(f *flags) daemon.BatchOptions {
	return daemon.BatchOptions{
		Concurrency: f.int("concurrency", daemon.DefaultBatchConcurrency),
		FailFast:    f.bool("fail-fast"),
	}
}

func splitList(v string) []string {
	var out []string
	for _, s := range strings.Split(v, ",") {
		s = strings.TrimSpace(s)
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}

// cmdExecBatch runs one command across the selected hosts. Everything a human
// needs before the first byte moves — the target list — goes to stderr; stdout
// stays a single JSON report so an agent can parse it.
func cmdExecBatch(f *flags, command []string) int {
	if len(command) == 0 {
		return failResp(proto.OpExec, proto.ErrUsage,
			"usage: hufu-ssh exec --hosts a,b -- <command...>")
	}
	ep, err := endpointFor(f)
	if err != nil {
		return failResp(proto.OpExec, proto.ErrConfig, err.Error())
	}
	ctx := context.Background()

	hostsResp := callAgent(ctx, ep, proto.Request{Op: proto.OpHosts})
	if hostsResp.Error != nil {
		hostsResp.Action = proto.OpExec
		return emit(hostsResp)
	}
	spec := batchSpecFromFlags(f)
	targets := daemon.SelectTargets(hostsResp.Hosts, spec)
	if len(targets) == 0 {
		return failResp(proto.OpExec, proto.ErrUsage,
			"no target hosts match the selection (check --hosts, --tag or --group)")
	}
	fmt.Fprintf(os.Stderr, "hufu-ssh: batch targets (%d): %s\n", len(targets), strings.Join(targets, ", "))

	call := func(ctx context.Context, host string) proto.Response {
		return callAgent(ctx, ep, proto.Request{
			Op:       proto.OpExec,
			Host:     host,
			Command:  []string{shellJoin(command)},
			Workdir:  f.str("workdir", ""),
			Timeout:  f.int("timeout", 0),
			MaxBytes: f.int64("max-bytes", 0),
			Tail:     f.bool("tail"),
			Elevate:  f.bool("sudo"),
			PTY:      f.bool("pty"),
		})
	}
	report, runErr := daemon.RunExec(ctx, targets, batchOptionsFromFlags(f), call)
	report.Command = strings.Join(command, " ")
	if runErr != nil {
		return failResp(proto.OpExec, proto.ErrUsage, runErr.Error())
	}
	exportFailed := false
	if out := strings.TrimSpace(f.str("output", "")); out != "" {
		if err := daemon.WriteBatchReport(out, report); err != nil {
			fmt.Fprintf(os.Stderr, "hufu-ssh: %v\n", err)
			exportFailed = true
		}
	}
	fmt.Fprintf(os.Stderr, "hufu-ssh: %s\n", report.SummaryLine())
	enc := json.NewEncoder(os.Stdout)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(report); err != nil {
		fmt.Fprintf(os.Stderr, "hufu-ssh: write response: %v\n", err)
		return proto.ExitUsage
	}
	// A requested export that did not happen is a failure the caller asked
	// for; the matrix on stdout stays parseable but the exit code must say so.
	if exportFailed {
		return proto.ExitUsage
	}
	if !report.OK {
		return proto.ExitRemote
	}
	return proto.ExitOK
}

func cmdUpload(args []string) int {
	spec := map[string]bool{
		"endpoint": true, "mkdir": false, "mode": true, "verify": false,
	}
	f, err := parseFlags(args, spec)
	if err != nil {
		return failResp(proto.OpUpload, proto.ErrUsage, err.Error())
	}
	if len(f.pos) != 3 {
		return failResp(proto.OpUpload, proto.ErrUsage,
			"usage: hufu-ssh upload <host> <local> <remote> [--mkdir] [--mode 0644] [--verify]")
	}
	ep, err := endpointFor(f)
	if err != nil {
		return failResp(proto.OpUpload, proto.ErrConfig, err.Error())
	}
	req := proto.Request{
		Op:     proto.OpUpload,
		Host:   f.pos[0],
		Local:  f.pos[1],
		Remote: f.pos[2],
		Mkdir:  f.bool("mkdir"),
		Mode:   f.str("mode", ""),
		Verify: f.bool("verify"),
	}
	return emit(callAgent(context.Background(), ep, req))
}

func cmdDownload(args []string) int {
	spec := map[string]bool{
		"endpoint": true, "mode": true, "verify": false,
	}
	f, err := parseFlags(args, spec)
	if err != nil {
		return failResp(proto.OpDownload, proto.ErrUsage, err.Error())
	}
	if len(f.pos) != 3 {
		return failResp(proto.OpDownload, proto.ErrUsage,
			"usage: hufu-ssh download <host> <remote> <local> [--mode 0644] [--verify]")
	}
	ep, err := endpointFor(f)
	if err != nil {
		return failResp(proto.OpDownload, proto.ErrConfig, err.Error())
	}
	req := proto.Request{
		Op:     proto.OpDownload,
		Host:   f.pos[0],
		Local:  f.pos[2],
		Remote: f.pos[1],
		Mode:   f.str("mode", ""),
		Verify: f.bool("verify"),
	}
	return emit(callAgent(context.Background(), ep, req))
}
