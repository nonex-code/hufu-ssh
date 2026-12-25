package gui

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/egoist/mygo/plugins/terminal"

	"github.com/nonex-code/hufu-ssh/internal/ai"
)

// aiContextText is the dynamic context handed to the model on every turn. It
// reads only what the user chose to expose in ai.context.*, then scrubs every
// literal secret before the text leaves this process.
func (a *App) aiContextText() string {
	if a.ag == nil || a.aiEng == nil {
		return ""
	}
	cfg := a.ag.Config()
	if cfg.AI == nil {
		return ""
	}
	aiCfg := cfg.AI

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
				if dir := tb.term.Dir(); dir != "" {
					fmt.Fprintf(&b, "cwd: %s\n", dir)
				}
			}
		}
		blocks = append(blocks, "## 活跃主机\n"+b.String())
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

	text := ai.JoinContext(blocks...)
	return ai.TruncateContext(redactSecrets(text, cfg.Secrets()), ai.MaxContextBytes)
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
