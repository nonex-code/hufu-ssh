package daemon

import (
	"context"
	"io"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// Shell is an interactive remote session.
//
// It is deliberately NOT reachable through the request protocol. The AI gets
// exec/upload/download over the socket; the human's window calls this
// in-process, so a local process speaking the wire protocol cannot open a raw
// shell and bypass the command policy.
type Shell struct {
	srv     *Server
	host    string
	id      string
	client  *conn
	jump    []string
	session *ssh.Session
	stdin   io.WriteCloser
	stdout  io.Reader
	rec     *castRecorder

	mu     sync.Mutex
	closed bool
	opened time.Time
	// ownAudit is set when this shell writes its own audit rows (opened /
	// closed): true on the in-process window path, false when the mux request
	// that opened it is already audited once, with the device identity (W8-I2).
	ownAudit bool
}

// OpenShell starts a login shell in a PTY on the remote host.
func (s *Server) OpenShell(ctx context.Context, alias string, cols, rows int) (*Shell, error) {
	h, err := s.hostFor(alias)
	if err != nil {
		return nil, errf(proto.ErrUnknownHost, "%v", err)
	}
	if cols <= 0 {
		cols = 80
	}
	if rows <= 0 {
		rows = 24
	}

	client, jump, err := s.dialChain(ctx, h, true) // the window's shell has a human behind it
	if err != nil {
		return nil, err
	}
	s.startConnKeepAlive(client, h.Alias, s.config().KeepAlive(h))

	// The init line is asked for before the PTY is opened, because whether it is
	// written decides whether the PTY gets echo: a line written to a PTY with
	// echo off is not echoed by the shell's line editor either, so nothing of it
	// reaches the screen (issue #18). When there is no init line the PTY gets
	// echo on, as any terminal does.
	init := ""
	if s.sessionInit {
		init = s.shellInit(h.Alias, client.Client)
	}

	sess, err := client.NewSession()
	if err != nil {
		_ = client.Close()
		return nil, errf(proto.ErrRemote, "open session: %v", err)
	}

	if err := sess.RequestPty("xterm-256color", rows, cols, shellPTYModes(init)); err != nil {
		_ = sess.Close()
		_ = client.Close()
		return nil, errf(proto.ErrRemote, "request pty: %v", err)
	}

	stdin, err := sess.StdinPipe()
	if err != nil {
		_ = sess.Close()
		_ = client.Close()
		return nil, errf(proto.ErrRemote, "stdin: %v", err)
	}
	stdout, err := sess.StdoutPipe()
	if err != nil {
		_ = sess.Close()
		_ = client.Close()
		return nil, errf(proto.ErrRemote, "stdout: %v", err)
	}
	if err := sess.Shell(); err != nil {
		_ = sess.Close()
		_ = client.Close()
		return nil, errf(proto.ErrRemote, "start shell: %v", err)
	}

	// Give ls its colours. The remote shell owns this, so the client can
	// only add the alias the user's rc did not; it goes in before the shell
	// reads, with the PTY's echo off, and the line turns echo back on.
	if init != "" {
		if _, err := io.WriteString(stdin, init); err != nil {
			// Echo is off on this PTY: a human who cannot see what they type is
			// worse than a shell without the alias, so ask for it back.
			_, _ = io.WriteString(stdin, "stty echo 2>/dev/null\n")
		}
	}

	sh := &Shell{
		srv:      s,
		host:     h.Alias,
		id:       newID()[:12],
		client:   client,
		jump:     append([]string(nil), jump...),
		session:  sess,
		stdin:    stdin,
		stdout:   stdout,
		opened:   time.Now(),
		ownAudit: auditOwnRow(ctx),
	}
	rec, recErr := newCastRecorder(cols, rows, s.redact)
	logRecordingFailure(s.log, recErr)
	sh.rec = rec

	// The health sampler belongs to this connection: it starts now and stops
	// when the shell closes.
	s.startHealthSampler(sh)

	// A session is the human's, so it is not gated by the approval policy, but
	// it is recorded: opening a raw shell is a privileged act. A mux request
	// already has its one row with the device identity (recordMux), so the
	// shell only writes this one on the paths that have no such row (W8-I2).
	if sh.ownAudit {
		s.audit.write(humanAudit(auditEntry{
			Time:      time.Now().UTC().Format(time.RFC3339Nano),
			Op:        "session",
			Host:      h.Alias,
			JumpPath:  strings.Join(sh.jump, ","),
			SessionID: sh.id,
			Detail:    recPath(rec),
			OK:        true,
		}))
	}
	s.serverLogEvent(logInfo, "shell", "", "session opened",
		"host", h.Alias, "session_id", sh.id, "recording", recPath(rec),
		"jump_path", strings.Join(sh.jump, ">"))
	return sh, nil
}

// recPath is the cast file for this session, or "" when recording is off.
func recPath(r *castRecorder) string {
	if r == nil {
		return ""
	}
	return r.path
}

// shellProbe asks the login shell and the remote OS in one round trip: both
// decide how ls is aliased.
const shellProbe = `printf '%s|%s' "$SHELL" "$(uname -s 2>/dev/null)"`

// shellInit probes the remote shell and returns the line to run at login, or
// "" when it cannot help. The answer is kept per host: the shell and OS do not
// change between tabs.
func (s *Server) shellInit(host string, client *ssh.Client) string {
	s.initMu.Lock()
	if v, ok := s.initCache[host]; ok {
		s.initMu.Unlock()
		return v
	}
	s.initMu.Unlock()

	init := s.probeShellInit(client)

	s.initMu.Lock()
	if len(s.initCache) >= 64 {
		s.initCache = map[string]string{}
	}
	s.initCache[host] = init
	s.initMu.Unlock()
	return init
}

func (s *Server) probeShellInit(client *ssh.Client) string {
	sess, err := client.NewSession()
	if err != nil {
		return ""
	}
	defer sess.Close()
	type probe struct {
		out []byte
		err error
	}
	ch := make(chan probe, 1)
	go func() {
		out, err := sess.Output(shellProbe)
		ch <- probe{out, err}
	}()
	select {
	case r := <-ch:
		if r.err != nil {
			return ""
		}
		shell, osName := parseShellProbe(string(r.out))
		return sessionInitFor(shell, osName)
	case <-time.After(3 * time.Second):
		// A server that does not answer the probe simply gets no init line.
		return ""
	}
}

func parseShellProbe(out string) (shell, osName string) {
	parts := strings.SplitN(strings.TrimSpace(out), "|", 2)
	if len(parts) != 2 {
		return "", ""
	}
	return strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1])
}

