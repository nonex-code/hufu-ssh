package gui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/egoist/mygo"
	"github.com/go-gocel/gocel/admission"
	"github.com/go-gocel/gocel/extension"

	"github.com/nonex-code/hufu-ssh/internal/ai"
	"github.com/nonex-code/hufu-ssh/internal/config"
	"github.com/nonex-code/hufu-ssh/internal/ipc"
)

// aiTerminalMaxInput bounds the one command the AI may put on the input line.
const aiTerminalMaxInput = 4096

// aiTerminalMode mirrors config.AIPolicy.Terminal. Bytes written into a live
// shell never pass the daemon's policy or approval gate, so the only way in is
// this setting, and its default never presses Enter.
type aiTerminalMode string

const (
	aiTerminalOff     aiTerminalMode = config.TerminalOff
	aiTerminalFill    aiTerminalMode = config.TerminalFill
	aiTerminalExecute aiTerminalMode = config.TerminalExecute
)

// aiTerminalTarget is the handle the AI may write to: the active tab's shell.
// host is the tab's termHost, whose Send writes to the shell directly —
// through the terminal widget the tracker would read the engine's bytes as
// the human's.
type aiTerminalTarget struct {
	tb   *terminalTab
	host *termHost
	name string // the host alias, for the confirmation dialog
}

// aiTerminalTarget resolves the terminal the human is looking at. It answers
// nil only when there is no tab at all: whether the tab may be written to is
// the gate's business, so the refusals stay distinguishable.
func (a *App) aiTerminalTarget() *aiTerminalTarget {
	tb := a.activeTerminal()
	if tb == nil {
		return nil
	}
	return &aiTerminalTarget{tb: tb, host: tb.cmdHost, name: tb.host}
}

// aiTerminalGate says why the AI may not write to this terminal, or "" when it
// may. The mode is an argument rather than read from the config, so the whole
// decision is testable without an agent.
func aiTerminalGate(mode aiTerminalMode, t *aiTerminalTarget, exec bool) string {
	switch {
	case mode == aiTerminalOff:
		return "terminal input is disabled (ai.policy.terminal=off)"
	case t == nil || t.tb == nil || t.tb.term == nil:
		return "no active terminal"
	case t.tb.isLocal():
		// A local tab has no termHost and no policy layer above it.
		return "local terminal is not writable by AI"
	case t.tb.cmds != nil && t.tb.cmds.Busy():
		// While a handler runs, bytes written to the shell would be held as
		// typeahead for a line nobody typed.
		return "the terminal command layer is busy"
	case t.host == nil:
		return "no active terminal"
	case exec && mode != aiTerminalExecute:
		return "executing needs ai.policy.terminal=execute"
	}
	return ""
}

// aiTerminalModeNow is the configured terminal policy, defaulting to fill:
// filling the line lets the human press Enter, which is what issue #10 asked
// for, and executing is an explicit opt-in.
func (a *App) aiTerminalModeNow() aiTerminalMode {
	if a.aiTermMode != "" {
		return a.aiTermMode
	}
	if a.ag != nil {
		if cfg := a.ag.Config(); cfg != nil && cfg.AI != nil {
			if m := aiTerminalMode(cfg.AI.Policy.Terminal); m != "" {
				return m
			}
		}
	}
	return aiTerminalFill
}

// sanitizeTerminalInput keeps one line of shell text and refuses anything that
// could turn "fill the line" into "submit it": a newline or a carriage return
// would press Enter, ^C/^D/^U/ESC and the rest would be keys rather than text,
// and a tab would make the shell complete the line behind the tracker's back.
// The rules are hard; repairing the text would hide what was asked for.
func sanitizeTerminalInput(s string) (string, bool) {
	if strings.TrimSpace(s) == "" || len(s) > aiTerminalMaxInput {
		return "", false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] == 0x7f {
			return "", false
		}
	}
	return s, true
}

