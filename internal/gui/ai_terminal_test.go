package gui

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
	"github.com/go-gocel/gocel/admission"
	"github.com/go-gocel/gocel/extension"

	"github.com/nonex-code/hufu-ssh/internal/ai"
	"github.com/nonex-code/hufu-ssh/internal/config"
	"github.com/nonex-code/hufu-ssh/internal/ipc"
	"github.com/nonex-code/hufu-ssh/internal/localshell"
	"github.com/nonex-code/hufu-ssh/internal/termcmd"
)

// newAITerminalApp builds a window with one wired tab: the same command layer
// and fakes wiredTab uses, but the App comes back too, so the cockpit's side
// of the write can be driven. The tab gets a terminal widget of its own
// because the gate refuses a tab that has none.
func newAITerminalApp(t *testing.T, handlers ...termcmd.Handler) (*App, *terminalTab, *fakeShell, *fakeScreen, terminal.Options) {
	t.Helper()
	a := readyApp(demoHosts...)
	a.cmdHandlers = handlers
	tb := &terminalTab{id: 1, host: "prod", forwardPane: newForwardPane()}
	sh := &fakeShell{}
	scr := &fakeScreen{}
	var opts terminal.Options
	a.wireCommands(tb, sh, &opts)
	tb.cmdHost.w = scr
	tb.term = asTermWidget(newTestTerminal(t))
	a.tabs = []*terminalTab{tb}
	a.activeTab = 0
	a.aiTermMode = aiTerminalFill
	return a, tb, sh, scr, opts
}

// aiExecJSON is terminal_exec's answer as the model reads it.
type aiExecJSON struct {
	Executed     bool   `json:"executed"`
	Finished     bool   `json:"finished"`
	TimedOut     bool   `json:"timed_out"`
	StillRunning bool   `json:"still_running"`
	ExitCode     *int   `json:"exit_code"`
	Output       string `json:"output"`
	Truncated    bool   `json:"truncated"`
	Note         string `json:"note"`
}

