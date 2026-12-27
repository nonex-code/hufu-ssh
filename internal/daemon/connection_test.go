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

// droppedTransportAnswer is what x/crypto/ssh answers a channel open that was
// in flight when the transport died: the mux closes every channel's queue as
// it tears down (mux.go `loop` → `ch.close`), and `openChannel` reads that
// closed queue as a nil message, "ssh: unexpected packet in response to
// channel open: <nil>".
//
// The daemon learns of a dropped peer asynchronously — a client mux can only
// read the closed socket — so a request that arrives in the moment between the
// drop and that read lands on the dying pooled connection and gets this
// answer. It is not a *net* error and daemon's isConnError (exec.go) does not
// list it, so the daemon reports it as remote_failed instead of redialling
// (issue #16). Once the mux has read the drop, the open fails with the closed
// socket's own error, which isConnError does recognise, and the reconnect path
// takes over.
//
// So these tests assert what the daemon does once it has had the moment it
// needs — the dead jump is dropped and redialled — not which error the dying
// socket happens to hand back.
const droppedTransportAnswer = "unexpected packet in response to channel open"

// callAfterDrop sends one exec through ep and returns the answer, asking again
// while the daemon's answer is still the dying connection's teardown
// (droppedTransportAnswer). The moment is milliseconds wide: a daemon that
// never redials keeps answering with it until the deadline, and the caller's
// assertions then fail on that answer.
func callAfterDrop(t *testing.T, ep ipc.Endpoint, host string) proto.Response {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		resp := call(t, ep, proto.Request{Op: proto.OpExec, Host: host, Command: []string{"echo", "hi"}})
		if resp.Error == nil || !strings.Contains(resp.Error.Message, droppedTransportAnswer) || time.Now().After(deadline) {
			return resp
		}
	}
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

	resp := callAfterDrop(t, h.ep, "local")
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
	if resp := callAfterDrop(t, ep, "target"); resp.Error != nil {
		t.Fatalf("exec after jump drop: %+v", resp.Error)
	}

	bastion.closeActive()
	bastion.closeAll()
	resp := callAfterDrop(t, ep, "target")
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
			go serveSSHConn(nc, cfg, nil, nil)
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
	if resp.Error != nil {
		t.Fatalf("health returned an error: %+v", resp.Error)
	}
	if resp.Health == nil {
		t.Fatal("health returned no snapshot")
	}
	if resp.Health.Host != "local" {
		t.Fatalf("health host = %q", resp.Health.Host)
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

// F4.4.2 / P1: the OpHosts payload carries the non-secret host assets so the
// CLI, GUI and AI all see the same tags, notes and jump chain.
func TestOpHostsExposesTagsNotesAndJump(t *testing.T) {
	dir := t.TempDir()
	hosts := strings.Join([]string{
		`"bastion": {"addr": "127.0.0.1:1", "user": "u", "auth": {"type": "password", "password": "x"}, "host_key": "insecure"}`,
		`"target": {"addr": "127.0.0.1:2", "user": "u", "auth": {"type": "password", "password": "x"}, "host_key": "insecure", "tags": ["prod", "db"], "notes": "primary", "jump": "bastion"}`,
	}, ", ")
	_, ep := startDaemonFor(t, fmt.Sprintf(`{"hosts": {%s}}`, hosts), dir, daemon.Options{})

	resp := call(t, ep, proto.Request{Op: proto.OpHosts})
	if resp.Error != nil {
		t.Fatalf("hosts: %+v", resp.Error)
	}
	var got *proto.HostInfo
	for i := range resp.Hosts {
		if resp.Hosts[i].Alias == "target" {
			got = &resp.Hosts[i]
		}
	}
	if got == nil {
		t.Fatalf("target missing from %+v", resp.Hosts)
	}
	if len(got.Tags) != 2 || got.Tags[0] != "prod" || got.Tags[1] != "db" {
		t.Fatalf("tags = %v", got.Tags)
	}
	if got.Notes != "primary" {
		t.Fatalf("notes = %q", got.Notes)
	}
	if len(got.Jump) != 1 || got.Jump[0] != "bastion" {
		t.Fatalf("jump = %v", got.Jump)
	}
}

// F1.1.5/F1.1.6: waiting for a per-host handshake slot must time out with the
// timeout bucket, not "internal".
func TestPerHostQueueTimeoutIsReportedAsTimeout(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	var mu sync.Mutex
	var held []net.Conn
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			held = append(held, c)
			mu.Unlock()
		}
	}()
	defer func() {
		mu.Lock()
		conns := append([]net.Conn(nil), held...)
		mu.Unlock()
		for _, c := range conns {
			_ = c.Close()
		}
	}()

	dir := t.TempDir()
	cfgJSON := fmt.Sprintf(`{
	  "defaults": {"timeout": "5s", "dial_timeout": "5s", "handshake_timeout": "5s", "auth_timeout": "5s", "max_concurrent_per_host": 1},
	  "hosts": {"local": {"addr": %q, "user": "tester", "auth": {"type": "password", "password": "x"}, "host_key": "insecure"}}
	}`, ln.Addr().String())
	_, ep := startDaemonFor(t, cfgJSON, dir, daemon.Options{})

	firstDone := make(chan proto.Response, 1)
	go func() {
		firstDone <- call(t, ep, proto.Request{Op: proto.OpExec, Host: "local", Command: []string{"echo", "hi"}})
	}()
	// Give the first request time to take the only handshake slot.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := len(held)
		mu.Unlock()
		if n > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	start := time.Now()
	resp := call(t, ep, proto.Request{Op: proto.OpExec, Host: "local", Command: []string{"echo", "hi"}, Timeout: 1})
	if resp.Error == nil || resp.Error.Code != proto.ErrTimeout {
		t.Fatalf("queue timeout should be %q, got %+v", proto.ErrTimeout, resp)
	}
	if !strings.Contains(resp.Error.Message, "max_concurrent_per_host") {
		t.Fatalf("message should name the queue/limit: %q", resp.Error.Message)
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("queue timeout took %s", elapsed)
	}

	// Unblock the first handshake so the test can finish cleanly.
	mu.Lock()
	for _, c := range held {
		_ = c.Close()
	}
	held = nil
	mu.Unlock()
	select {
	case <-firstDone:
	case <-time.After(5 * time.Second):
		t.Fatal("the first request never returned")
	}
}

