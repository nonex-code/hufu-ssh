package gui

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/xfer"
)

func TestRemotePickerChoosesAndCancels(t *testing.T) {
	a := readyApp(demoHosts...)
	entries := []xfer.FileInfo{
		{Name: "a.txt", Size: 10},
		{Name: "logs", IsDir: true},
	}
	req := &pickRequest{cwd: "/srv/app", entries: entries, done: make(chan string, 1)}
	a.pickReq = req
	tt := ui.NewTester(a.pickView, 520, 420)
	for _, want := range []string{"/srv/app", "a.txt  10 B", "logs/"} {
		if !tt.HasText(want) {
			t.Fatalf("picker missing %q: %v", want, tt.Texts())
		}
	}
	if err := tt.Click("logs/"); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-req.done:
		if got != "logs" {
			t.Fatalf("picked %q, want logs", got)
		}
	case <-time.After(time.Second):
		t.Fatal("clicking a row answered nothing")
	}
	if a.pickReq != nil {
		t.Error("the request was not cleared after picking")
	}

	// An empty directory says so, and 取消 answers with nothing.
	req2 := &pickRequest{cwd: "/srv/empty", entries: nil, done: make(chan string, 1)}
	a.pickReq = req2
	tt = ui.NewTester(a.pickView, 520, 420)
	if !tt.HasText("（空目录）") {
		t.Fatalf("empty directory not reported: %v", tt.Texts())
	}
	if err := tt.Click("取消"); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-req2.done:
		if got != "" {
			t.Fatalf("cancel answered %q", got)
		}
	case <-time.After(time.Second):
		t.Fatal("cancelling answered nothing")
	}
}
