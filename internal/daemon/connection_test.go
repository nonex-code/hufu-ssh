package daemon_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/nonex-code/hufu-ssh/internal/client"
	"github.com/nonex-code/hufu-ssh/internal/config"
	"github.com/nonex-code/hufu-ssh/internal/daemon"
	"github.com/nonex-code/hufu-ssh/internal/ipc"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// startDaemonFor boots a daemon from an arbitrary catalogue so a test can
// describe a jump chain instead of the single-host harness.
func startDaemonFor(t *testing.T, cfgJSON, dir string, opts daemon.Options) (*daemon.Server, ipc.Endpoint) {
	t.Helper()
	cfg, err := config.Parse([]byte(cfgJSON), dir)
	if err != nil {
		t.Fatalf("config: %v", err)
	}
	ep := testEndpoint(t)
	opts.Config = cfg
	opts.Endpoint = ep
	opts.VaultPath = filepath.Join(dir, "vault")
	opts.AuditPath = filepath.Join(dir, "audit.log")
	if opts.Logger == nil {
		opts.Logger = log.New(io.Discard, "", 0)
	}
	srv, err := daemon.New(opts)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = srv.Serve(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		srv.Shutdown()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
		}
	})
	waitForDaemon(t, ep)
	return srv, ep
}

func hostJSON(addr, keyPath, fp, extra string) string {
	if extra != "" {
		extra = ", " + extra
	}
	return fmt.Sprintf(`{"addr": %q, "user": "tester", "auth": {"type": "key", "key": %q}, "host_key": %q%s}`,
		addr, keyPath, fp, extra)
}

func defaultJSON(hosts string) string {
	return fmt.Sprintf(`{"defaults": {"timeout": "5s", "max_output": 4096, "audit_log": "audit.log", "keepalive": "-1s"}, "hosts": {%s}}`, hosts)
}

func call(t *testing.T, ep ipc.Endpoint, req proto.Request) proto.Response {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	return client.Call(ctx, ep, req)
}

// F1.1.1: a second exec must reuse the SSH transport instead of handshaking
// again.
func TestPoolReusesExecConnection(t *testing.T) {
	h := newHarness(t)
	first := h.call(t, proto.Request{Op: proto.OpExec, Host: "local", Command: []string{"echo", "hi"}})
	if first.Error != nil {
		t.Fatalf("first exec: %+v", first.Error)
	}
	second := h.call(t, proto.Request{Op: proto.OpExec, Host: "local", Command: []string{"echo", "hi"}})
	if second.Error != nil {
		t.Fatalf("second exec: %+v", second.Error)
	}
	if got := h.ssh.acceptCount(); got != 1 {
		t.Fatalf("TCP accepts = %d, want 1 (the pool must reuse the client)", got)
	}
}

// F1.1.3: a dropped transport is redialled, and the command completes.
func TestReconnectAfterDrop(t *testing.T) {
	h := newHarness(t)
	if resp := h.call(t, proto.Request{Op: proto.OpExec, Host: "local", Command: []string{"echo", "hi"}}); resp.Error != nil {
		t.Fatalf("first exec: %+v", resp.Error)
	}
	before := h.ssh.acceptCount()
	h.ssh.closeActive()

	resp := h.call(t, proto.Request{Op: proto.OpExec, Host: "local", Command: []string{"echo", "hi"}})
	if resp.Error != nil || !resp.OK {
		t.Fatalf("exec after drop: %+v", resp)
	}
	if resp.Stdout != "hello\n" {
		t.Fatalf("stdout = %q", resp.Stdout)
	}
	if got := h.ssh.acceptCount(); got <= before {
		t.Fatalf("no reconnect happened (accepts %d -> %d)", before, got)
	}
}

// Reconnect can be turned off; the request then fails instead of redialling.
func TestReconnectCanBeDisabled(t *testing.T) {
	h := newHarnessCfg(t, harnessCfg{noReconnect: true})
	if resp := h.call(t, proto.Request{Op: proto.OpExec, Host: "local", Command: []string{"echo", "hi"}}); resp.Error != nil {
		t.Fatalf("first exec: %+v", resp.Error)
	}
	before := h.ssh.acceptCount()
	h.ssh.closeActive()

	resp := h.call(t, proto.Request{Op: proto.OpExec, Host: "local", Command: []string{"echo", "hi"}})
	if resp.Error == nil {
		t.Fatalf("a dead connection must fail when reconnect is disabled: %+v", resp)
	}
	if got := h.ssh.acceptCount(); got != before {
		t.Fatalf("reconnect happened despite being disabled (%d -> %d)", before, got)
	}
}