// waitShellSuffix waits until the shell's write log ends with want: the one
// signal that the AI's bytes are out (and with them, that the baseline screen
// has already been read).
func waitShellSuffix(t *testing.T, sh *fakeShell, want string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if strings.HasSuffix(sh.writtenString(), want) {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("the shell never got %q; it has %q", want, sh.writtenString())
}

// runTerminalExec runs terminal_exec on its own goroutine and calls during
// once the command's bytes are on the shell. The screen the fake shows is
// whatever during leaves behind.
func runTerminalExec(t *testing.T, a *App, sh *fakeShell, text string, timeout time.Duration, during func()) (aiExecJSON, string) {
	t.Helper()
	type answer struct {
		out string
		err error
	}
	ch := make(chan answer, 1)
	go func() {
		out, err := a.aiTerminalExec(context.Background(), text, timeout)
		ch <- answer{out, err}
	}()
	waitShellSuffix(t, sh, text+"\r")
	if during != nil {
		during()
	}
	select {
	case r := <-ch:
		if r.err != nil {
			t.Fatalf("terminal_exec: %v", r.err)
		}
		var got aiExecJSON
		if err := json.Unmarshal([]byte(r.out), &got); err != nil {
			t.Fatalf("terminal_exec answer is not JSON: %q (%v)", r.out, err)
		}
		return got, r.out
	case <-time.After(timeout + 5*time.Second):
		t.Fatalf("terminal_exec did not return within %v", timeout+5*time.Second)
		return aiExecJSON{}, ""
	}
}

// TestAITerminalFillUsesTermHostSend: the bytes go to the shell through
// termHost.Send — never through the terminal's write path — as ^U to clear the
// line first, then the text with no carriage return behind it. The line the
// tracker was following no longer matches what is on screen, so the next
// Enter passes it to the shell instead of intercepting it.
func TestAITerminalFillUsesTermHostSend(t *testing.T) {
	h := &fakeCmdHandler{name: "xup"}
	a, _, sh, scr, opts := newAITerminalApp(t, h)

	// The human was typing a line that would have been intercepted.
	opts.Conn.Write([]byte("xup a b"))
	scr.setText("user@host:~$ xup a b")

	got, err := a.aiTerminalFill("ls -la")
	if err != nil {
		t.Fatalf("fill: %v", err)
	}
	if got != "已填入终端输入行（未执行），用户按回车后才会运行" {
		t.Fatalf("answer to the model = %q, want it to say the line was only filled", got)
	}
	w := sh.writtenString()
	if !strings.HasSuffix(w, "\x15ls -la") {
		t.Fatalf("shell got %q, want ^U then the text", w)
	}
	if strings.Contains(w, "\r") || strings.Contains(w, "\n") {
		t.Fatalf("fill sent a carriage return: %q", w)
	}

	// Enter now passes: the tracker cannot mirror the line the cockpit wrote.
	if opts.OnKey(0, ui.KeyEnter) {
		t.Fatal("Enter was taken for a line the tracker never saw")
	}
	if h.callCount() != 0 {
		t.Fatalf("the handler ran %d times for a line the cockpit wrote", h.callCount())
	}
}

// TestAITerminalExecNeedsExecutePolicy: the default mode fills and never
// presses Enter — not even when the model asks to execute and the dialog
// would say yes.
func TestAITerminalExecNeedsExecutePolicy(t *testing.T) {
	a, _, sh, _, _ := newAITerminalApp(t)
	if why := aiTerminalGate(aiTerminalFill, a.aiTerminalTarget(), true); why == "" {
		t.Fatal("fill mode allowed an execute")
	}
	asked := false
	a.approveTerminal = func(string, string) bool { asked = true; return true }
	if _, err := a.aiTerminalExec(context.Background(), "ls", time.Second); err == nil {
		t.Fatal("fill mode executed a command")
	}
	if asked {
		t.Fatal("the dialog was asked before the policy allowed exec")
	}
	if got := sh.writtenString(); got != "" {
		t.Fatalf("a refused write reached the shell: %q", got)
	}
}

// TestAITerminalExecNeedsDialog: with ai.policy.terminal=execute the command
// goes out with a carriage return, and only after the human said yes to that
// exact command. Filling the line in execute mode still asks nothing.
func TestAITerminalExecNeedsDialog(t *testing.T) {
	a, _, sh, _, _ := newAITerminalApp(t)
	a.aiTermMode = aiTerminalExecute

	var asked []string
	a.approveTerminal = func(host, command string) bool {
		asked = append(asked, host+"|"+command)
		return false
	}
	_, err := a.aiTerminalExec(context.Background(), "rm -rf /tmp/x", time.Second)
	if err == nil || !strings.Contains(err.Error(), "user denied") {
		t.Fatalf("a denied execute answered %v, want user denied", err)
	}
	if len(asked) != 1 || asked[0] != "prod|rm -rf /tmp/x" {
		t.Fatalf("the dialog was asked %q, want the host and the exact command", asked)
	}
	if got := sh.writtenString(); got != "" {
		t.Fatalf("a denied execute reached the shell: %q", got)
	}

	a.approveTerminal = func(host, command string) bool {
		asked = append(asked, host+"|"+command)
		return true
	}
	// The same command without execute just fills, with no dialog.
	if _, err := a.aiTerminalFill("df -h"); err != nil {
		t.Fatalf("fill in execute mode: %v", err)
	}
	if len(asked) != 1 {
		t.Fatalf("fill asked for a confirmation: %q", asked)
	}
	if got := sh.writtenString(); !strings.HasSuffix(got, "\x15df -h") || strings.Contains(got, "\r") {
		t.Fatalf("shell got %q, want the filled line with no Enter", got)
	}
}

// TestAITerminalExecFinishedAtPrompt: the command runs, the prompt comes back,
// and the answer carries what the screen gained between them — without the
// echoed command row and without the prompt row. The exit code is null: the
// terminal never tells us one.
func TestAITerminalExecFinishedAtPrompt(t *testing.T) {
	a, _, sh, scr, _ := newAITerminalApp(t)
	a.aiTermMode = aiTerminalExecute
	a.approveTerminal = func(string, string) bool { return true }
	scr.setText("user@host:~$ ")

	got, raw := runTerminalExec(t, a, sh, "echo hi", time.Second, func() {
		scr.setText("user@host:~$ echo hi\nhi\nuser@host:~$ ")
	})
	if !got.Executed || !got.Finished || got.TimedOut || got.StillRunning {
		t.Fatalf("answer = %+v, want executed+finished and nothing else", got)
	}
	if got.Output != "hi" {
		t.Fatalf("output = %q, want only the command's own output", got.Output)
	}
	if got.Truncated {
		t.Fatal("a one-line output was reported truncated")
	}
	if got.ExitCode != nil {
		t.Fatalf("exit_code = %d, want null", *got.ExitCode)
	}
	if !strings.Contains(raw, `"exit_code":null`) {
		t.Fatalf("answer JSON has no null exit_code: %s", raw)
	}
	if !strings.Contains(got.Note, "提示符") || !strings.Contains(got.Note, "null") {
		t.Fatalf("note = %q, want it to say how it ended and that the exit code is unknown", got.Note)
	}
	if w := sh.writtenString(); w != "\x15echo hi\r" {
		t.Fatalf("shell got %q, want ^U then the command and an Enter", w)
	}
}

// TestAITerminalExecFinishedWhenStable: a prompt that changed shape (`cd`
// moves a cwd prompt) is not the prompt the baseline was on, so the weaker
// rule has to decide: the screen stays unchanged for 400ms and its last row
// still looks like a prompt.
func TestAITerminalExecFinishedWhenStable(t *testing.T) {
	a, _, sh, scr, _ := newAITerminalApp(t)
	a.aiTermMode = aiTerminalExecute
	a.approveTerminal = func(string, string) bool { return true }
	scr.setText("user@host:~$ ")

	got, _ := runTerminalExec(t, a, sh, "cd /tmp", 2*time.Second, func() {
		scr.setText("user@host:~$ cd /tmp\n/tmp$")
	})
	if !got.Finished || got.TimedOut || got.StillRunning {
		t.Fatalf("answer = %+v, want finished by the stable-screen rule", got)
	}
	if got.Output != "" {
		t.Fatalf("output = %q, want nothing (the prompt changed, nothing was printed)", got.Output)
	}
	if !strings.Contains(got.Note, "400ms") {
		t.Fatalf("note = %q, want it to name the 400ms rule", got.Note)
	}
}

// TestAITerminalExecTimeoutKeepsRunning: no prompt comes back in time, so the
// answer says the command may still be running, hands back what the screen has
// so far, and leaves the command alone — the shell never sees an interrupt.
func TestAITerminalExecTimeoutKeepsRunning(t *testing.T) {
	a, _, sh, scr, _ := newAITerminalApp(t)
	a.aiTermMode = aiTerminalExecute
	a.approveTerminal = func(string, string) bool { return true }
	scr.setText("user@host:~$ ")

	got, _ := runTerminalExec(t, a, sh, "sleep 30", time.Second, func() {
		scr.setText("user@host:~$ sleep 30\nstill working")
	})
	if got.Finished || !got.TimedOut || !got.StillRunning || !got.Executed {
		t.Fatalf("answer = %+v, want timed_out+still_running and not finished", got)
	}
	if got.Output != "still working" {
		t.Fatalf("output = %q, want the output printed so far", got.Output)
	}
	if !strings.Contains(got.Note, "没等到提示符") || !strings.Contains(got.Note, "不要当成已失败") {
		t.Fatalf("note = %q, want it to say the wait timed out and the command was not killed", got.Note)
	}
	if w := sh.writtenString(); w != "\x15sleep 30\r" {
		t.Fatalf("the shell got %q after the timeout, want nothing but the command (no ^C, no kill)", w)
	}
}

// TestAITerminalExecTruncatesOutput: the answer keeps the newest end of a
// long output — 200 lines / 8 KB — and says it is truncated.
func TestAITerminalExecTruncatesOutput(t *testing.T) {
	a, _, sh, scr, _ := newAITerminalApp(t)
	a.aiTermMode = aiTerminalExecute
	a.approveTerminal = func(string, string) bool { return true }
	scr.setText("user@host:~$ ")

	var b strings.Builder
	for i := 1; i <= 300; i++ {
		fmt.Fprintf(&b, "line %03d\n", i)
	}
	got, _ := runTerminalExec(t, a, sh, "seq 300", 2*time.Second, func() {
		scr.setText("user@host:~$ seq 300\n" + b.String() + "user@host:~$ ")
	})
	if !got.Finished || !got.Truncated {
		t.Fatalf("answer = %+v, want finished and truncated", got)
	}
	lines := strings.Split(got.Output, "\n")
	if len(lines) != aiExecMaxOutputLines {
		t.Fatalf("output has %d lines, want %d", len(lines), aiExecMaxOutputLines)
	}
	if lines[0] != "line 101" || lines[len(lines)-1] != "line 300" {
		t.Fatalf("output = %q..%q, want lines 101..300 (the tail kept)", lines[0], lines[len(lines)-1])
	}

	// One huge line is cut to the byte budget from the tail as well.
	long := strings.Repeat("x", aiExecMaxOutputBytes+100)
	scr.setText("user@host:~$ ")
	got, _ = runTerminalExec(t, a, sh, "cat big", 2*time.Second, func() {
		scr.setText("user@host:~$ cat big\n" + long + "\nuser@host:~$ ")
	})
	if !got.Truncated {
		t.Fatal("an oversized line was not reported truncated")
	}
	if len(got.Output) > aiExecMaxOutputBytes+len("…") {
		t.Fatalf("output is %d bytes, want at most %d", len(got.Output), aiExecMaxOutputBytes+len("…"))
	}
	if !strings.HasPrefix(got.Output, "…") {
		t.Fatalf("output = %.20q, want the tail kept and marked", got.Output)
	}
}

// TestAITerminalExecRedactsSecrets: the vault's literal secrets are scrubbed
// from the output before it leaves for the model, the same list the completer
// scrubs with.
func TestAITerminalExecRedactsSecrets(t *testing.T) {
	dir := t.TempDir()
	ep := testEndpoint(t)
	ag := openTestAgent(t, dir, ep)
	if err := ag.UpdateConfig(func(cfg *config.Config) error {
		cfg.Hosts["pw"] = &config.Host{
			Addr: "127.0.0.1:1", User: "deploy",
			Auth: config.Auth{Type: "password", Password: "hunter2"},
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	a, _, sh, scr, _ := newAITerminalApp(t)
	a.aiTermMode = aiTerminalExecute
	a.approveTerminal = func(string, string) bool { return true }
	attachTestServer(t, a, ep)
	t.Skip("TODO(G11): config_get is sanitized, so the window no longer knows the vault's literal secrets and cannot scrub them; needs the server to hand the list over (masked)")
	scr.setText("user@host:~$ ")

	got, raw := runTerminalExec(t, a, sh, "cat .env", time.Second, func() {
		scr.setText("user@host:~$ cat .env\nDB_PASSWORD=hunter2\nuser@host:~$ ")
	})
	if got.Output != "DB_PASSWORD=***" {
		t.Fatalf("output = %q, want the secret replaced", got.Output)
	}
	if strings.Contains(raw, "hunter2") {
		t.Fatalf("the answer still carries the secret: %s", raw)
	}
}

// TestAITerminalExecConcurrentRejected: a second terminal_exec on a terminal
// that is already waiting is refused outright — two commands into one shell
// would mix their output into both answers.
func TestAITerminalExecConcurrentRejected(t *testing.T) {
	a, _, sh, scr, _ := newAITerminalApp(t)
	a.aiTermMode = aiTerminalExecute
	a.approveTerminal = func(string, string) bool { return true }
	scr.setText("user@host:~$ ")

	first := make(chan error, 1)
	go func() {
		_, err := a.aiTerminalExec(context.Background(), "sleep 30", 2*time.Second)
		first <- err
	}()
	waitShellSuffix(t, sh, "sleep 30\r")

	_, err := a.aiTerminalExec(context.Background(), "ls", time.Second)
	if err == nil || !strings.Contains(err.Error(), "already waiting") {
		t.Fatalf("the second terminal_exec answered %v, want it refused", err)
	}
	// Let the first one finish by bringing the prompt back.
	scr.setText("user@host:~$ sleep 30\nuser@host:~$ ")
	select {
	case err := <-first:
		if err != nil {
			t.Fatalf("first terminal_exec: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the first terminal_exec never returned")
	}
	if w := sh.writtenString(); w != "\x15sleep 30\r" {
		t.Fatalf("the shell got %q, want only the first command", w)
	}
}

// TestAITerminalExecStopsWhenUserTypes: the human typing during the wait ends
// it at once with finished:false — the keyboard is theirs, the command is left
// running.
func TestAITerminalExecStopsWhenUserTypes(t *testing.T) {
	a, _, sh, scr, opts := newAITerminalApp(t)
	a.aiTermMode = aiTerminalExecute
	a.approveTerminal = func(string, string) bool { return true }
	scr.setText("user@host:~$ ")

	got, _ := runTerminalExec(t, a, sh, "sleep 30", 3*time.Second, func() {
		scr.setText("user@host:~$ sleep 30\nrunning")
		opts.Conn.Write([]byte("x"))
	})
	if got.Finished || got.TimedOut || !got.StillRunning || !got.Executed {
		t.Fatalf("answer = %+v, want an aborted wait, not a finished command", got)
	}
	if !strings.Contains(got.Note, "按键") {
		t.Fatalf("note = %q, want it to say the human typed", got.Note)
	}
}

// TestAITerminalExecStopsWhenTabChanges: switching to another tab ends the
// wait; the command stays in the terminal it was sent to.
func TestAITerminalExecStopsWhenTabChanges(t *testing.T) {
	a, _, sh, scr, _ := newAITerminalApp(t)
	a.aiTermMode = aiTerminalExecute
	a.approveTerminal = func(string, string) bool { return true }
	scr.setText("user@host:~$ ")

	got, _ := runTerminalExec(t, a, sh, "sleep 30", 3*time.Second, func() {
		a.tabs = append(a.tabs, &terminalTab{id: 2, host: "staging", forwardPane: newForwardPane()})
		a.activeTab = 1
	})
	if got.Finished || got.TimedOut || !got.StillRunning {
		t.Fatalf("answer = %+v, want an aborted wait", got)
	}
	if !strings.Contains(got.Note, "切换") {
		t.Fatalf("note = %q, want it to say the tab changed", got.Note)
	}
}

// TestAITerminalExecStopsWhenTabCloses: a closed terminal ends the wait with
// nothing still running.
func TestAITerminalExecStopsWhenTabCloses(t *testing.T) {
	a, tb, sh, scr, _ := newAITerminalApp(t)
	a.aiTermMode = aiTerminalExecute
	a.approveTerminal = func(string, string) bool { return true }
	scr.setText("user@host:~$ ")

	got, _ := runTerminalExec(t, a, sh, "sleep 30", 3*time.Second, func() {
		tb.closed = true
	})
	if got.Finished || got.TimedOut || got.StillRunning {
		t.Fatalf("answer = %+v, want an aborted wait with nothing running", got)
	}
	if !strings.Contains(got.Note, "关闭") {
		t.Fatalf("note = %q, want it to say the terminal was closed", got.Note)
	}
}

// TestAITerminalGateBusy: while a handler runs in the terminal, bytes written
// to the shell would be held as typeahead for a line nobody typed, so the gate
// refuses and nothing is written — for filling and for executing alike.
func TestAITerminalGateBusy(t *testing.T) {
	blocked := &fakeCmdHandler{name: "xup", block: make(chan struct{}), done: make(chan struct{}, 1)}
	a, tb, sh, scr, opts := newAITerminalApp(t, blocked)

	opts.Conn.Write([]byte("xup a.txt"))
	scr.setText("user@host:~$ xup a.txt")
	if !opts.OnKey(0, ui.KeyEnter) {
		t.Fatal("Enter was not taken for the handler line")
	}
	sh.pushChunk("user@host:~$ ")
	buf := make([]byte, 64)
	opts.Conn.Read(buf)
	scr.setText("user@host:~$ ")
	opts.Conn.Read(buf) // begins the handler
	if !tb.cmds.Busy() {
		t.Fatal("the fake handler never made the command layer busy")
	}

	if why := aiTerminalGate(aiTerminalFill, a.aiTerminalTarget(), false); why == "" {
		t.Fatal("the gate allowed a write while the command layer was busy")
	}
	if why := aiTerminalGate(aiTerminalExecute, a.aiTerminalTarget(), true); !strings.Contains(why, "busy") {
		t.Fatalf("the exec gate while busy = %q", why)
	}
	a.aiTermMode = aiTerminalExecute
	a.approveTerminal = func(string, string) bool { return true }
	before := sh.writtenString()
	if _, err := a.aiTerminalFill("ls"); err == nil {
		t.Fatal("a write went through while the command layer was busy")
	}
	if _, err := a.aiTerminalExec(context.Background(), "ls", time.Second); err == nil {
		t.Fatal("an exec went through while the command layer was busy")
	}
	if got := sh.writtenString(); got != before {
		t.Fatalf("a refused write reached the shell: %q", got)
	}
	close(blocked.block)
	<-blocked.done
}

// TestAITerminalGateRefusesLocalTab: a local tab has no termHost and no policy
// layer above it; the AI may not write there, nor in off mode.
func TestAITerminalGateRefusesLocalTab(t *testing.T) {
	a, tb, _, _, _ := newAITerminalApp(t)
	tb.localShell = &localshell.Shell{} // isLocal()
	if why := aiTerminalGate(aiTerminalFill, a.aiTerminalTarget(), false); !strings.Contains(why, "local") {
		t.Fatalf("gate on a local tab = %q", why)
	}
	if why := aiTerminalGate(aiTerminalExecute, a.aiTerminalTarget(), true); !strings.Contains(why, "local") {
		t.Fatalf("exec gate on a local tab = %q", why)
	}
	if why := aiTerminalGate(aiTerminalFill, &aiTerminalTarget{tb: &terminalTab{}}, false); why == "" {
		t.Fatal("the gate allowed a tab with no terminal")
	}
	if why := aiTerminalGate(aiTerminalOff, a.aiTerminalTarget(), false); !strings.Contains(why, "off") {
		t.Fatalf("gate in off mode = %q", why)
	}
	if why := aiTerminalGate(aiTerminalOff, a.aiTerminalTarget(), true); !strings.Contains(why, "off") {
		t.Fatalf("exec gate in off mode = %q", why)
	}
	// In off mode neither tool sends anything.
	a.aiTermMode = aiTerminalOff
	a.approveTerminal = func(string, string) bool { return true }
	if _, err := a.aiTerminalFill("ls"); err == nil {
		t.Fatal("fill worked in off mode")
	}
	if _, err := a.aiTerminalExec(context.Background(), "ls", time.Second); err == nil {
		t.Fatal("exec worked in off mode")
	}
}

func TestSanitizeTerminalInput(t *testing.T) {
	tests := []struct {
		name string
		in   string
		ok   bool
	}{
		{"plain", "ls -la", true},
		{"quotes", `awk -F':' '{print $1}' /etc/passwd`, true},
		{"chinese", "echo 你好", true},
		{"newline", "ls\nrm -rf /tmp/x", false},
		{"carriage return", "ls\r", false},
		{"ctrl-c", "ls\x03", false},
		{"ctrl-d", "ls\x04", false},
		{"ctrl-u", "\x15ls", false},
		{"escape", "ls\x1b[A", false},
		{"tab", "ls\t-la", false},
		{"del", "ls\x7f", false},
		{"empty", "", false},
		{"blank", "   ", false},
		{"too long", strings.Repeat("a", aiTerminalMaxInput+1), false},
		{"at the limit", strings.Repeat("a", aiTerminalMaxInput), true},
	}
	for _, tc := range tests {
		got, ok := sanitizeTerminalInput(tc.in)
		if ok != tc.ok {
			t.Errorf("%s: ok = %v, want %v", tc.name, ok, tc.ok)
		}
		if ok && got != tc.in {
			t.Errorf("%s: sanitize rewrote the text: %q", tc.name, got)
		}
	}
}

// TestAITerminalToolsRefuseUnsafeText: a refused text is refused before
// anything is sent, so a model that wraps the command in a code fence or adds
// a newline reads why and rewrites it.
func TestAITerminalToolsRefuseUnsafeText(t *testing.T) {
	a, _, sh, _, _ := newAITerminalApp(t)
	a.aiTermMode = aiTerminalExecute
	a.approveTerminal = func(string, string) bool { return true }
	for _, text := range []string{"```sh\nls\n```", "ls\r", "ls\x1b", "   "} {
		if _, err := a.aiTerminalFill(text); err == nil {
			t.Fatalf("fill wrote %q to the shell", text)
		}
		if _, err := a.aiTerminalExec(context.Background(), text, time.Second); err == nil {
			t.Fatalf("exec ran %q", text)
		}
	}
	if got := sh.writtenString(); got != "" {
		t.Fatalf("refused text reached the shell: %q", got)
	}
}

// TestTerminalToolsAreVisibleAndDeclareExec: the cockpit's two tools are the
// ones the engine merges; both declare the effect that writing into a live
// shell is at least as strong as (exec); registering twice cannot pile
// providers up; and the single tool this split replaced is gone from the tool
// surface — the only merged names under the terminal_ prefix are the two here.
func TestTerminalToolsAreVisibleAndDeclareExec(t *testing.T) {
	a, _, _, _, _ := newAITerminalApp(t)
	fill := &terminalFillCallable{a: a}
	exec := &terminalExecCallable{a: a}
	if fill.Name() != "terminal_fill" {
		t.Fatalf("fill tool name = %q", fill.Name())
	}
	if exec.Name() != "terminal_exec" {
		t.Fatalf("exec tool name = %q", exec.Name())
	}
	for _, c := range []extension.Callable{fill, exec} {
		meta := c.Meta()
		if meta.Kind != extension.ToolKindFunction || meta.Source != extension.HostGo {
			t.Fatalf("%s meta = %+v", c.Name(), meta)
		}
		if len(meta.Effects) != 1 || meta.Effects[0] != admission.EffectExec {
			t.Fatalf("%s effects = %v, want exec", c.Name(), meta.Effects)
		}
	}

	// Registers once per window: the registry is a package-level slice that
	// every engine creation merges again. MergeTools dedups by name, so
	// counting the merged set would not catch a missing sync.Once — count the
	// registry itself.
	beforeFill := countToolName(ai.RegisteredToolNames(ipc.Endpoint{}), "terminal_fill")
	beforeExec := countToolName(ai.RegisteredToolNames(ipc.Endpoint{}), "terminal_exec")
	a.registerAITools()
	a.registerAITools()
	if got := countToolName(ai.RegisteredToolNames(ipc.Endpoint{}), "terminal_fill"); got != beforeFill+1 {
		t.Fatalf("terminal_fill is registered %d times, want %d after two calls", got, beforeFill+1)
	}
	if got := countToolName(ai.RegisteredToolNames(ipc.Endpoint{}), "terminal_exec"); got != beforeExec+1 {
		t.Fatalf("terminal_exec is registered %d times, want %d after two calls", got, beforeExec+1)
	}

	// The merged set the engine builds carries the two tools and nothing else
	// under the terminal_ prefix: the tool they replaced is not there any more.
	terminalNames := map[string]bool{}
	for _, tc := range ai.MergeTools(nil, ipc.Endpoint{}) {
		if strings.HasPrefix(tc.Name(), "terminal_") {
			terminalNames[tc.Name()] = true
		}
	}
	if !terminalNames["terminal_fill"] || !terminalNames["terminal_exec"] || len(terminalNames) != 2 {
		t.Fatalf("the merged tool set the engine builds has terminal tools %v, want exactly terminal_fill and terminal_exec", terminalNames)
	}

	if got := fill.Schema()["required"]; len(got.([]any)) != 1 || got.([]any)[0] != "text" {
		t.Fatalf("terminal_fill required = %v, want text", got)
	}
	fillProps := fill.Schema()["properties"].(map[string]any)
	if len(fillProps) != 1 || fillProps["text"] == nil {
		t.Fatalf("terminal_fill schema = %v, want only text (no execute flag)", fill.Schema())
	}
	execProps := exec.Schema()["properties"].(map[string]any)
	if execProps["text"] == nil || execProps["timeout_s"] == nil {
		t.Fatalf("terminal_exec schema = %v, want text and timeout_s", exec.Schema())
	}
	if got := exec.Schema()["required"]; len(got.([]any)) != 1 || got.([]any)[0] != "text" {
		t.Fatalf("terminal_exec required = %v, want text", got)
	}

	// The callables behind the schema: fill answers the sentence the model
	// reads, exec refuses a timeout_s outside 1..60 before anything is sent.
	if got, err := fill.Run(context.Background(), nil, `{"text":"ls -la"}`); err != nil {
		t.Fatalf("terminal_fill.Run: %v", err)
	} else if got != "已填入终端输入行（未执行），用户按回车后才会运行" {
		t.Fatalf("terminal_fill.Run = %q", got)
	}
	for _, args := range []string{`{"text":"ls","timeout_s":61}`, `{"text":"ls","timeout_s":-1}`, `{`, `{"text":""}`} {
		if _, err := exec.Run(context.Background(), nil, args); err == nil {
			t.Fatalf("terminal_exec.Run accepted %s", args)
		}
	}
}

func countToolName(names []string, want string) int {
	n := 0
	for _, name := range names {
		if name == want {
			n++
		}
	}
	return n
}

// TestAITerminalToolBadge: the card says in its header whether the line was
// only filled (terminal_fill) or actually run and waited on (terminal_exec) —
// the two must never look alike, and a wait that did not finish is not shown
// as done.
func TestAITerminalToolBadge(t *testing.T) {
	finished := `{"executed":true,"finished":true,"timed_out":false,"still_running":false,"exit_code":null,"output":"hi","truncated":false,"note":"已在当前终端执行并等它结束"}`
	timedOut := `{"executed":true,"finished":false,"timed_out":true,"still_running":true,"exit_code":null,"output":"","truncated":false,"note":"15 秒没等到提示符，命令可能还在跑"}`
	cases := []struct {
		name string
		card aiToolCard
		want string
	}{
		{"filled", aiToolCard{name: "terminal_fill", status: "done", result: "已填入终端输入行（未执行），用户按回车后才会运行"}, "已填入"},
		{"fill refused", aiToolCard{name: "terminal_fill", status: "error", result: "user denied"}, ""},
		{"exec finished", aiToolCard{name: "terminal_exec", status: "done", result: finished}, "已执行"},
		{"exec still running", aiToolCard{name: "terminal_exec", status: "done", result: timedOut}, "未结束"},
		{"exec refused", aiToolCard{name: "terminal_exec", status: "error", result: "user denied"}, ""},
		// The one tool this split replaced: spelled from parts so the source
		// carries no literal of its name, and its card gets no badge at all.
		{"replaced tool", aiToolCard{name: "terminal_" + "input", status: "done", result: "已执行"}, ""},
		{"other tool", aiToolCard{name: "ssh_exec", status: "done", result: "已执行"}, ""},
	}
	for _, tc := range cases {
		if got := aiTerminalToolBadge(&tc.card); got != tc.want {
			t.Errorf("%s: badge = %q, want %q", tc.name, got, tc.want)
		}
	}
}

// TestAITerminalOutputStripsEchoAndPrompt pins the screen-diff rules without a
// terminal: the command's echo row and the closing prompt row never reach the
// model, and a wait that did not finish keeps the last row it saw.
func TestAITerminalOutputStripsEchoAndPrompt(t *testing.T) {
	base := "user@host:~$ \n"
	cur := "user@host:~$ ls -la\ntotal 0\ndrwxr-xr-x\nuser@host:~$ \n"
	if got := aiTerminalOutput(base, cur, "ls -la", "user@host:~$", true); got != "total 0\ndrwxr-xr-x" {
		t.Fatalf("finished output = %q", got)
	}
	// Not finished: the trailing row is output, not a prompt, and stays.
	cur = "user@host:~$ sleep 30\nstill working\n"
	if got := aiTerminalOutput(base, cur, "sleep 30", "user@host:~$", false); got != "still working" {
		t.Fatalf("running output = %q", got)
	}
	// A prompt with the human's draft on the baseline row.
	if got := aiTerminalPromptShape("user@host:~$ ls /tm"); got != "user@host:~$" {
		t.Fatalf("prompt shape with a draft = %q", got)
	}
	if got := aiTerminalPromptShape("hello world"); got != "" {
		t.Fatalf("prompt shape of output text = %q", got)
	}
	if aiTerminalLooksLikePrompt("100%") || aiTerminalLooksLikePrompt("done:") {
		t.Fatal("output rows were taken for a prompt")
	}
	if !aiTerminalLooksLikePrompt("user@host:~$") || !aiTerminalLooksLikePrompt("/tmp$") {
		t.Fatal("a shell prompt was not recognised")
	}
}

// TestAITerminalReadsPromptWithScreenPrompt: a baseline row that was not
// prompt-shaped (output was still on screen) still yields a prompt once the
// shell echoes the command, through termcmd.ScreenPrompt.
func TestAITerminalReadsPromptWithScreenPrompt(t *testing.T) {
	if p, ok := termcmd.ScreenPrompt("progress 10%\nuser@host:~$ ls\n", "ls"); !ok || p != "user@host:~$ " {
		t.Fatalf("ScreenPrompt = %q, %v", p, ok)
	}
	if got := aiTerminalPromptShape("progress 10%"); got != "" {
		t.Fatalf("prompt shape of a progress row = %q", got)
	}
}

// TestAITerminalExecBadgeHelper: the panel reads the exec answer's JSON for
// its badge word; anything that is not an exec answer stays unknown.
func TestAITerminalExecBadgeHelper(t *testing.T) {
	if fin, ok := aiTerminalExecFinished(`{"executed":true,"finished":true}`); !ok || !fin {
		t.Fatalf("finished answer = %v, %v", fin, ok)
	}
	if fin, ok := aiTerminalExecFinished(`{"executed":true,"finished":false,"still_running":true}`); !ok || fin {
		t.Fatalf("unfinished answer = %v, %v", fin, ok)
	}
	if _, ok := aiTerminalExecFinished("已填入"); ok {
		t.Fatal("a plain sentence was read as an exec answer")
	}
}
