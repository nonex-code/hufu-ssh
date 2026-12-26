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

func TestTruncateTailKeepsTheNewest(t *testing.T) {
	in := strings.Repeat("汉", 20)
	got := TruncateTail(in, 25)
	if !strings.HasPrefix(got, "…（较早内容已截断）\n") {
		t.Fatalf("missing marker: %q", got)
	}
	if strings.Contains(got, "\ufffd") {
		t.Fatalf("split a rune: %q", got)
	}
	if !strings.HasSuffix(got, "汉") {
		t.Fatalf("the newest bytes were dropped: %q", got)
	}
	if short := TruncateTail("abc", 100); short != "abc" {
		t.Fatalf("input within the budget changed: %q", short)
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
func TestContextBudgetDropsLowPriority(t *testing.T) {
	huge := func(head string) string { return head + "\n" + strings.Repeat("x", 5000) }
	got := ContextBudget(
		huge("## 活跃主机"),
		huge("## 当前终端状态"),
		huge("## 最近终端输出（最后 50 行）"),
		huge("## 最近一次命令"),
		huge("## 健康摘要"),
	)
	if !strings.Contains(got, "## 活跃主机") {
		t.Fatal("the highest-priority block was dropped")
	}
	if strings.Contains(got, "## 健康摘要") {
		t.Fatalf("the lowest-priority block survived a blown budget")
	}
	if len(got) > MaxContextBytes-2048 {
		t.Fatalf("budget = %d bytes, over MaxContextBytes-2048 = %d", len(got), MaxContextBytes-2048)
	}
	if !strings.HasSuffix(got, contextOmitMark) {
		t.Fatalf("the drop was not marked: %q", got)
	}
	// The blocks that were kept stay in the order they were passed in.
	if a, b := strings.Index(got, "## 当前终端状态"), strings.Index(got, "## 最近终端输出"); a < 0 || b < 0 || a > b {
		t.Fatalf("kept blocks are out of order or missing: %d, %d", a, b)
	}
	joined := JoinContext("base", "## 当前上下文\n"+got)
	if TruncateContext(joined, MaxContextBytes) != joined {
		t.Fatal("turnPrompt's TruncateContext fired: the reserve was not kept")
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