// F1.1.4/F1.1.6: a silent TCP peer hits the dial/handshake budget and the error
// says timeout.
func TestHandshakeTimeoutIsActionable(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	held := make(chan net.Conn, 1)
	go func() {
		c, err := ln.Accept()
		if err == nil {
			held <- c
		}
	}()
	defer func() {
		select {
		case c := <-held:
			_ = c.Close()
		default:
		}
	}()

	h := newHarnessCfg(t, harnessCfg{dialTimeout: "200ms"})
	h.cfg.Hosts["local"].Addr = ln.Addr().String()
	h.srv.SetConfig(h.cfg)

	start := time.Now()
	resp := h.call(t, proto.Request{Op: proto.OpExec, Host: "local", Command: []string{"echo", "hi"}})
	if resp.Error == nil || resp.Error.Code != proto.ErrTimeout {
		t.Fatalf("expected timeout, got %+v", resp)
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("timeout took %s", elapsed)
	}
	if !strings.Contains(resp.Error.Message, "timed out") {
		t.Fatalf("message should be actionable: %q", resp.Error.Message)
	}
}

// F1.1.6: refused connections get the network bucket and a hint.
func TestConnectionRefusedIsActionable(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()

	h := newHarness(t)
	h.cfg.Hosts["local"].Addr = addr
	h.srv.SetConfig(h.cfg)
	resp := h.call(t, proto.Request{Op: proto.OpExec, Host: "local", Command: []string{"echo", "hi"}})
	if resp.Error == nil || resp.Error.Code != proto.ErrConnect {
		t.Fatalf("expected connect_failed, got %+v", resp)
	}
	if !strings.Contains(resp.Error.Message, "refused") {
		t.Fatalf("message should mention the refusal: %q", resp.Error.Message)
	}
}

// F1.2.1: one ProxyJump hop.
func TestSingleJump(t *testing.T) {
	dir := t.TempDir()
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	signer, _ := ssh.NewSignerFromKey(priv)
	keyPath := filepath.Join(dir, "id_ed25519")
	writeKey(t, keyPath, priv)

	bastion := startSSHServer(t, signer.PublicKey(), nil)
	target := startSSHServer(t, signer.PublicKey(), nil)

	hosts := strings.Join([]string{
		`"bastion": ` + hostJSON(bastion.addr, keyPath, bastion.fp, ""),
		`"target": ` + hostJSON(target.addr, keyPath, target.fp, `"jump": "bastion"`),
	}, ", ")
	_, ep := startDaemonFor(t, defaultJSON(hosts), dir, daemon.Options{})

	resp := call(t, ep, proto.Request{Op: proto.OpExec, Host: "target", Command: []string{"echo", "hi"}})
	if resp.Error != nil || !resp.OK {
		t.Fatalf("exec through a jump: %+v", resp)
	}
	if resp.Stdout != "hello\n" {
		t.Fatalf("stdout = %q", resp.Stdout)
	}
	if len(resp.JumpPath) != 1 || resp.JumpPath[0] != "bastion" {
		t.Fatalf("jump path = %v", resp.JumpPath)
	}

	// The final client is pooled: another exec still uses one target connection.
	if resp := call(t, ep, proto.Request{Op: proto.OpExec, Host: "target", Command: []string{"echo", "again"}}); resp.Error != nil {
		t.Fatalf("second exec: %+v", resp.Error)
	}
	if got := target.acceptCount(); got != 1 {
		t.Fatalf("target accepts = %d, want 1 (pool reuse through the jump)", got)
	}
}

