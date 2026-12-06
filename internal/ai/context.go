package ai

import (
	"strings"
)

// ContextProvider returns the dynamic part of the system prompt: the active
// host, recent terminal output, the last command and a health summary. The
// window supplies it so the ai package stays independent of the GUI.
type ContextProvider func() string

// MaxContextBytes bounds one turn's dynamic context. A long terminal history
// must not crowd out the conversation or the tool schemas.
const MaxContextBytes = 16000

// TruncateContext keeps s within max bytes, cutting at a rune boundary and
// marking the loss so the model does not mistake a clipped line for the end.
func TruncateContext(s string, max int) string {
	if max <= 0 {
		max = MaxContextBytes
	}
	if len(s) <= max {
		return s
	}
	cut := max
	for cut > 0 && !utf8Start(s[cut]) {
		cut--
	}
	return strings.TrimRight(s[:cut], "\n") + "\n…（上下文已截断）"
}

func utf8Start(b byte) bool { return b&0xC0 != 0x80 }

// MaxTerminalBytes bounds the terminal block on its own, as a share of the
// whole: the block must not crowd out the host details before it or the last
// command and health summary after it, while still carrying a screenful or
// two of output.
const MaxTerminalBytes = MaxContextBytes / 2

// TruncateTail keeps the last max bytes of s, cutting at a rune boundary and
// marking the loss at the head. Recent terminal output is what a turn reads,
// so a cut must drop the oldest lines, not the newest.
func TruncateTail(s string, max int) string {
	if max <= 0 {
		max = MaxContextBytes
	}
	if len(s) <= max {
		return s
	}
	cut := len(s) - max
	for cut < len(s) && !utf8Start(s[cut]) {
		cut++
	}
	return "…（较早内容已截断）\n" + strings.TrimLeft(s[cut:], "\n")
}

// Section renders one named block, skipping it when the body is empty.
func contextSection(name, body string) string {
	body = strings.TrimSpace(body)
	if body == "" {
		return ""
	}
	return "## " + name + "\n" + body
}

// JoinContext joins non-empty blocks with a blank line.
func JoinContext(blocks ...string) string {
	out := make([]string, 0, len(blocks))
	for _, b := range blocks {
		if strings.TrimSpace(b) != "" {
			out = append(out, strings.TrimSpace(b))
		}
	}
	return strings.Join(out, "\n\n")
}
