package daemon

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/nonex-code/hufu-ssh/internal/config"
	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/shellast"
)

// elevation describes one prepared privileged invocation.
type elevation struct {
	mode    string // "" when not elevated, else "sudo" / "su"
	command string // full command string handed to the remote shell
	stdin   string // data written to the session's stdin (the sudo/su password)
	pty     bool   // a terminal is required (su, sudo with requiretty)
}

func (s *Server) handleExec(ctx context.Context, req proto.Request) proto.Response {
	h, err := s.hostFor(req.Host)
	if err != nil {
		return fail(proto.ErrUnknownHost, err.Error(), req.Host)
	}
	raw := joinCommand(req.Command)
	if raw == "" {
		return fail(proto.ErrUsage, "empty command", req.Host)
	}

	// Shell AST policy (global).
	policyReview := false
	cfg := s.config()
	if cfg.Defaults.Policy != nil {
		sp := shellast.Policy{
			Block:  make([]shellast.Rule, len(cfg.Defaults.Policy.Block)),
			Review: make([]shellast.Rule, len(cfg.Defaults.Policy.Review)),
		}
		for i, r := range cfg.Defaults.Policy.Block {
			sp.Block[i] = shellast.Rule{Cmd: r.Cmd, Arg: r.Arg, Path: r.Path}
		}
		for i, r := range cfg.Defaults.Policy.Review {
			sp.Review[i] = shellast.Rule{Cmd: r.Cmd, Arg: r.Arg, Path: r.Path}
		}
		verdict, blocks, _ := shellast.Decide(raw, &sp)
		switch verdict {
		case shellast.VerdictBlock:
			detail := ""
			for _, b := range blocks {
				if detail != "" {
					detail += "; "
				}
				detail += b.Raw
			}
			return fail(proto.ErrBlocked, "policy blocks: "+detail, req.Host)
		case shellast.VerdictReview:
			policyReview = true
		}
	}

	workdir := req.Workdir
	if workdir == "" {
		workdir = h.Workdir
	}

	wantElevation := req.Elevate || (h.Elevate != nil && h.Elevate.Always)
	var elev *elevation
	if wantElevation {
		elev, err = s.elevation(h, raw, workdir, req.PTY)
		if err != nil {
			code, msg := codeOf(err)
			return fail(code, msg, req.Host)
		}
	} else {
		elev = &elevation{command: applyWorkdir(raw, workdir)}
	}

	approval, denied := s.gate(ctx, h, proto.Approval{
		Op:       proto.OpExec,
		Command:  raw,
		Elevated: wantElevation,
		Source:   req.SourceOrDefault(),
	}, gateForce(req, policyReview), req.SourceOrDefault())
	if denied != nil {
		return *denied
	}

	timeout := s.config().Timeout(h)
	if req.Timeout > 0 {
		timeout = time.Duration(req.Timeout) * time.Second
	}
	maxBytes := req.MaxBytes
	if maxBytes <= 0 {
		maxBytes = s.config().Defaults.MaxOutput
	}

	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	run := func(client *conn) runResult {
		res := s.runCommand(ctx, client, elev.command, elev.stdin, elev.pty, maxBytes, req.Tail)
		// Some distributions ship `Defaults requiretty`. sudo refuses to run
		// without a terminal, and the command itself never executed, so a
		// single retry with a PTY is safe.
		if !res.timedOut && !res.broken && elev.mode != "" && !elev.pty && needsTTY(res.stderr) {
			elev.pty = true
			res = s.runCommand(ctx, client, elev.command, elev.stdin, true, maxBytes, req.Tail)
		}
		return res
	}

	jumpPath, res, err := s.runWithReconnect(ctx, h, run)
	if err != nil {
		code, msg := codeOf(err)
		resp := fail(code, msg, req.Host)
		resp.JumpPath = jumpPath
		return resp
	}

	if res.timedOut {
		resp := fail(proto.ErrTimeout, fmt.Sprintf("command timed out after %s", timeout), req.Host)
		resp.ExitCode = &res.exitCode
		resp.Stdout = res.stdout
		resp.Stderr = res.stderr
		resp.Truncated = res.truncated
		resp.Elevated = elev.mode != ""
		resp.ElevateMode = elev.mode
		resp.Merged = elev.pty
		resp.Approval = approval
		resp.JumpPath = jumpPath
		return resp
	}

	if res.runErr != nil {
		return fail(proto.ErrRemote, res.runErr.Error(), req.Host)
	}

	resp := proto.Response{
		OK:          res.exitCode == 0,
		Host:        req.Host,
		ExitCode:    &res.exitCode,
		Stdout:      res.stdout,
		Stderr:      res.stderr,
		StdoutBytes: res.stdoutBytes,
		StderrBytes: res.stderrBytes,
		Truncated:   res.truncated,
		Elevated:    elev.mode != "",
		ElevateMode: elev.mode,
		Merged:      elev.pty,
		Approval:    approval,
		JumpPath:    jumpPath,
	}
	if elev.mode != "" {
		if msg := elevationFailure(res); msg != "" {
			return withOutput(fail(proto.ErrElevation, msg, req.Host), res, resp)
		}
	}
	return resp
}

