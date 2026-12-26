package gui

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
	"github.com/go-gocel/gocel/admission"
	"github.com/go-gocel/gocel/extension"

	"github.com/nonex-code/hufu-ssh/internal/ai"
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
	tb.term = newTestTerminal(t)
	a.tabs = []*terminalTab{tb}
	a.activeTab = 0
	a.aiTermMode = aiTerminalFill
	return a, tb, sh, scr, opts
}

// TestAITerminalWriteUsesTermHostSend: the bytes go to the shell through
// termHost.Send — never through the terminal's write path — as ^U to clear the
// line first, then the text with no carriage return behind it. The line the
// tracker was following no longer matches what is on screen, so the next
// Enter passes it to the shell instead of intercepting it.
func TestAITerminalWriteUsesTermHostSend(t *testing.T) {
	h := &fakeCmdHandler{name: "xup"}
	a, _, sh, scr, opts := newAITerminalApp(t, h)

	// The human was typing a line that would have been intercepted.
	opts.Conn.Write([]byte("xup a b"))
	scr.setText("user@host:~$ xup a b")

	got, err := a.aiTerminalWrite("ls -la", false)
	if err != nil {
		t.Fatalf("write: %v", err)
	}
	if got != "已填入终端（未执行）" {
		t.Fatalf("answer to the model = %q, want it to say the line was only filled", got)
	}
	w := sh.writtenString()
	if !strings.HasSuffix(w, "\x15ls -la") {
		t.Fatalf("shell got %q, want ^U then the text", w)
	}
	if strings.Contains(w, "\r") || strings.Contains(w, "\n") {
		t.Fatalf("fill mode submitted the line: %q", w)
	}

	// Enter now passes: the tracker cannot mirror the line the cockpit wrote.
	if opts.OnKey(0, ui.KeyEnter) {
		t.Fatal("Enter was taken for a line the tracker never saw")
	}
	if h.callCount() != 0 {
		t.Fatalf("the handler ran %d times for a line the cockpit wrote", h.callCount())
	}
}

// TestAITerminalFillNeverExecutes: the default mode fills and never presses
// Enter — not even when the model asks to execute and the dialog would say
// yes.
func TestAITerminalFillNeverExecutes(t *testing.T) {
	a, _, sh, _, _ := newAITerminalApp(t)
	if why := aiTerminalGate(aiTerminalFill, a.aiTerminalTarget(), true); why == "" {
		t.Fatal("fill mode allowed an execute")
	}
	a.approveTerminal = func(string, string) bool { return true }
	if _, err := a.aiTerminalWrite("ls", true); err == nil {
		t.Fatal("fill mode executed a command")
	}
	if got := sh.writtenString(); got != "" {
		t.Fatalf("a refused write reached the shell: %q", got)
	}
}

// TestAITerminalExecuteNeedsDialog: with ai.policy.terminal=execute the bytes
// go out with a carriage return, and only after the human said yes to that
// exact command.
func TestAITerminalExecuteNeedsDialog(t *testing.T) {
	a, _, sh, _, _ := newAITerminalApp(t)
	a.aiTermMode = aiTerminalExecute

	var asked []string
	a.approveTerminal = func(host, command string) bool {
		asked = append(asked, host+"|"+command)
		return false
	}
	if _, err := a.aiTerminalWrite("rm -rf /tmp/x", true); err == nil {
		t.Fatal("a denied execute went through")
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
	if _, err := a.aiTerminalWrite("rm -rf /tmp/x", true); err != nil {
		t.Fatalf("allowed execute: %v", err)
	}
	if len(asked) != 2 {
		t.Fatalf("the dialog was asked %d times, want 2", len(asked))
	}
	w := sh.writtenString()
	if !strings.HasPrefix(w, "\x15") || !strings.HasSuffix(w, "rm -rf /tmp/x\r") {
		t.Fatalf("shell got %q, want ^U then the command and an Enter", w)
	}

	// The same command without execute just fills, with no dialog.
	if _, err := a.aiTerminalWrite("df -h", false); err != nil {
		t.Fatalf("fill in execute mode: %v", err)
	}
	if len(asked) != 2 {
		t.Fatalf("fill asked for a confirmation: %q", asked)
	}
	if got := sh.writtenString(); !strings.HasSuffix(got, "df -h") {
		t.Fatalf("shell got %q, want the filled line with no Enter", got)
	}
}

// TestAITerminalGateBusy: while a handler runs in the terminal, bytes written
// to the shell would be held as typeahead for a line nobody typed, so the gate
// refuses and nothing is written.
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
	before := sh.writtenString()
	if _, err := a.aiTerminalWrite("ls", false); err == nil {
		t.Fatal("a write went through while the command layer was busy")
	}
	if got := sh.writtenString(); got != before {
		t.Fatalf("a refused write reached the shell: %q", got)
	}
	close(blocked.block)
	<-blocked.done
}

