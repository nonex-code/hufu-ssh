package gui

import (
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/ai"
)

// TestAIPanelKeepsInputVisible renders the whole window with the assistant
// panel open and a long conversation, and checks the input row stays where
// it is: the message list scrolls, it must not push the input off the window.
func TestAIPanelKeepsInputVisible(t *testing.T) {
	const w, h = 420, 700

	// Where the send button sits with no messages: the input row rests at the
	// bottom of the panel, under the tab strip.
	empty := readyApp(demoHosts...)
	empty.aiPanel.open = true
	empty.aiEng = &ai.Engine{}
	want, ok := ui.NewTester(empty.view, w, h).Find("发送")
	if !ok {
		t.Fatal("send button not found")
	}
	if want.Y > h-controlH {
		t.Fatalf("the input row is already off the window at %v (h=%d)", want, h)
	}

	for _, n := range []int{1, 3, 20} {
		a := readyApp(demoHosts...)
		a.aiPanel.open = true
		a.aiEng = &ai.Engine{}
		for i := 0; i < n; i++ {
			a.aiPanel.messages = append(a.aiPanel.messages,
				aiPanelMsg{role: "user", text: strings.Repeat("问 ", 30), done: true},
				aiPanelMsg{role: "ai", done: true, parts: []aiPanelPart{{kind: "text", text: strings.Repeat("答 ", 200)}}},
			)
		}
		tt := ui.NewTester(a.view, w, h)
		got, ok := tt.Find("发送")
		if !ok {
			t.Fatalf("%d messages: no send button", n)
		}
		if got.Y != want.Y {
			t.Fatalf("%d messages: the input row moved from y=%v to y=%v", n, want.Y, got.Y)
		}
	}
}

// TestAIPanelSplitDrags drags the divider between the main area and the panel:
// the panel widens, and the input row stays inside the window before and after.
func TestAIPanelSplitDrags(t *testing.T) {
	const w, h = 1200, 800

	a := readyApp(demoHosts...)
	a.aiPanel.open = true
	a.aiEng = &ai.Engine{}
	for i := 0; i < 5; i++ {
		a.aiPanel.messages = append(a.aiPanel.messages,
			aiPanelMsg{role: "user", text: strings.Repeat("问 ", 30), done: true},
			aiPanelMsg{role: "ai", done: true, parts: []aiPanelPart{{kind: "text", text: strings.Repeat("答 ", 200)}}},
		)
	}
	tt := ui.NewTester(a.view, w, h)

	// The divider sits where the main pane's share ends.
	before := a.aiPanel.mainShare
	divider, y := float32(w)*before/100, float32(h)/2
	headBefore, ok := tt.Find("对话")
	if !ok {
		t.Fatal("the panel header is missing")
	}

	tt.Press(divider, y)
	tt.Move(divider-200, y)
	tt.Release(divider-200, y)

	if a.aiPanel.mainShare >= before {
		t.Fatalf("dragging left did not widen the panel: main share %v → %v", before, a.aiPanel.mainShare)
	}
	headAfter, ok := tt.Find("对话")
	if !ok {
		t.Fatal("the panel header disappeared after the drag")
	}
	if headAfter.X >= headBefore.X {
		t.Fatalf("the panel did not follow the divider: x %v → %v", headBefore.X, headAfter.X)
	}

	// The input row is still where it was: on the panel's bottom edge.
	send, ok := tt.Find("发送")
	if !ok {
		t.Fatal("send button disappeared after the drag")
	}
	if send.Y+controlH > h {
		t.Fatalf("the input row fell off the window after the drag: %v (h=%d)", send, h)
	}
}

// TestAIPanelFoldsAndKeepsPartOrder pins the two rules of the message view:
// thinking, prose, tools and events render in the order they arrived, and the
// noisy parts start folded.
func TestAIPanelFoldsAndKeepsPartOrder(t *testing.T) {
	a := readyApp(demoHosts...)
	a.aiPanel.open = true
	a.aiEng = &ai.Engine{}
	a.aiPanel.messages = []aiPanelMsg{
		{role: "user", text: "检查磁盘", done: true},
		{role: "ai", done: true, parts: []aiPanelPart{
			{kind: "reasoning", text: "先确认主机，再执行 df。"},
			{kind: "text", text: "我来检查磁盘。"},
			{kind: "tools", tools: []aiToolCard{{
				id: "call_1", name: "ssh_exec", args: `{"host":"dev"}`, status: "done",
				result: "/dev/sda1 42%", duration: "12ms",
			}}},
			{kind: "text", text: "检查完成：根分区使用 42%。"},
			{kind: "events", events: []aiPanelEvent{{Kind: "notice", Text: "backup · complete"}}},
		}},
	}
	tt := ui.NewTester(a.view, 1200, 1000)

	if tt.HasText("先确认主机") {
		t.Fatal("reasoning must start folded")
	}
	if tt.HasText(`{"host":"dev"}`) || tt.HasText("/dev/sda1 42%") {
		t.Fatal("tool details must start folded")
	}
	if tt.HasText("backup · complete") {
		t.Fatal("events must start folded")
	}

	reason, ok := tt.Find("思考过程")
	if !ok {
		t.Fatal("reasoning header missing")
	}
	first, ok := tt.Find("我来检查磁盘。")
	if !ok {
		t.Fatal("first prose part missing")
	}
	tools, ok := tt.Find("工具调用 · 1")
	if !ok {
		t.Fatal("tools header missing")
	}
	second, ok := tt.Find("检查完成：根分区使用 42%。")
	if !ok {
		t.Fatal("second prose part missing")
	}
	events, ok := tt.Find("其他事件 · 1")
	if !ok {
		t.Fatal("events header missing")
	}
	if !(reason.Y < first.Y && first.Y < tools.Y && tools.Y < second.Y && second.Y < events.Y) {
		t.Fatalf("parts out of order: reason=%v first=%v tools=%v second=%v events=%v",
			reason.Y, first.Y, tools.Y, second.Y, events.Y)
	}

	if err := tt.Click("思考过程"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	if !tt.HasText("先确认主机") {
		t.Fatal("reasoning did not expand")
	}

	if err := tt.Click("工具调用 · 1"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	if !tt.HasText("ssh_exec") {
		t.Fatal("tool group did not expand")
	}
	if tt.HasText(`{"host":"dev"}`) {
		t.Fatal("tool card must stay folded inside the group")
	}

	if err := tt.Click("ssh_exec"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	if !tt.HasText(`{"host":"dev"}`) || !tt.HasText("/dev/sda1 42%") {
		t.Fatal("tool details did not expand")
	}
}