// gateForce is the reason a request needs a person even while the host and AI
// approval policies stay quiet: a shell-policy review match, or a safe wrapper
// whose real run changes something on the host. An empty string means nothing
// was forced, so the configured policies decide on their own.
func gateForce(req proto.Request, policyReview bool) string {
	review := ""
	if policyReview {
		review = "command matches policy review list"
	}
	if !req.RequireApproval {
		return review
	}
	why := "this action requires confirmation"
	if req.Tool != "" {
		why = req.Tool + " changes the host and requires confirmation"
	}
	if review != "" {
		return why + "; " + review
	}
	return why
}

// gate asks a human when the host policy requires it or when the shell
// policy flagged the command for review. It returns the approval label for
// the response ("" when nothing asked) and, when the action must be refused,
// the prepared failure.
func (s *Server) gate(ctx context.Context, h *config.Host, ap proto.Approval, force string, source string) (string, *proto.Response) {
	cfg := s.config()
	var need bool
	var why string
	if source == proto.SourceAI || source == proto.SourceMCP {
		// AI and MCP traffic follow the AI policy; the human policy stays
		// exactly as configured for CLI and GUI actions.
		need, why = cfg.NeedsAIApproval(ap.Elevated)
	} else {
		need, why = cfg.NeedsApproval(h, ap.Elevated)
	}
	if force != "" && !need {
		need = true
		why = force
		ap.Reason = why
	} else if force != "" {
		why = why + "; " + force
		ap.Reason = why
	}
	if !need {
		return "", nil
	}

	wait := s.config().ApprovalWait()
	ap.ID = newID()
	ap.Host = h.Alias
	ap.Reason = why
	ap.TimeoutS = int(wait.Seconds())

	actx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()

	allow, code := s.hub.ask(actx, ap)
	if allow {
		return "approved", nil
	}

	label := "denied"
	msg := "the user denied this action"
	switch code {
	case proto.ErrApprovalUnavailable:
		label = "unavailable"
		msg = "this host requires human approval, but no front end is attached: open hufu-ssh and unlock it"
	case proto.ErrApprovalTimeout:
		label = "timeout"
		msg = fmt.Sprintf("nobody approved the action within %s", wait)
	}
	resp := fail(code, msg, h.Alias)
	resp.Approval = label
	return label, &resp
}

// elevation builds the remote command line for a privileged invocation.
//
// Nothing secret ever reaches the command line: the password travels on stdin
// (`sudo -S`), and for `su` it is written to the pty.
func (s *Server) elevation(h *config.Host, raw, workdir string, forcePTY bool) (*elevation, error) {
	e := h.Elevate
	if e == nil || e.Mode == "" || e.Mode == "none" {
		return nil, errf(proto.ErrElevDenied,
			"host %q has no elevate policy; add elevate.mode: sudo (or su) to the vault", h.Alias)
	}

	out := &elevation{mode: e.Mode}

	switch e.Mode {
	case "sudo":
		var prefix string
		if e.Nopasswd || e.Password == "" {
			prefix = "sudo -n "
		} else {
			prefix = "sudo -S -p '' "
			out.stdin = e.Password
		}
		if e.User != "" {
			prefix += "-u " + shellQuote(e.User) + " "
		}
		inner := raw
		if e.WrapShell {
			// Only needed when the command must run redirections or pipes as
			// root. It also widens the sudoers rule to `sh`, so it is opt-in.
			inner = "sh -c " + shellQuote(raw)
		}
		out.command = applyWorkdir(prefix+"-- "+inner, workdir)

	case "su":
		target := e.User
		if target == "" {
			target = "root"
		}
		if e.Password == "" {
			return nil, errf(proto.ErrElevation,
				"su requires elevate.password on host %q (env: or file: indirection recommended)", h.Alias)
		}
		// su runs its -c argument through the target's login shell, which
		// resets the cwd, so the workdir has to go inside.
		out.command = "su - " + shellQuote(target) + " -c " + shellQuote(applyWorkdir(raw, workdir))
		out.stdin = e.Password
		out.pty = true

	default:
		return nil, errf(proto.ErrConfig, "host %q: unsupported elevate.mode %q", h.Alias, e.Mode)
	}

	switch e.PTY {
	case "always":
		out.pty = true
	case "never":
		// su still needs a PTY to write the password; "never" only cancels the
		// sudo PTY, so there is nothing to clear here.
	default:
		if e.Mode == "su" {
			out.pty = true
		}
	}
	if forcePTY {
		out.pty = true
	}
	return out, nil
}