// aiTerminalWrite is the one place the AI writes into a terminal. It returns
// the sentence the model sees, so what happened is never guessed: fill says
// the line was filled and not executed.
func (a *App) aiTerminalWrite(text string, exec bool) (string, error) {
	clean, ok := sanitizeTerminalInput(text)
	if !ok {
		return "", fmt.Errorf("terminal_input: text must be one line of shell text, at most %d bytes, with no control characters (no newline, no escape); drop the Markdown fence", aiTerminalMaxInput)
	}
	mode := a.aiTerminalModeNow()
	t := a.aiTerminalTarget()
	if why := aiTerminalGate(mode, t, exec); why != "" {
		return "", errors.New(why)
	}
	// The gate already refused exec outside the execute mode; what is left is
	// the human's one look at the exact bytes before an Enter is sent with them.
	if exec {
		approve := a.approveTerminal
		if approve == nil {
			approve = a.approveTerminalWrite
		}
		if !approve(t.name, clean) {
			return "", errors.New("user denied")
		}
	}
	// ^U drops whatever is on the shell's line first, the same byte
	// termcmd's own enterLocked sends (internal/termcmd/term.go).
	t.host.Send([]byte{0x15})
	if exec {
		t.host.Send([]byte(clean + "\r"))
	} else {
		t.host.Send([]byte(clean))
	}
	if t.tb.cmds != nil {
		// Send bypassed the tracker, so the line on screen is not the line
		// the tracker holds: mark it unknown, and the next Enter passes it to
		// the shell instead of deciding on a line read wrong.
		t.tb.cmds.MarkExternalTyping()
	}
	if exec {
		return "已执行", nil
	}
	return "已填入终端（未执行）", nil
}

// approveTerminalWrite is the one human gate for ai.policy.terminal=execute.
// It runs on the AI tool goroutine, as approveMCPTool does: mygo posts the
// question to the window thread.
func (a *App) approveTerminalWrite(host, command string) bool {
	res, err := mygo.Dialog.Message(mygo.MessageOptions{
		Parent:        a.window(),
		Type:          mygo.MessageQuestion,
		Title:         tr("AI 请求在终端中执行"),
		Message:       host,
		Detail:        command,
		Buttons:       []string{tr("拒绝"), tr("允许")},
		DefaultButton: 1,
		CancelButton:  0,
	})
	return err == nil && res.Button == 1
}

// ── terminal_input ──────────────────────────────────────────────────────────

// terminalInputCallable is the AI tool of issue #10: it puts one command on
// the input line of the terminal the human is looking at.
type terminalInputCallable struct{ a *App }

func (c *terminalInputCallable) Name() string { return "terminal_input" }

func (c *terminalInputCallable) Description() string {
	return "把一条命令填入用户当前终端（活跃标签页的输入行）。默认只填、不按回车，需要用户在终端里按回车执行；" +
		"execute=true 只在 ai.policy.terminal=execute 时允许，并且会先请用户确认。" +
		"text 只放命令本身：一行 shell 文本，不要带 Markdown 代码块围栏。"
}

func (c *terminalInputCallable) Meta() extension.ToolMeta {
	return extension.ToolMeta{
		Kind:   extension.ToolKindFunction,
		Source: extension.HostGo,
		// Writing into a live shell is at least as strong as running a
		// command: declare Exec, and let the effect follow the policy.
		Effects: []admission.Effect{admission.EffectExec},
	}
}

func (c *terminalInputCallable) Schema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"text": map[string]any{
				"type":        "string",
				"description": "一条 shell 命令（一行，不含换行、回车和控制字符，≤4096 字节；不要代码块围栏）",
			},
			"execute": map[string]any{
				"type":        "boolean",
				"description": "true 表示连回车一起发送；仅在 ai.policy.terminal=execute 时允许，且会先请用户确认",
			},
		},
		"required": []any{"text"},
	}
}

func (c *terminalInputCallable) Run(ctx context.Context, env extension.Run, argsJSON string) (string, error) {
	var args struct {
		Text    string `json:"text"`
		Execute bool   `json:"execute"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return "", fmt.Errorf("terminal_input: %w", err)
	}
	return c.a.aiTerminalWrite(args.Text, args.Execute)
}

// registerAITools installs the window's tool provider with the AI registry.
// It must run before the engine is built (MergeTools copies the providers at
// construction) and at most once per window: the registry is a package-level
// slice that every engine creation appends to, so registering again on each
// settings change would pile providers up.
func (a *App) registerAITools() {
	a.aiToolsOnce.Do(func() {
		ai.RegisterToolProvider(func(ipc.Endpoint) []extension.Callable {
			return []extension.Callable{&terminalInputCallable{a: a}}
		})
	})
}
