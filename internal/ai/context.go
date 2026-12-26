package ai

import (
	"sort"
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

// Byte shares for the dynamic context blocks, in priority order: a block may
// grow to its share, and when the shares do not all fit, the blocks further
// down the table are dropped whole. The table is a constant, not a setting:
// the blocks hold the same facts for every user, and what it buys is that one
// long block can only spend its own share — cutting the tail off the joined
// text used to throw away the health summary and the last command instead.
const (
	contextHostShare  = 4096
	contextStateShare = 1024
	// The terminal block carries MaxTerminalBytes of output (terminalContextBlock
	// cuts it there); its share adds the heading and the code fence around it.
	contextTerminalShare = MaxTerminalBytes + 256
	contextLastCmdShare  = 2048
	contextHealthShare   = 2048
	// contextOtherShare is the share of a block the table does not name: it
	// gets a small share and the lowest priority, so an unknown block can
	// never push a known one out.
	contextOtherShare = 1024
	// promptReserve is the room kept inside MaxContextBytes for the
	// "## 当前上下文" heading turnPrompt puts in front of the blocks and for
	// the session-level TruncateContext: with the reserve held back, that
	// truncation is a fuse that never fires instead of the thing that decides
	// what the model reads.
	promptReserve = 2048
	// contextOmitMark is what a dropped block leaves behind.
	contextOmitMark = "…（低优先级上下文已省略）"
)

// contextShares names the blocks the window supplies, highest priority first.
// The heading is matched by prefix: the terminal block carries a suffix
// naming how many lines it holds. Compared with the order plan-10 §2.3 e
// lists, the 1 KB state block sits ahead of the 8 KB output block: it is the
// cheapest block to keep and the one a write decision needs.
var contextShares = []struct {
	heading string
	share   int
}{
	{"## 活跃主机", contextHostShare},
	{"## 当前终端状态", contextStateShare},
	{"## 最近终端输出", contextTerminalShare},
	{"## 最近一次命令", contextLastCmdShare},
	{"## 健康摘要", contextHealthShare},
}

// ContextBudget joins the blocks within MaxContextBytes, dropping the
// low-priority ones whole instead of cutting the tail off whatever came last.
// Blocks keep the order they were passed in.
func ContextBudget(blocks ...string) string {
	type block struct {
		text string
		prio int
	}
	items := make([]block, 0, len(blocks))
	for _, b := range blocks {
		b = strings.TrimSpace(b)
		if b == "" {
			continue
		}
		share, prio := contextBlockShare(b)
		// A block that outgrows its share is cut inside its own share, so
		// the blocks below it still get theirs.
		items = append(items, block{text: fitContextBlock(b, share), prio: prio})
	}

	// The omission marker is part of the budget, so marking a drop cannot be
	// what pushes the result over.
	limit := MaxContextBytes - promptReserve - len(contextOmitMark) - 2
	order := make([]int, len(items))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(x, y int) bool { return items[order[x]].prio < items[order[y]].prio })

	kept := make([]bool, len(items))
	used, dropped := 0, false
	for _, i := range order {
		need := len(items[i].text)
		if used > 0 {
			need += 2 // the blank line between blocks
		}
		if used+need > limit {
			dropped = true
			continue
		}
		kept[i] = true
		used += need
	}

	out := make([]string, 0, len(items))
	for i, it := range items {
		if kept[i] {
			out = append(out, it.text)
		}
	}
	res := strings.Join(out, "\n\n")
	if dropped {
		if res != "" {
			res += "\n\n"
		}
		res += contextOmitMark
	}
	return res
}

// contextBlockShare reads a block's share and its priority from its own
// heading. A block the table does not name gets the smallest share and the
// lowest priority.
func contextBlockShare(block string) (share, prio int) {
	head := block
	if i := strings.IndexByte(head, '\n'); i >= 0 {
		head = head[:i]
	}
	for i, s := range contextShares {
		if strings.HasPrefix(head, s.heading) {
			return s.share, i
		}
	}
	return contextOtherShare, len(contextShares)
}

// fitContextBlock keeps one block within max bytes, the cut marker included.
func fitContextBlock(s string, max int) string {
	if len(s) <= max {
		return s
	}
	// TruncateContext appends its own marker after the cut, so the marker's
	// length comes off the budget before it is passed on.
	const marker = "\n…（上下文已截断）"
	if max <= len(marker) {
		return ""
	}
	return TruncateContext(s, max-len(marker))
}