func applyWorkdir(cmd, dir string) string {
	if dir == "" {
		return cmd
	}
	return "cd -- " + shellQuote(dir) + " && " + cmd
}

// --- running -----------------------------------------------------------------

type runResult struct {
	stdout, stderr           string
	stdoutBytes, stderrBytes int64
	truncated                bool
	exitCode                 int
	// started says the remote side accepted the exec request. Retrying after
	// that point would run a non-idempotent command twice, so reconnect only
	// covers failures before Start.
	started  bool
	timedOut bool
	broken   bool
	runErr   error
}

// runCommand executes one command on an existing client. Every call uses a
// fresh session, which is what makes the PTY retry possible.
func (s *Server) runCommand(ctx context.Context, client *conn, command, stdinText string, pty bool, maxBytes int64, tail bool) runResult {
	session, err := client.NewSession()
	if err != nil {
		return runResult{runErr: err, broken: isConnError(err)}
	}
	defer session.Close()

	var out, errOut *capWriter
	out = newCapWriter(maxBytes, tail)
	session.Stdout = out

	if pty {
		if err := session.RequestPty("xterm-256color", 80, 24, ssh.TerminalModes{
			ssh.ECHO:  0, // never echo the password we are about to write
			ssh.ONLCR: 0, // keep LF, drop the CRLF translation
			ssh.OCRNL: 0,
		}); err != nil {
			return runResult{runErr: fmt.Errorf("request pty: %w", err)}
		}
	} else {
		errOut = newCapWriter(maxBytes, tail)
		session.Stderr = errOut
	}

	// Always give the remote side an stdin so commands that read it get EOF
	// instead of hanging until the timeout. With sudo -S this carries the
	// password: sudo consumes the first line, the rest is EOF.
	session.Stdin = strings.NewReader(stdinText)

	if err := session.Start(command); err != nil {
		return runResult{runErr: err, broken: isConnError(err)}
	}

	done := make(chan error, 1)
	go func() { done <- session.Wait() }()

	var waitErr error
	select {
	case waitErr = <-done:
	case <-ctx.Done():
		// The *conn is shared through the pool: closing it would kill every
		// other session on the same host+user. Closing just this session tears
		// down the one remote command.
		//
		// session.Close() only closes the channel; the remote process keeps
		// running and Wait() only returns when it exits, which for `sleep 30`
		// means the timeout budget is silently 10x. First ask the remote sshd
		// to SIGKILL the process (works where signal requests are honored,
		// e.g. openEuler/Rocky); Debian/Ubuntu sshd refuse signals on PTY-less
		// sessions, so also close the underlying channel from the client side,
		// which unblocks Wait immediately.
		_ = session.Signal(ssh.SIGKILL)
		_ = session.Close()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			// Channel teardown did not take either (rare); return without
			// waiting. The deferred session.Close and the pool handle the rest.
			return runResult{timedOut: true, exitCode: 124, started: true}
		}
		r := runResult{timedOut: true, exitCode: 124, started: true}
		var kept int64
		r.stdout, kept, r.stdoutBytes = out.snapshot()
		r.truncated = kept < r.stdoutBytes
		if errOut != nil {
			r.stderr, r.stderrBytes, _ = errOut.snapshot()
		}
		r.stdout = normalizePTY(r.stdout)
		r.stderr = normalizePTY(r.stderr)
		return r
	}

	res := runResult{started: true}
	var exitErr *ssh.ExitError
	var missing *ssh.ExitMissingError
	switch {
	case waitErr == nil:
		res.exitCode = 0
	case errors.As(waitErr, &exitErr):
		res.exitCode = exitErr.ExitStatus()
	case errors.As(waitErr, &missing):
		res.exitCode = 255
	default:
		res.runErr = waitErr
		return res
	}

	var kept int64
	res.stdout, kept, res.stdoutBytes = out.snapshot()
	res.truncated = kept < res.stdoutBytes
	if errOut != nil {
		var errKept int64
		res.stderr, errKept, res.stderrBytes = errOut.snapshot()
		res.truncated = res.truncated || errKept < res.stderrBytes
	}

	if pty {
		// A pty merges stderr into stdout; report it as merged rather than
		// pretending stderr is empty for no reason.
		res.stdout = normalizePTY(res.stdout)
		res.stderr = ""
		res.stderrBytes = 0
	}
	return res
}

