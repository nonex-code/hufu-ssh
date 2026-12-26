package gui

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/egoist/mygo/plugins/terminal"

	"github.com/nonex-code/hufu-ssh/internal/ai"
	"github.com/nonex-code/hufu-ssh/internal/config"
)

// screenTailMax bounds the one line of the screen the terminal-state block
// carries.
const screenTailMax = 120

// aiContextText is the dynamic context handed to the model on every turn. The
// blocks come from aiContextFor; this only supplies the window's settings.
func (a *App) aiContextText() string {
	if a.aiEng == nil {
		return ""
	}
	aiCfg, secrets, ok := a.aiContextSettings()
	if !ok {
		return ""
	}
	return a.aiContextFor(aiCfg, secrets)
}

// aiContextSettings is the AI settings and secret literals the context is
// built from. A test window has no agent to ask, so it swaps this out.
func (a *App) aiContextSettings() (*config.AIConfig, []string, bool) {
	if a.aiConfigFn != nil {
		return a.aiConfigFn()
	}
	if a.ag == nil {
		return nil, nil, false
	}
	cfg := a.ag.Config()
	if cfg == nil || cfg.AI == nil {
		return nil, nil, false
	}
	return cfg.AI, cfg.Secrets(), true
}

// aiContextFor renders the dynamic context for the given AI settings. It reads
// only what the user chose to expose in ai.context.*, shares one turn's budget
// between the blocks (ai.ContextBudget), and scrubs every literal secret
// before the text leaves this process.
func (a *App) aiContextFor(aiCfg *config.AIConfig, secrets []string) string {
	var blocks []string
	var tb *terminalTab
	if a.activeTab >= 0 && a.activeTab < len(a.tabs) {
		tb = a.tabs[a.activeTab]
	}
	host := ""
	if tb != nil {
		host = tb.host
	}

	if aiCfg.Context.IncludeServerInfo && host != "" {
		var b strings.Builder
		fmt.Fprintf(&b, "alias: %s\n", host)
		if h := a.hostInfoForTab(tb); h != nil {
			fmt.Fprintf(&b, "user: %s\naddr: %s\n", h.User, h.Addr)
			if h.Temporary {
				// The AI may act on it right now, but it is not in the catalogue.
				fmt.Fprintf(&b, "temporary: yes (opened in the window, not saved)\n")
			}
			if h.Workdir != "" {
				fmt.Fprintf(&b, "configured_workdir: %s\n", h.Workdir)
			}
			if len(h.Tags) > 0 {
				fmt.Fprintf(&b, "tags: %s\n", strings.Join(h.Tags, ", "))
			}
			if h.Notes != "" {
				fmt.Fprintf(&b, "notes: %s\n", h.Notes)
			}
		}
		if tb != nil {
			state := "connected"
			switch tb.status {
			case tabConnecting:
				state = "connecting"
			case tabFailed:
				state = "failed"
			}
			fmt.Fprintf(&b, "connection: %s\n", state)
			if tb.term != nil {
				// cwd comes from OSC 7 and many shells never send it. Guessing
				// one is worse than saying it is unknown: configured_workdir is
				// the one that is known.
				if dir := tb.term.Dir(); dir != "" {
					fmt.Fprintf(&b, "cwd: %s\n", dir)
				} else {
					fmt.Fprintf(&b, "cwd: (unknown — shell 未上报 OSC 7)\n")
				}
			}
		}
		blocks = append(blocks, "## 活跃主机\n"+b.String())
	}

	if aiCfg.Context.IncludeServerInfo && tb != nil && tb.term != nil {
		blocks = append(blocks, terminalStateBlock(tb))
	}

	if aiCfg.Context.IncludeRecentOutput && tb != nil && tb.term != nil {
		lines := aiCfg.Context.RecentLines
		if lines <= 0 {
			lines = 50
		}
		if block := terminalContextBlock(tb.term, lines); block != "" {
			blocks = append(blocks, block)
		}
	}

	if last := a.aiEng.LastExecSummary(); last != "" {
		blocks = append(blocks, "## 最近一次命令\n"+last)
	}

	if aiCfg.Context.IncludeHealth && tb != nil && tb.health != nil {
		if b, err := json.Marshal(tb.health); err == nil {
			blocks = append(blocks, "## 健康摘要\n```json\n"+string(b)+"\n```")
		}
	}

	return redactSecrets(ai.ContextBudget(blocks...), secrets)
}

// terminalStateBlock is what the terminal is doing right now: whether the
// command layer is busy, how big the screen is, and the last line on it.
// alt_screen is reported as unknown: the screen handle cannot be asked, and a
// guessed answer would invite the model to write into a full-screen program.
func terminalStateBlock(tb *terminalTab) string {
	cols, rows := tb.term.Size()
	busy := "no"
	if tb.cmds != nil && tb.cmds.Busy() {
		busy = "yes"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "busy: %s\n", busy)
	fmt.Fprintf(&b, "size: %dx%d\n", cols, rows)
	if tail := screenTailText(tb.term.Text(), screenTailMax); tail != "" {
		fmt.Fprintf(&b, "screen_tail: %s\n", tail)
	}
	fmt.Fprintf(&b, "alt_screen: unknown (全屏程序里这一行可能是它自己的界面，不是提示符)\n")
	return "## 当前终端状态\n" + b.String()
}

// screenTailText is the last non-empty line the screen shows, bounded from
// the end. It is deliberately not called prompt_tail: inside a full-screen
// program the last line is that program's status line, not a shell prompt.
func screenTailText(screen string, max int) string {
	lines := strings.Split(strings.ReplaceAll(screen, "\r", ""), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		l := strings.TrimRight(lines[i], " \t")
		if strings.TrimSpace(l) == "" {
			continue
		}
		return tailBytes(l, max)
	}
	return ""
}

// tailBytes keeps the last max bytes of s, cut at a rune boundary and marked.
func tailBytes(s string, max int) string {
	if max <= 0 || len(s) <= max {
		return s
	}
	cut := len(s) - max
	for cut < len(s) && s[cut]&0xC0 == 0x80 {
		cut++
	}
	return "…" + s[cut:]
}

// terminalContextBlock renders what the active terminal shows as one prompt
// block: its last lines as text, bounded from the tail because the newest
// output is what a turn reads. Text, not History: History carries the VT
// escape sequences a program wrote, and is empty while an alternate-screen
// program runs.
func terminalContextBlock(term *terminal.Terminal, lines int) string {
	text := ai.TruncateTail(lastTerminalLines(term.Text(), lines), ai.MaxTerminalBytes)
	if text == "" {
		return ""
	}
	return "## 最近终端输出（最后 " + fmt.Sprint(lines) + " 行）\n```text\n" + text + "\n```"
}

// redactSecrets replaces every known literal secret before context leaves the
// process. It is deliberately case-sensitive: passwords are.
func redactSecrets(text string, secrets []string) string {
	for _, secret := range secrets {
		if secret == "" {
			continue
		}
		text = strings.ReplaceAll(text, secret, "***")
	}
	return text
}

// lastTerminalLines returns at most n lines from the end of a terminal buffer.
func lastTerminalLines(s string, n int) string {
	if n <= 0 {
		n = 50
	}
	s = strings.TrimRight(s, "\n")
	if s == "" {
		return ""
	}
	lines := strings.Split(s, "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}
