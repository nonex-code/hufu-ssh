package gui

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo"
)

func TestValidPosition(t *testing.T) {
	cases := []struct {
		x, y int
		want bool
	}{
		{0, 0, true},            // centered
		{120, 80, true},         // ordinary
		{-1920, 0, true},        // monitor left of the primary one
		{-32000, -32000, false}, // a minimized window on Windows
		{32000, 0, false},
		{0, 32000, false},
	}
	for _, c := range cases {
		if got := validPosition(c.x, c.y); got != c.want {
			t.Errorf("validPosition(%d, %d) = %v, want %v", c.x, c.y, got, c.want)
		}
	}
}

func TestLoadWindowStateDropsMinimizedCorner(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gui.json")
	if err := os.WriteFile(path, []byte(`{"width":1200,"height":760,"x":-32000,"y":-32000}`), 0o600); err != nil {
		t.Fatal(err)
	}
	st := loadWindowState(path)
	if st.X != 0 || st.Y != 0 {
		t.Fatalf("corner = (%d, %d), want it centered at (0, 0)", st.X, st.Y)
	}
	if st.Width != 1200 || st.Height != 760 {
		t.Fatalf("size = %dx%d, want the saved 1200x760", st.Width, st.Height)
	}
}

func TestRestorePosition(t *testing.T) {
	displays := []mygo.Display{
		{Bounds: mygo.Rectangle{X: 0, Y: 0, Width: 1920, Height: 1080}},
		{Bounds: mygo.Rectangle{X: -1280, Y: 0, Width: 1280, Height: 1024}},
	}

	// A corner some display still covers is kept as it is.
	if x, y := restorePosition(100, 200, displays); x != 100 || y != 200 {
		t.Fatalf("on-screen corner = (%d, %d), want (100, 200)", x, y)
	}
	if x, y := restorePosition(-1000, 300, displays); x != -1000 || y != 300 {
		t.Fatalf("second display corner = (%d, %d), want (-1000, 300)", x, y)
	}

	// An unplugged monitor, or no displays at all, centers the window.
	if x, y := restorePosition(4000, 200, displays); x != 0 || y != 0 {
		t.Fatalf("gone display corner = (%d, %d), want (0, 0)", x, y)
	}
	if x, y := restorePosition(100, 200, nil); x != 0 || y != 0 {
		t.Fatalf("no displays corner = (%d, %d), want (0, 0)", x, y)
	}

	// (0, 0) is how mygo asks for a centered window.
	if x, y := restorePosition(0, 0, displays); x != 0 || y != 0 {
		t.Fatalf("centered corner = (%d, %d), want (0, 0)", x, y)
	}
}