// shellPTYModes is what the terminal is requested with. Echo is off exactly
// when an init line is about to be written into it: a shell whose PTY has echo
// off does not paint the line it reads from the tty on the screen (issue #18),
// and the init line's own first command turns echo back on for the human. Any
// other session gets the ordinary terminal with echo on.
func shellPTYModes(init string) ssh.TerminalModes {
	echo := uint32(1)
	if init != "" {
		echo = 0
	}
	return ssh.TerminalModes{
		ssh.ECHO:          echo,
		ssh.TTY_OP_ISPEED: 14400,
		ssh.TTY_OP_OSPEED: 14400,
	}
}

// initMarker is the word the init line ends its comment with. The line looks
// for it in `history 1` to tell whether the shell really recorded the line
// before deleting that entry, so a shell with history off never loses a
// keystroke of the user's.
const initMarker = "hufu-init"

// sessionInitFor is the setup line: the ls colour alias, only when ls has no
// alias yet (so eza/lsd setups are left alone), with the right colour flag for
// GNU and BSD ls, and with no trace left on the screen or in the shell's
// history (issue #18).
//
// The line is written while the PTY has echo off (see shellPTYModes), so bash's
// readline neither echoes it nor draws it and it cannot wrap into visible
// residue at any terminal width; the line itself turns echo back on, removes
// its own history entry, and clears the prompt row it was read at so the next
// prompt is drawn there.
//
// Only bash is handled: a shell whose line editor redraws its own buffer (zsh's
// zle) would show the line whatever the PTY's echo flag, and with echo on a line
// this long wraps and cannot be erased without knowing the prompt's width. Those
// shells are left alone rather than left dirty.
func sessionInitFor(shell, osName string) string {
	if strings.ToLower(filepath.Base(strings.TrimSpace(shell))) != "bash" {
		return ""
	}
	flag := "--color=auto"
	if osName == "Darwin" || strings.Contains(osName, "BSD") {
		flag = "-G"
	}
	return "stty echo 2>/dev/null; [ -z \"$BASH_VERSION\" ] || case \"$(history 1)\" in *" + initMarker +
		"*) history -d $HISTCMD 2>/dev/null;; esac; alias ls >/dev/null 2>&1 || alias ls='ls " + flag +
		"'; printf '\\033[1A\\033[2K' # " + initMarker + "\n"
}

func (sh *Shell) Read(p []byte) (int, error) {
	n, err := sh.stdout.Read(p)
	if n > 0 && sh.rec != nil {
		sh.rec.output(p[:n])
	}
	return n, err
}

func (sh *Shell) Write(p []byte) (int, error) { return sh.stdin.Write(p) }

// Resize tells the remote PTY the new size, as a terminal emulator does.
func (sh *Shell) Resize(cols, rows int) error {
	sh.mu.Lock()
	defer sh.mu.Unlock()
	if sh.closed {
		return io.ErrClosedPipe
	}
	return sh.session.WindowChange(rows, cols)
}

// Wait blocks until the remote shell exits.
func (sh *Shell) Wait() error { return sh.session.Wait() }

// Close ends the session and its connection.
func (sh *Shell) Close() error {
	sh.mu.Lock()
	if sh.closed {
		sh.mu.Unlock()
		return nil
	}
	sh.closed = true
	sh.mu.Unlock()

	_ = sh.stdin.Close()
	_ = sh.session.Close()
	err := sh.client.Close()
	sh.srv.stopHealthSampler(sh)

	if sh.rec != nil {
		sh.rec.close()
	}
	if sh.srv != nil {
		if sh.ownAudit {
			sh.srv.audit.write(humanAudit(auditEntry{
				Time:       time.Now().UTC().Format(time.RFC3339Nano),
				Op:         "session",
				Host:       sh.host,
				JumpPath:   strings.Join(sh.jump, ","),
				SessionID:  sh.id,
				Detail:     recPath(sh.rec),
				OK:         true,
				DurationMs: time.Since(sh.opened).Milliseconds(),
			}))
		}
		sh.srv.serverLogEvent(logInfo, "shell", "", "session closed",
			"host", sh.host, "session_id", sh.id, "recording", recPath(sh.rec),
			"duration_ms", time.Since(sh.opened).Milliseconds())
	}
	return err
}