// runWithReconnect runs fn on a pooled connection, dropping and redialling when
// the transport died. fn itself may retry a session on the same client (the
// sudo/requiretty path). Timeouts are final: a command that hit its budget must
// not run twice.
func (s *Server) runWithReconnect(ctx context.Context, h *config.Host, fn func(*conn) runResult) ([]string, runResult, error) {
	rc := s.config().ReconnectSettings()
	attempts := 1
	if rc.IsEnabled() {
		attempts += rc.AttemptCount()
	}
	backoff := rc.BackoffOr(config.DefaultReconnectBackoff)

	var path []string
	var lastErr error
	for attempt := 0; attempt < attempts; attempt++ {
		if attempt > 0 && !sleepCtx(ctx, backoff) {
			break
		}
		client, p, entry, err := s.acquire(ctx, h, false)
		if err != nil {
			lastErr = err
			if attempt+1 < attempts && ctx.Err() == nil && retryableDial(err) {
				continue
			}
			return path, runResult{}, err
		}
		if path == nil {
			path = p
		}
		res := fn(client)
		if !res.broken && (res.runErr == nil || !isConnError(res.runErr)) {
			s.release(entry)
			return path, res, nil
		}
		s.drop(entry)
		lastErr = res.runErr
		if res.timedOut || res.started || ctx.Err() != nil {
			return path, res, nil
		}
	}
	if lastErr == nil {
		lastErr = errf(proto.ErrConnect, "connection lost")
	}
	code, msg := codeOf(lastErr)
	if code == "" || code == proto.ErrInternal {
		code, msg = proto.ErrConnect, lastErr.Error()
	}
	return path, runResult{}, errf(code, "reconnect failed after %d attempt(s): %s", attempts, msg)
}

// retryableDial says whether another handshake could plausibly succeed. Auth,
// host key and configuration errors will not.
func retryableDial(err error) bool {
	code, _ := codeOf(err)
	switch code {
	case proto.ErrConnect, proto.ErrDaemonDown:
		return true
	}
	return false
}

// isConnError spots the errors an SSH transport produces when the socket is
// gone. A remote command that simply exits non-zero is not one of them.
func isConnError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	for _, needle := range []string{
		"use of closed network connection",
		"connection reset",
		"broken pipe",
		"connection refused",
		"eof",
		"ssh: disconnect",
		"ssh: handshake failed",
		"ssh: transport",
		// A channel open that was in flight when the transport died: the mux
		// closes every channel's queue as it tears down, and x/crypto/ssh
		// reads that closed queue as the answer to the open ("unexpected
		// packet in response to channel open: <nil>"). Without it a request
		// that lands on a connection dying under it is reported as a remote
		// failure instead of being retried on a fresh dial (issue #16).
		"unexpected packet in response to channel open",
		"no route to host",
		"network is unreachable",
	} {
		if strings.Contains(msg, needle) {
			return true
		}
	}
	var ne net.Error
	return errors.As(err, &ne)
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return true
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-ctx.Done():
		return false
	}
}

// normalizePTY undoes terminal line discipline artefacts and the su prompt.
func normalizePTY(s string) string {
	if s == "" {
		return s
	}
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "")
	s = strings.TrimPrefix(s, "Password: ")
	return s
}

func needsTTY(stderr string) bool {
	l := strings.ToLower(stderr)
	return strings.Contains(l, "must have a tty") ||
		strings.Contains(l, "no tty present") ||
		strings.Contains(l, "a terminal is required")
}

