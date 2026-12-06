package gui

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// The on-demand agent draws two windows without the main App: the password
// prompt and the approval dialog. Rendering them proves they fit and are not
// blank, the same way the rest of the UI is tested.
func TestAutoPromptViewRenders(t *testing.T) {
	for _, create := range []bool{false, true} {
		u := &autoUI{prompt: &promptState{create: create, done: make(chan promptAnswer, 1)}}
		tt := ui.NewTesterWith(func(c *ui.Context) { u.promptView(c) }, 460, 280, ui.TesterOptions{})
		img := tt.Image()
		if img == nil {
			t.Fatal("no image")
		}
		if got := distinctColors(img.Pix, 4096); got < 3 {
			t.Fatalf("create=%v: the frame looks blank (%d colours)", create, got)
		}
	}
}

// The agent's own prompt scrolls its details too: a long command must not put
// the buttons out of reach.
func TestAutoApprovalLongCommandKeepsButtonsClickable(t *testing.T) {
	u := &autoUI{pending: []proto.Approval{{
		ID:       "a1",
		Op:       proto.OpExec,
		Host:     "prod",
		Command:  strings.Repeat("echo hello world && ", 40),
		Elevated: true,
		TimeoutS: 120,
	}}}
	tt := ui.NewTesterWith(u.approvalView, 560, 360, ui.TesterOptions{})

	for _, label := range []string{"允许一次", "拒绝"} {
		r, ok := tt.Find(label)
		if !ok || r.Y+r.H > 360 || r.W == 0 || r.H == 0 {
			t.Fatalf("%q is not inside the window: %+v (found=%v)", label, r, ok)
		}
	}
	if err := tt.Click("允许一次"); err != nil {
		t.Fatalf("allow button unreachable: %v", err)
	}
	tt.Frame()

	u.mu.Lock()
	left := len(u.pending)
	u.mu.Unlock()
	if left != 0 {
		t.Fatalf("pending not cleared: %d left", left)
	}
}

func TestAutoApprovalViewRenders(t *testing.T) {
	u := &autoUI{pending: []proto.Approval{{
		ID:       "a1",
		Op:       proto.OpExec,
		Host:     "prod",
		Command:  "systemctl restart api",
		Elevated: true,
		TimeoutS: 120,
	}}}
	tt := ui.NewTesterWith(u.approvalView, 560, 360, ui.TesterOptions{})
	img := tt.Image()
	if img == nil {
		t.Fatal("no image")
	}
	if got := distinctColors(img.Pix, 4096); got < 3 {
		t.Fatalf("the frame looks blank (%d colours)", got)
	}
}
