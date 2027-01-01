package ai

import (
	"strings"
	"testing"
)

func TestTruncateContextKeepsRunes(t *testing.T) {
	in := strings.Repeat("汉", 20)
	got := TruncateContext(in, 25)
	if !strings.HasSuffix(got, "上下文已截断）") {
		t.Fatalf("missing marker: %q", got)
	}
	if strings.Contains(got, "\ufffd") {
		t.Fatalf("split a rune: %q", got)
	}
}

func TestSessionTurnPromptIncludesContext(t *testing.T) {
	s := &Session{
		systemPrompt: "base",
		ctxProvider:  func() string { return "host: prod" },
	}
	got := s.turnPrompt()
	if !strings.Contains(got, "base") || !strings.Contains(got, "当前上下文") || !strings.Contains(got, "host: prod") {
		t.Fatalf("prompt = %q", got)
	}
}

// A blown context must lose the low-priority blocks whole (and say so), not
// have the tail cut off whichever block happened to be appended last; and what
// ContextBudget returns must survive the session's own fuse untouched.
//
// Every block the window supplies is named by the share table now (the old
// "## 最近终端输出" entry went with include_recent_output), so the budget only
// runs out once unnamed blocks — the smallest share and the lowest priority —
// pile up. Those are the ones dropped, whole, and the named blocks keep the
// order they were passed in.
func TestContextBudgetDropsLowPriority(t *testing.T) {
	huge := func(head string) string { return head + "\n" + strings.Repeat("x", 5000) }
	blocks := []string{
		huge("## 活跃主机"),
		huge("## 当前终端状态"),
		huge("## 最近一次命令"),
		huge("## 健康摘要"),
	}
	for i := 0; i < 6; i++ {
		blocks = append(blocks, huge("## 一次未知的块"))
	}
	got := ContextBudget(blocks...)
	for _, want := range []string{"## 活跃主机", "## 当前终端状态", "## 最近一次命令", "## 健康摘要"} {
		if !strings.Contains(got, want) {
			t.Fatalf("%s was dropped although it is a named block: %d bytes", want, len(got))
		}
	}
	if strings.Count(got, "## 一次未知的块") >= 6 {
		t.Fatal("no unnamed block was dropped although the budget was blown")
	}
	if len(got) > MaxContextBytes-2048 {
		t.Fatalf("budget = %d bytes, over MaxContextBytes-2048 = %d", len(got), MaxContextBytes-2048)
	}
	if !strings.HasSuffix(got, contextOmitMark) {
		t.Fatalf("the drop was not marked: %q", got)
	}
	// The blocks that were kept stay in the order they were passed in.
	if a, b := strings.Index(got, "## 当前终端状态"), strings.Index(got, "## 最近一次命令"); a < 0 || b < 0 || a > b {
		t.Fatalf("kept blocks are out of order or missing: %d, %d", a, b)
	}
	if a, b := strings.Index(got, "## 最近一次命令"), strings.Index(got, "## 健康摘要"); a < 0 || b < 0 || a > b {
		t.Fatalf("kept blocks are out of order or missing: %d, %d", a, b)
	}
	joined := JoinContext("base", "## 当前上下文\n"+got)
	if TruncateContext(joined, MaxContextBytes) != joined {
		t.Fatal("turnPrompt's TruncateContext fired: the reserve was not kept")
	}
}

// The share table no longer knows the "## 最近终端输出" block that
// include_recent_output used to render: nothing produces that heading any
// more, and a block that still carried it would be cut to the unknown block's
// small share instead of being handed the old 8 KB one.
func TestContextBudgetHasNoTerminalOutputShare(t *testing.T) {
	for _, s := range contextShares {
		if strings.Contains(s.heading, "最近终端输出") {
			t.Fatalf("stale share in the table: %+v", s)
		}
	}
	old := "## 最近终端输出（最后 50 行）\n" + strings.Repeat("x", 9000)
	if got := ContextBudget(old); len(got) > contextOtherShare {
		t.Fatalf("the removed heading kept a big share: %d bytes, want at most %d", len(got), contextOtherShare)
	}
}

// Blocks that fit are passed through as they were, in the order they came in,
// with no omission marker; a block the share table does not name is the first
// one to go when the budget is blown.
func TestContextBudgetKeepsFittingBlocks(t *testing.T) {
	host, health := "## 活跃主机\nalias: prod", "## 健康摘要\nok"
	if got, want := ContextBudget(host, health), JoinContext(host, health); got != want {
		t.Fatalf("budget = %q, want %q", got, want)
	}
	if got := ContextBudget(health, host); got != JoinContext(health, host) {
		t.Fatalf("the given order was not kept: %q", got)
	}
	got := ContextBudget(
		"## 活跃主机\n"+strings.Repeat("h", 4000),
		"## 一次未知的块\n"+strings.Repeat("u", 20000),
		"## 健康摘要\nalive",
	)
	if !strings.Contains(got, "## 活跃主机") || !strings.Contains(got, "## 健康摘要") {
		t.Fatalf("named blocks were dropped: %q", got)
	}
	// A block the table does not name spends the smallest share and cannot
	// push a named block out.
	if i, n := strings.Index(got, "未知的块"), strings.Count(got, "u"); i < 0 || n > contextOtherShare {
		t.Fatalf("an unnamed block was not bounded to its share: %d bytes in %q", n, got)
	}
	if len(got) > MaxContextBytes-2048 {
		t.Fatalf("budget = %d bytes, over MaxContextBytes-2048", len(got))
	}
}
