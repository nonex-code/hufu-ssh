package gui

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/go-gocel/gocel/model"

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

// aiPanelMsgText is the prose of one panel message, for the assertions below.
func aiPanelMsgText(m aiPanelMsg) string {
	var b strings.Builder
	for _, part := range m.parts {
		if part.kind == "text" {
			b.WriteString(part.text)
		}
	}
	return b.String()
}

// issue #15: a failed turn is reported as a frame of its own —
// internal/ai/session.go sends FrameDelta{Err: err} with no Done and no text,
// and the Done frame that follows carries no error. The panel only looked at
// delta.Err inside the Done branch, where it is never set, so a turn the panel
// started that failed showed nothing and left the panel streaming.
func TestAIPanelShowsAFailedTurn(t *testing.T) {
	turn := func() (*App, *aiPanelState, int) {
		a := readyApp(demoHosts...)
		a.aiPanel.open = true
		a.aiEng = &ai.Engine{}
		p := &a.aiPanel
		p.sessionID = "s1"
		p.messages = []aiPanelMsg{
			{role: "user", text: "看看磁盘", done: true},
			{role: "ai"},
		}
		p.streaming = true
		return a, p, len(p.messages) - 1
	}
	snap := []*model.Message{{Role: "user", Content: "看看磁盘"}}

	// 1) An error frame on its own, with no Done frame after it: the error is
	// on the message and the turn ends, so the panel is not left streaming.
	a, p, idx := turn()
	aiPanelDelta(p, idx, "s1", ai.FrameDelta{Err: errors.New("upstream 502")}, nil, nil)
	if got := aiPanelMsgText(p.messages[idx]); !strings.Contains(got, "❌ upstream 502") {
		t.Fatalf("the error frame did not reach the message: %q", got)
	}
	if !p.messages[idx].done {
		t.Fatal("a failed turn left its message unfinished")
	}
	if p.streaming || p.activeSession != nil {
		t.Fatalf("a failed turn left the panel streaming (streaming=%v session=%v)", p.streaming, p.activeSession)
	}
	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()
	if !tt.HasText("❌ upstream 502") {
		t.Fatalf("the failed turn is not on screen: %v", tt.Texts())
	}

	// 2) Error frame then the Done frame (the order a real turn sends): the
	// error shows once, and the transcript of the turn is adopted as usual.
	a, p, idx = turn()
	aiPanelDelta(p, idx, "s1", ai.FrameDelta{Err: errors.New("upstream 502")}, nil, nil)
	aiPanelDelta(p, idx, "s1", ai.FrameDelta{Done: true}, snap, nil)
	if got := aiPanelMsgText(p.messages[idx]); strings.Count(got, "❌ upstream 502") != 1 {
		t.Fatalf("the error must appear once, got %q", got)
	}
	if len(p.transcript) != 1 || p.transcript[0].Content != "看看磁盘" {
		t.Fatalf("the Done frame did not adopt the transcript: %+v", p.transcript)
	}
	if p.streaming || !p.messages[idx].done {
		t.Fatalf("after Err then Done: streaming=%v done=%v", p.streaming, p.messages[idx].done)
	}

	// 3) Text frames still stream into the message, and a Done frame for a
	// conversation the user has already left does not overwrite the one on
	// screen.
	a, p, idx = turn()
	aiPanelDelta(p, idx, "s1", ai.FrameDelta{AppendText: "先看一下磁盘"}, nil, nil)
	if got := aiPanelMsgText(p.messages[idx]); got != "先看一下磁盘" {
		t.Fatalf("text frame = %q", got)
	}
	if p.messages[idx].done || !p.streaming {
		t.Fatalf("a text frame ended the turn: done=%v streaming=%v", p.messages[idx].done, p.streaming)
	}
	p.sessionID = "s2"
	aiPanelDelta(p, idx, "s1", ai.FrameDelta{Done: true}, snap, nil)
	if p.transcript != nil {
		t.Fatalf("a Done frame for another conversation overwrote the transcript: %+v", p.transcript)
	}

	// 4) An older message's failure does not unlock the turn on screen, and an
	// index past the list (the conversation was replaced while the turn ran)
	// is dropped instead of panicking.
	a, p, _ = turn()
	p.messages = []aiPanelMsg{
		{role: "user", text: "旧问题", done: true},
		{role: "ai"},
		{role: "user", text: "新问题", done: true},
		{role: "ai"},
	}
	p.streaming = true
	aiPanelDelta(p, 1, "s1", ai.FrameDelta{Err: errors.New("old turn failed")}, nil, nil)
	if got := aiPanelMsgText(p.messages[1]); !strings.Contains(got, "❌ old turn failed") {
		t.Fatalf("the older message did not get its error: %q", got)
	}
	if !p.streaming || p.messages[3].done {
		t.Fatalf("an older turn's error ended the turn on screen (streaming=%v done=%v)", p.streaming, p.messages[3].done)
	}
	aiPanelDelta(p, 99, "s1", ai.FrameDelta{Err: errors.New("late")}, nil, nil)
	if len(p.messages) != 4 || !p.streaming {
		t.Fatalf("a frame past the list changed the panel: %d messages, streaming=%v", len(p.messages), p.streaming)
	}
}