func elevationFailure(res runResult) string {
	l := strings.ToLower(res.stderr)
	switch {
	case strings.Contains(l, "a password is required"), strings.Contains(l, "no askpass program specified"):
		return "sudo needs a password: set elevate.password in the vault (env: or file: indirection)"
	case strings.Contains(l, "sorry, try again"), strings.Contains(l, "incorrect password"),
		strings.Contains(l, "authentication failure"):
		return "sudo rejected the configured password"
	case strings.Contains(l, "not in the sudoers file"), strings.Contains(l, "is not allowed to execute"):
		return "the remote user is not permitted to run this command via sudo"
	case strings.Contains(l, "must have a tty"):
		return "sudo refused to run without a terminal (set elevate.pty: always and try again)"
	}
	return ""
}

func withOutput(resp proto.Response, res runResult, base proto.Response) proto.Response {
	resp.Stdout = res.stdout
	resp.Stderr = res.stderr
	resp.ExitCode = &res.exitCode
	resp.Truncated = base.Truncated
	resp.Elevated = base.Elevated
	resp.ElevateMode = base.ElevateMode
	resp.Merged = base.Merged
	return resp
}

// shellQuote produces a POSIX-safe single-quoted word.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// joinCommand turns the wire argv into the one shell string the remote side
// runs. The contract has two shapes:
//
//   - a single element IS a full shell line (the CLI's shellJoin pre-quotes
//     after `--`, and the context/safe AI tools build whole pipelines); it
//     passes through verbatim;
//   - multiple elements are a raw argv, which a plain space-join mangles
//     (`sh -c "echo A; echo B"` became `sh -c echo A; echo B`); each element
//     is re-quoted POSIX-safely first.
func joinCommand(argv []string) string {
	if len(argv) == 1 {
		return strings.TrimSpace(argv[0])
	}
	parts := make([]string, len(argv))
	for i, a := range argv {
		parts[i] = quoteIfNeeded(a)
	}
	return strings.TrimSpace(strings.Join(parts, " "))
}

// quoteIfNeeded quotes only when the shell would otherwise reinterpret the
// word. The safe set mirrors the CLI's shellQuoteArg.
func quoteIfNeeded(s string) string {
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
		return shellQuote(s)
	}
	return s
}

// capWriter keeps at most max bytes of a stream. In head mode it keeps the
// beginning, in tail mode the end (usually what you want for logs).
type capWriter struct {
	max  int64
	tail bool

	total int64
	buf   []byte // head mode
	ring  []byte // tail mode
	pos   int
	full  bool
}

func newCapWriter(max int64, tail bool) *capWriter {
	return &capWriter{max: max, tail: tail}
}

func (w *capWriter) Write(p []byte) (int, error) {
	n := len(p)
	w.total += int64(n)
	if w.max <= 0 {
		return n, nil
	}

	if !w.tail {
		room := w.max - int64(len(w.buf))
		if room > 0 {
			if int64(len(p)) > room {
				p = p[:room]
			}
			w.buf = append(w.buf, p...)
		}
		return n, nil
	}

	if int64(len(p)) >= w.max {
		if w.ring == nil {
			w.ring = make([]byte, w.max)
		}
		copy(w.ring, p[int64(len(p))-w.max:])
		w.pos = 0
		w.full = true
		return n, nil
	}
	if w.ring == nil {
		w.ring = make([]byte, w.max)
	}
	copied := copy(w.ring[w.pos:], p)
	if copied < len(p) {
		copy(w.ring, p[copied:])
	}
	w.pos = (w.pos + len(p)) % len(w.ring)
	if w.total >= w.max {
		w.full = true
	}
	return n, nil
}

// snapshot renders the captured bytes plus a truncation marker.
func (w *capWriter) snapshot() (text string, kept, total int64) {
	total = w.total
	var body string
	if !w.tail {
		body = string(w.buf)
		kept = int64(len(w.buf))
	} else {
		if w.ring == nil {
			return "", 0, total
		}
		var raw []byte
		if !w.full {
			raw = w.ring[:w.pos]
		} else {
			raw = append(append([]byte{}, w.ring[w.pos:]...), w.ring[:w.pos]...)
		}
		body = string(raw)
		kept = int64(len(raw))
	}
	if total > kept {
		marker := fmt.Sprintf("...[truncated %d bytes]...\n", total-kept)
		if w.tail {
			return marker + body, kept, total
		}
		return body + "\n" + marker, kept, total
	}
	return body, kept, total
}