// F1.2.2: a two-hop chain.
func TestMultiHopJump(t *testing.T) {
	dir := t.TempDir()
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	signer, _ := ssh.NewSignerFromKey(priv)
	keyPath := filepath.Join(dir, "id_ed25519")
	writeKey(t, keyPath, priv)

	bastion := startSSHServer(t, signer.PublicKey(), nil)
	mid := startSSHServer(t, signer.PublicKey(), nil)
	target := startSSHServer(t, signer.PublicKey(), nil)

	hosts := strings.Join([]string{
		`"bastion": ` + hostJSON(bastion.addr, keyPath, bastion.fp, ""),
		`"mid": ` + hostJSON(mid.addr, keyPath, mid.fp, ""),
		`"target": ` + hostJSON(target.addr, keyPath, target.fp, `"jump": "bastion,mid"`),
	}, ", ")
	_, ep := startDaemonFor(t, defaultJSON(hosts), dir, daemon.Options{})

	resp := call(t, ep, proto.Request{Op: proto.OpExec, Host: "target", Command: []string{"echo", "hi"}})
	if resp.Error != nil || !resp.OK {
		t.Fatalf("exec through two jumps: %+v", resp)
	}
	if len(resp.JumpPath) != 2 || resp.JumpPath[0] != "bastion" || resp.JumpPath[1] != "mid" {
		t.Fatalf("jump path = %v", resp.JumpPath)
	}
}

// F1.2.6: a broken jump is redialled while it is still listening, and fails
// with a connect error once it is gone.
func TestJumpDisconnectAndUnreachable(t *testing.T) {
	dir := t.TempDir()
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	signer, _ := ssh.NewSignerFromKey(priv)
	keyPath := filepath.Join(dir, "id_ed25519")
	writeKey(t, keyPath, priv)

	bastion := startSSHServer(t, signer.PublicKey(), nil)
	target := startSSHServer(t, signer.PublicKey(), nil)
	hosts := strings.Join([]string{
		`"bastion": ` + hostJSON(bastion.addr, keyPath, bastion.fp, ""),
		`"target": ` + hostJSON(target.addr, keyPath, target.fp, `"jump": "bastion"`),
	}, ", ")
	_, ep := startDaemonFor(t, defaultJSON(hosts), dir, daemon.Options{})

	if resp := call(t, ep, proto.Request{Op: proto.OpExec, Host: "target", Command: []string{"echo", "hi"}}); resp.Error != nil {
		t.Fatalf("first exec: %+v", resp.Error)
	}
	bastion.closeActive()
	if resp := call(t, ep, proto.Request{Op: proto.OpExec, Host: "target", Command: []string{"echo", "hi"}}); resp.Error != nil {
		t.Fatalf("exec after jump drop: %+v", resp.Error)
	}

	bastion.closeActive()
	bastion.closeAll()
	resp := call(t, ep, proto.Request{Op: proto.OpExec, Host: "target", Command: []string{"echo", "hi"}})
	if resp.Error == nil {
		t.Fatal("a closed jump must fail")
	}
	if resp.Error.Code != proto.ErrConnect && resp.Error.Code != proto.ErrTimeout {
		t.Fatalf("unexpected code %q: %s", resp.Error.Code, resp.Error.Message)
	}
}

// A target that cannot be reached from the jump is reported as such.
func TestJumpTargetUnreachable(t *testing.T) {
	dir := t.TempDir()
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	signer, _ := ssh.NewSignerFromKey(priv)
	keyPath := filepath.Join(dir, "id_ed25519")
	writeKey(t, keyPath, priv)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	deadAddr := ln.Addr().String()
	_ = ln.Close()

	bastion := startSSHServer(t, signer.PublicKey(), nil)
	hosts := strings.Join([]string{
		`"bastion": ` + hostJSON(bastion.addr, keyPath, bastion.fp, ""),
		`"target": ` + hostJSON(deadAddr, keyPath, bastion.fp, `"jump": "bastion"`),
	}, ", ")
	_, ep := startDaemonFor(t, defaultJSON(hosts), dir, daemon.Options{})

	resp := call(t, ep, proto.Request{Op: proto.OpExec, Host: "target", Command: []string{"echo", "hi"}})
	if resp.Error == nil || resp.Error.Code != proto.ErrConnect {
		t.Fatalf("expected connect_failed, got %+v", resp)
	}
	if !strings.Contains(resp.Error.Message, "jump") {
		t.Fatalf("message should name the hop: %q", resp.Error.Message)
	}
}