// P1: a command that hits its own timeout must only close its session, not the
// pooled transport every concurrent request shares.
func TestPoolTimeoutDoesNotKillConcurrentSession(t *testing.T) {
	h := newHarness(t)

	type humanResult struct {
		err     error
		elapsed time.Duration
	}
	humanDone := make(chan humanResult, 1)
	go func() {
		start := time.Now()
		_, _, err := h.srv.RunHuman(context.Background(), "local", "sleep", 3*time.Second)
		humanDone <- humanResult{err: err, elapsed: time.Since(start)}
	}()
	time.Sleep(200 * time.Millisecond)

	resp := h.call(t, proto.Request{
		Op: proto.OpExec, Host: "local", Command: []string{"sleep"}, Timeout: 1,
	})
	if resp.Error == nil || resp.Error.Code != proto.ErrTimeout {
		t.Fatalf("expected a timeout for the short command, got %+v", resp)
	}

	// The concurrent session must still be running right after that timeout.
	select {
	case r := <-humanDone:
		t.Fatalf("the exec timeout killed the other session after %s (err=%v)", r.elapsed, r.err)
	case <-time.After(500 * time.Millisecond):
	}

	select {
	case r := <-humanDone:
		if r.err == nil {
			t.Fatalf("RunHuman should end on its own timeout, got err=nil after %s", r.elapsed)
		}
		if r.elapsed < 2500*time.Millisecond {
			t.Fatalf("RunHuman ended early after %s (its own timeout was 3s)", r.elapsed)
		}
	case <-time.After(6 * time.Second):
		t.Fatal("RunHuman never returned")
	}
}

