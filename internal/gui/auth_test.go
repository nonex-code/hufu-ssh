package gui

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestMFAViewRenders(t *testing.T) {
	a := &App{mfaReq: &mfaRequest{
		host:        "prod",
		name:        "keyboard-interactive",
		instruction: "Enter your one-time code",
		questions:   []string{"Verification code: "},
		echos:       []bool{false},
		answers:     make([]string, 1),
		done:        make(chan mfaResult, 1),
	}}
	tt := ui.NewTesterWith(a.mfaView, 460, 300, ui.TesterOptions{})
	img := tt.Image()
	if img == nil {
		t.Fatal("no image")
	}
	if got := distinctColors(img.Pix, 4096); got < 3 {
		t.Fatalf("the MFA frame looks blank (%d colours)", got)
	}
}

func TestMFASettleIsIdempotent(t *testing.T) {
	req := &mfaRequest{done: make(chan mfaResult, 1)}
	req.settle([]string{"123456"}, nil)
	req.settle([]string{"different"}, nil)
	if len(req.done) != 1 {
		t.Fatalf("settle sent %d results", len(req.done))
	}
	got := <-req.done
	if len(got.answers) != 1 || got.answers[0] != "123456" {
		t.Fatalf("first answer won = %v", got.answers)
	}
}