// --- keyboard-interactive / MFA ---------------------------------------------

func startMFAServer(t *testing.T, authorized ssh.PublicKey, code string) *testSSH {
	t.Helper()
	_, hostPriv, _ := ed25519.GenerateKey(rand.Reader)
	hostSigner, _ := ssh.NewSignerFromKey(hostPriv)
	cfg := &ssh.ServerConfig{
		KeyboardInteractiveCallback: func(_ ssh.ConnMetadata, client ssh.KeyboardInteractiveChallenge) (*ssh.Permissions, error) {
			answers, err := client("", "", []string{"Verification code: "}, []bool{false})
			if err != nil {
				return nil, err
			}
			if len(answers) != 1 || answers[0] != code {
				return nil, fmt.Errorf("bad code")
			}
			return nil, nil
		},
	}
	cfg.AddHostKey(hostSigner)
	_ = authorized

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	srv := &testSSH{
		addr: ln.Addr().String(),
		fp:   ssh.FingerprintSHA256(hostSigner.PublicKey()),
		pub:  hostSigner.PublicKey(),
		ln:   ln,
	}
	go func() {
		for {
			nc, err := ln.Accept()
			if err != nil {
				return
			}
			srv.accepts.Add(1)
			srv.mu.Lock()
			srv.conns = append(srv.conns, nc)
			srv.mu.Unlock()
			go serveSSHConn(nc, cfg, nil)
		}
	}()
	return srv
}

func mfaConfig(addr, fp string) string {
	return fmt.Sprintf(`{
	  "defaults": {"timeout": "5s", "max_output": 4096, "audit_log": "audit.log", "keepalive": "-1s"},
	  "hosts": {
	    "mfa": {"addr": %q, "user": "tester", "host_key": %q,
	            "auth": {"type": "keyboard-interactive", "password": ""}}
	  }
	}`, addr, fp)
}

