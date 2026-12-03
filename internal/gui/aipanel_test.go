package gui

import (
	"strings"
	"testing"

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
				aiPanelMsg{role: "ai", text: strings.Repeat("答 ", 200), done: true},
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
			aiPanelMsg{role: "ai", text: strings.Repeat("答 ", 200), done: true},
		)
	}
	tt := ui.NewTester(a.view, w, h)

	// The header's text sits 12 DIPs into the panel; the divider is the DIP
	// just left of the panel.
	head, ok := tt.Find("🤖 Copilot")
	if !ok {
		t.Fatal("the panel header is missing")
	}
	divider, y := head.X-12.5, float32(h)/2
	before := a.aiPanel.mainShare

	tt.Press(divider, y)
	tt.Move(divider-200, y)
	tt.Release(divider-200, y)

	if a.aiPanel.mainShare >= before {
		t.Fatalf("dragging left did not widen the panel: main share %v → %v", before, a.aiPanel.mainShare)
	}
	moved, _ := tt.Find("🤖 Copilot")
	if moved.X > head.X-100 {
		t.Fatalf("the panel did not follow the divider: x %v → %v", head.X, moved.X)
	}

	// The input row is still where it was: on the panel's bottom edge.
	send, ok := tt.Find("发送")
	if !ok {
		t.Fatal("send button not found")
	}
	if send.Y+controlH > h {
		t.Fatalf("the input row fell off the window after the drag: %v (h=%d)", send, h)
	}
}