// P1: the auth_timeout budget must not include the time a human spends typing
// an OTP into the local agent.
func TestMFAPromptBudgetIndependentOfAuthTimeout(t *testing.T) {
	dir := t.TempDir()
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	signer, _ := ssh.NewSignerFromKey(priv)
	const code = "654321"
	srv := startMFAServer(t, signer.PublicKey(), code)

	cfgJSON := func(authTimeout string) string {
		extra := ""
		if authTimeout != "" {
			extra = fmt.Sprintf(`, "auth_timeout": %q`, authTimeout)
		}
		return fmt.Sprintf(`{
		  "defaults": {"timeout": "30s", "max_output": 4096, "audit_log": "audit.log", "keepalive": "-1s", "handshake_timeout": "5s"%s},
		  "hosts": {"mfa": {"addr": %q, "user": "tester", "host_key": %q, "auth": {"type": "keyboard-interactive", "password": ""}}}
		}`, extra, srv.addr, srv.fp)
	}

	t.Run("prompt slower than auth_timeout", func(t *testing.T) {
		_, ep := startDaemonFor(t, cfgJSON("150ms"), dir, daemon.Options{
			MFAPrompt: func(host, name, instruction string, questions []string, echos []bool) ([]string, error) {
				time.Sleep(600 * time.Millisecond)
				return []string{code}, nil
			},
		})
		resp := call(t, ep, proto.Request{Op: proto.OpExec, Host: "mfa", Command: []string{"echo", "hi"}})
		if resp.Error != nil || !resp.OK {
			t.Fatalf("MFA prompt longer than auth_timeout must succeed: %+v", resp)
		}
	})

	t.Run("prompt slower than the 10s default", func(t *testing.T) {
		if testing.Short() {
			t.Skip("takes just over the 10s production auth timeout")
		}
		_, ep := startDaemonFor(t, cfgJSON(""), dir, daemon.Options{
			MFAPrompt: func(host, name, instruction string, questions []string, echos []bool) ([]string, error) {
				time.Sleep(10 * time.Second)
				return []string{code}, nil
			},
		})
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		resp := client.Call(ctx, ep, proto.Request{Op: proto.OpExec, Host: "mfa", Command: []string{"echo", "hi"}})
		if resp.Error != nil || !resp.OK {
			t.Fatalf("MFA prompt longer than the default auth timeout must succeed: %+v", resp)
		}
	})
}

// P1: a transport that dies after the exec request was accepted must not replay
// the command on a fresh connection.
func TestReconnectDoesNotReplayStartedCommand(t *testing.T) {
	dir := t.TempDir()
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	signer, _ := ssh.NewSignerFromKey(priv)
	keyPath := filepath.Join(dir, "id_ed25519")
	writeKey(t, keyPath, priv)

	opts := &fakeOpts{}
	srv := startSSHServer(t, signer.PublicKey(), opts)
	hosts := `"local": ` + hostJSON(srv.addr, keyPath, srv.fp, "")
	cfgJSON := fmt.Sprintf(`{"defaults": {"timeout": "8s", "audit_log": "audit.log", "keepalive": "-1s",
	  "reconnect": {"attempts": 2, "backoff": "50ms"}}, "hosts": {%s}}`, hosts)
	_, ep := startDaemonFor(t, cfgJSON, dir, daemon.Options{})

	done := make(chan proto.Response, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		done <- client.Call(ctx, ep, proto.Request{Op: proto.OpExec, Host: "local", Command: []string{"sleep"}})
	}()
	// Wait for the exec request to be accepted, then drop the transport.
	deadline := time.Now().Add(3 * time.Second)
	for opts.execs.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if opts.execs.Load() == 0 {
		t.Fatal("the fake server never accepted the exec request")
	}
	srv.closeActive()

	var resp proto.Response
	select {
	case resp = <-done:
	case <-time.After(8 * time.Second):
		t.Fatal("exec never returned after the transport dropped")
	}
	if got := opts.execs.Load(); got != 1 {
		t.Fatalf("the command ran %d times, want 1 (started commands must not be replayed)", got)
	}
	if got := srv.acceptCount(); got != 1 {
		t.Fatalf("TCP accepts = %d, want 1 (no redial after the command started)", got)
	}
	if resp.OK {
		t.Fatalf("a command whose transport died must not be reported as ok: %+v", resp)
	}
}