func TestKeyboardInteractiveMFA(t *testing.T) {
	dir := t.TempDir()
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	signer, _ := ssh.NewSignerFromKey(priv)
	keyPath := filepath.Join(dir, "id_ed25519")
	writeKey(t, keyPath, priv)
	_ = keyPath

	const code = "654321"
	srv := startMFAServer(t, signer.PublicKey(), code)

	var mu sync.Mutex
	var asked []string
	_, ep := startDaemonFor(t, mfaConfig(srv.addr, srv.fp), dir, daemon.Options{
		MFAPrompt: func(host, name, instruction string, questions []string, echos []bool) ([]string, error) {
			mu.Lock()
			asked = append(asked, questions...)
			mu.Unlock()
			return []string{code}, nil
		},
	})

	resp := call(t, ep, proto.Request{Op: proto.OpExec, Host: "mfa", Command: []string{"echo", "hi"}})
	if resp.Error != nil || !resp.OK {
		t.Fatalf("MFA exec: %+v", resp)
	}
	mu.Lock()
	got := append([]string(nil), asked...)
	mu.Unlock()
	if len(got) != 1 || !strings.Contains(got[0], "Verification") {
		t.Fatalf("questions asked = %v", got)
	}

	audit, err := os.ReadFile(filepath.Join(dir, "audit.log"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(audit), code) {
		t.Fatalf("the MFA answer leaked into the audit log: %s", audit)
	}
	if strings.Contains(resp.Stdout, code) || strings.Contains(resp.Stderr, code) {
		t.Fatal("the MFA answer leaked into command output")
	}
}

func TestKeyboardInteractiveWithoutPromptIsRefused(t *testing.T) {
	dir := t.TempDir()
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	signer, _ := ssh.NewSignerFromKey(priv)
	srv := startMFAServer(t, signer.PublicKey(), "123456")

	_, ep := startDaemonFor(t, mfaConfig(srv.addr, srv.fp), dir, daemon.Options{})
	resp := call(t, ep, proto.Request{Op: proto.OpExec, Host: "mfa", Command: []string{"echo", "hi"}})
	if resp.Error == nil || resp.Error.Code != proto.ErrAuth {
		t.Fatalf("expected auth_failed without a local prompt, got code=%q msg=%q", resp.Error.Code, resp.Error.Message)
	}
	if !strings.Contains(resp.Error.Message, "local prompt") {
		t.Fatalf("unhelpful message: %q", resp.Error.Message)
	}
}

// --- source-selected approval -------------------------------------------------

func TestAIPolicyAndHumanPolicyAreIndependent(t *testing.T) {
	t.Run("human always, AI auto", func(t *testing.T) {
		h := newHarnessCfg(t, harnessCfg{approval: "always", aiApproval: "auto"})
		human := h.call(t, proto.Request{Source: proto.SourceCLI, Op: proto.OpExec, Host: "local", Command: []string{"echo", "hi"}})
		if human.Error == nil || human.Error.Code != proto.ErrApprovalUnavailable {
			t.Fatalf("CLI should follow host/defaults (always), got %+v", human)
		}
		ai := h.call(t, proto.Request{Source: proto.SourceAI, Op: proto.OpExec, Host: "local", Command: []string{"echo", "hi"}})
		if ai.Error != nil || !ai.OK {
			t.Fatalf("AI should follow ai.policy.auto, got %+v", ai)
		}
	})

	t.Run("human auto, AI always", func(t *testing.T) {
		h := newHarnessCfg(t, harnessCfg{approval: "auto", aiApproval: "always"})
		human := h.call(t, proto.Request{Source: proto.SourceCLI, Op: proto.OpExec, Host: "local", Command: []string{"echo", "hi"}})
		if human.Error != nil {
			t.Fatalf("CLI should follow host/defaults (auto), got %+v", human.Error)
		}
		ai := h.call(t, proto.Request{Source: proto.SourceAI, Op: proto.OpExec, Host: "local", Command: []string{"echo", "hi"}})
		if ai.Error == nil || ai.Error.Code != proto.ErrApprovalUnavailable {
			t.Fatalf("AI should follow ai.policy.always, got %+v", ai)
		}
	})
}

// The client default is cli so older CLI entry points keep the human policy.
func TestClientDefaultsToCLISource(t *testing.T) {
	h := newHarnessCfg(t, harnessCfg{approval: "always"})
	ui := attachUI(t, h.ep)
	done := make(chan proto.Response, 1)
	go func() {
		done <- h.call(t, proto.Request{Op: proto.OpExec, Host: "local", Command: []string{"echo", "hi"}})
	}()
	ev := ui.nextEvent(t)
	if ev.Approval == nil || ev.Approval.Source != proto.SourceCLI {
		t.Fatalf("approval source = %+v, want cli", ev.Approval)
	}
	ui.decide(t, ev.Approval.ID, true)
	select {
	case resp := <-done:
		if resp.Error != nil {
			t.Fatalf("exec: %+v", resp.Error)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("exec never returned")
	}
}

func TestApprovalCarriesSource(t *testing.T) {
	h := newHarnessCfg(t, harnessCfg{aiApproval: "always"})
	ui := attachUI(t, h.ep)
	done := make(chan proto.Response, 1)
	go func() {
		done <- h.call(t, proto.Request{Source: proto.SourceAI, Op: proto.OpExec, Host: "local", Command: []string{"echo", "hi"}})
	}()
	ev := ui.nextEvent(t)
	if ev.Approval == nil || ev.Approval.Source != proto.SourceAI {
		t.Fatalf("approval source = %+v", ev.Approval)
	}
	ui.decide(t, ev.Approval.ID, true)
	select {
	case resp := <-done:
		if resp.Error != nil {
			t.Fatalf("exec: %+v", resp.Error)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("exec never returned")
	}
}

// F2.1.3 / F4.4.7: the shell policy blocks an AI command even when the AI
// approval policy would allow it.
func TestShellPolicyAppliesToAI(t *testing.T) {
	h := newHarnessCfg(t, harnessCfg{aiApproval: "auto"})
	resp := h.call(t, proto.Request{
		Source: proto.SourceAI, Op: proto.OpExec, Host: "local", Command: []string{"reboot", "now"},
	})
	if resp.Error == nil || resp.Error.Code != proto.ErrBlocked {
		t.Fatalf("expected blocked, got %+v", resp)
	}
}

// F2.1.1: the exec response has one stable shape.
func TestExecResponseShape(t *testing.T) {
	h := newHarness(t)
	resp := h.call(t, proto.Request{Op: proto.OpExec, Host: "local", Command: []string{"echo", "hi"}})
	if resp.Error != nil {
		t.Fatalf("exec: %+v", resp.Error)
	}
	if resp.ExitCode == nil || *resp.ExitCode != 0 {
		t.Fatalf("exit code = %v", resp.ExitCode)
	}
	if resp.DurationMs <= 0 {
		t.Fatalf("duration = %d", resp.DurationMs)
	}
	if resp.Stdout != "hello\n" || resp.Stderr != "warn\n" {
		t.Fatalf("streams: %q / %q", resp.Stdout, resp.Stderr)
	}
}

// F1.2.5: the jump path lands in the audit trail.
func TestJumpPathIsAudited(t *testing.T) {
	dir := t.TempDir()
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	signer, _ := ssh.NewSignerFromKey(priv)
	keyPath := filepath.Join(dir, "id_ed25519")
	writeKey(t, keyPath, priv)

	bastion := startSSHServer(t, signer.PublicKey(), nil)
	target := startSSHServer(t, signer.PublicKey(), nil)
	hosts := strings.Join([]string{
		`"bastion": ` + hostJSON(bastion.addr, keyPath, bastion.fp, ""),
		`"target": ` + hostJSON(target.addr, keyPath, target.fp, `"jump": "bastion"`),
	}, ", ")
	_, ep := startDaemonFor(t, defaultJSON(hosts), dir, daemon.Options{})
	if resp := call(t, ep, proto.Request{Op: proto.OpExec, Host: "target", Command: []string{"echo", "hi"}}); resp.Error != nil {
		t.Fatalf("exec: %+v", resp.Error)
	}
	audit, err := os.ReadFile(filepath.Join(dir, "audit.log"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(audit), `"jump_path":"bastion"`) {
		t.Fatalf("audit has no jump path: %s", audit)
	}
}

// F3.2.8: OpHealth answers through the contract with a clear unsupported stub.
func TestHealthOpIsRegistered(t *testing.T) {
	h := newHarness(t)
	resp := h.call(t, proto.Request{Op: proto.OpHealth, Host: "local"})
	if resp.Error == nil || resp.Error.Code != proto.ErrUnsupported {
		t.Fatalf("expected unsupported, got %+v", resp)
	}
}

// F2.1.2: cancelling the caller stops the remote command instead of waiting for
// its own timeout.
func TestRunHumanCancel(t *testing.T) {
	h := newHarness(t)
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(80 * time.Millisecond)
		cancel()
	}()
	start := time.Now()
	_, _, err := h.srv.RunHuman(ctx, "local", "sleep", 10*time.Second)
	if err == nil {
		t.Fatal("a cancelled run must report an error")
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("cancel took %s", elapsed)
	}
}

// F1.1.6: an unauthorized key lands in the auth bucket with an actionable
// message, not a generic "connect failed".
func TestAuthenticationFailureIsActionable(t *testing.T) {
	dir := t.TempDir()
	_, authorized, _ := ed25519.GenerateKey(rand.Reader)
	authSigner, _ := ssh.NewSignerFromKey(authorized)
	srv := startSSHServer(t, authSigner.PublicKey(), nil)

	_, wrongPriv, _ := ed25519.GenerateKey(rand.Reader)
	keyPath := filepath.Join(dir, "wrong_id")
	writeKey(t, keyPath, wrongPriv)

	hosts := `"local": ` + hostJSON(srv.addr, keyPath, srv.fp, "")
	_, ep := startDaemonFor(t, defaultJSON(hosts), dir, daemon.Options{})
	resp := call(t, ep, proto.Request{Op: proto.OpExec, Host: "local", Command: []string{"echo", "hi"}})
	if resp.Error == nil || resp.Error.Code != proto.ErrAuth {
		t.Fatalf("expected auth_failed, got %+v", resp)
	}
	if !strings.Contains(resp.Error.Message, "authentication failed") {
		t.Fatalf("message should be actionable: %q", resp.Error.Message)
	}
}