// TestAITerminalGateRefusesLocalTab: a local tab has no termHost and no policy
// layer above it; the AI may not write there.
func TestAITerminalGateRefusesLocalTab(t *testing.T) {
	a, tb, _, _, _ := newAITerminalApp(t)
	tb.localShell = &localshell.Shell{} // isLocal()
	if why := aiTerminalGate(aiTerminalFill, a.aiTerminalTarget(), false); !strings.Contains(why, "local") {
		t.Fatalf("gate on a local tab = %q", why)
	}
	if why := aiTerminalGate(aiTerminalFill, &aiTerminalTarget{tb: &terminalTab{}}, false); why == "" {
		t.Fatal("the gate allowed a tab with no terminal")
	}
	if why := aiTerminalGate(aiTerminalOff, a.aiTerminalTarget(), false); !strings.Contains(why, "off") {
		t.Fatalf("gate in off mode = %q", why)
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

// TestAITerminalWriteRefusesUnsafeText: a refused text is refused before
// anything is sent, so a model that wraps the command in a code fence or adds
// a newline reads why and rewrites it.
func TestAITerminalWriteRefusesUnsafeText(t *testing.T) {
	a, _, sh, _, _ := newAITerminalApp(t)
	for _, text := range []string{"```sh\nls\n```", "ls\r", "ls\x1b"} {
		if _, err := a.aiTerminalWrite(text, false); err == nil {
			t.Fatalf("%q was written to the shell", text)
		}
	}
	if got := sh.writtenString(); got != "" {
		t.Fatalf("refused text reached the shell: %q", got)
	}
}

// TestTerminalInputToolIsVisibleAndDeclaresExec: the cockpit's tool is the one
// the engine merges, it declares the effect that writing into a live shell is
// at least as strong as (exec), and registering twice cannot pile providers up.
func TestTerminalInputToolIsVisibleAndDeclaresExec(t *testing.T) {
	a, _, _, _, _ := newAITerminalApp(t)
	c := &terminalInputCallable{a: a}
	if c.Name() != "terminal_input" {
		t.Fatalf("tool name = %q", c.Name())
	}
	meta := c.Meta()
	if meta.Kind != extension.ToolKindFunction || meta.Source != extension.HostGo {
		t.Fatalf("meta = %+v", meta)
	}
	if len(meta.Effects) != 1 || meta.Effects[0] != admission.EffectExec {
		t.Fatalf("effects = %v, want exec", meta.Effects)
	}
	// Registers once per window: the registry is a package-level slice that
	// every engine creation merges again. MergeTools dedups by name, so
	// counting the merged set would not catch a missing sync.Once — count the
	// registry itself.
	before := countToolName(ai.RegisteredToolNames(ipc.Endpoint{}), "terminal_input")
	a.registerAITools()
	a.registerAITools()
	after := countToolName(ai.RegisteredToolNames(ipc.Endpoint{}), "terminal_input")
	if after != before+1 {
		t.Fatalf("terminal_input is registered %d times, want %d after two calls", after, before+1)
	}
	visible := false
	for _, tc := range ai.MergeTools(nil, ipc.Endpoint{}) {
		if tc.Name() == "terminal_input" {
			visible = true
		}
	}
	if !visible {
		t.Fatal("terminal_input is not in the merged tool set the engine builds")
	}
	if got := c.Schema()["required"]; len(got.([]any)) != 1 || got.([]any)[0] != "text" {
		t.Fatalf("schema required = %v, want text", got)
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
// filled or actually run — the two must never look alike.
func TestAITerminalToolBadge(t *testing.T) {
	cases := []struct {
		name string
		card aiToolCard
		want string
	}{
		{"filled", aiToolCard{name: "terminal_input", status: "done", result: "已填入终端（未执行）"}, "已填入"},
		{"executed", aiToolCard{name: "terminal_input", status: "done", result: "已执行"}, "已执行"},
		{"refused", aiToolCard{name: "terminal_input", status: "error", result: "user denied"}, ""},
		{"other tool", aiToolCard{name: "ssh_exec", status: "done", result: "已执行"}, ""},
	}
	for _, tc := range cases {
		if got := aiTerminalToolBadge(&tc.card); got != tc.want {
			t.Errorf("%s: badge = %q, want %q", tc.name, got, tc.want)
		}
	}
}
