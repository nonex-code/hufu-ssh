package gui

import (
	"os"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

// One button constructor (audit P2-3): every panel's button helper is a thin
// wrapper over ctButton / ctButtonOn / ctButtonAt, and a destructive action has
// one look — ctButtonDanger at full height, ctButtonRowDanger in a row.

// buttonHelperWants is the button helper each panel had, and what it must be a
// wrapper over now. stripButton (the menu row's icon control) and textButton
// (a pane toolbar's flat text control) are outside the four inline states and
// keep their own shape; a destructive toolbar action still uses the danger one.
var buttonHelperWants = map[string]string{
	"systemDangerButton":  "ctButton(",
	"opsButton":           "ctButton(",
	"opsPrimary":          "ctButton(",
	"opsRowAction":        "ctButtonAt(",
	"serversActionButton": "ctButtonAt(",
	"serversRowButton":    "ctButtonOn(",
	"serverPanelButton":   "ctButton(",
}

// funcBody returns the source of the named function, from its signature to the
// closing brace at column 0.
func funcBody(t *testing.T, src, name string) string {
	t.Helper()
	i := strings.Index(src, "func "+name+"(")
	if i < 0 {
		i = strings.Index(src, ") "+name+"(")
	}
	if i < 0 {
		t.Fatalf("no function %s in the source", name)
	}
	body := src[i:]
	if j := strings.Index(body, "\n}\n"); j >= 0 {
		return body[:j]
	}
	return body
}

// TestButtonHelpersAreWrappersOverCtButton: the five constructors the audit
// found are wrappers over the one button constructor now.
func TestButtonHelpersAreWrappersOverCtButton(t *testing.T) {
	files := []string{"system.go", "ops_view.go", "servers_ui.go", "servers.go"}
	var src strings.Builder
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatalf("read %s: %v", f, err)
		}
		src.Write(b)
	}
	all := src.String()
	for name, want := range buttonHelperWants {
		body := funcBody(t, all, name)
		if !strings.Contains(body, want) {
			t.Errorf("%s does not go through %s:\n%s", name, want, body)
		}
		// A wrapper is short: the look lives in ctButton, not in the helper.
		if n := strings.Count(body, "\n"); n > 12 {
			t.Errorf("%s is %d lines long: it still draws its own button instead of delegating", name, n)
		}
	}
}

// TestOneDangerLookInSource: no panel paints a danger button by hand any more —
// the danger edge / the danger-tinted ground are only inside ctButtonAt, and
// the bare "ButtonBase with a danger label" draws are gone.
func TestOneDangerLookInSource(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read the package directory: %v", err)
	}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") || name == "containers.go" {
			continue
		}
		b, err := os.ReadFile(name)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		src := string(b)
		// The danger edge and the danger hover tint belong to ctButtonAt; a
		// banner may still sit on the same pale tint (that is a strip, not a
		// button).
		for _, bad := range []string{"BorderColor(t.Danger)", "Background(t.Danger.Alpha(0.20))"} {
			if strings.Contains(src, bad) {
				t.Errorf("%s paints a danger button by hand (%s): use ctButton's danger kinds", name, bad)
			}
		}
		// A ButtonBase whose own label is drawn in the danger colour is the
		// bare danger button the audit named.
		for _, line := range strings.Split(src, "\n") {
			if strings.Contains(line, "ButtonBase(") && strings.Contains(line, "t.Danger") {
				t.Errorf("%s: a ButtonBase in the danger colour: %s", name, strings.TrimSpace(line))
			}
		}
	}
}

// TestButtonsShareTheirFourStates: the kinds draw what they say — a visible
// label, a click that runs on (and nothing on the disabled one), the compact
// row height for the row kinds, and the same tint behind both danger sizes.
func TestButtonsShareTheirFourStates(t *testing.T) {
	clicks := map[string]int{}
	a := readyApp(demoHosts...)
	var rects map[string]ui.Rect
	tt := ui.NewTester(func(c *ui.Context) {
		th := a.applyTheme(c)
		ui.Row(c).Gap(8).Padding(10).Children(func() {
			ctButton(c, th, "t:plain", "普通", ctButtonPlain, "普通提示", func() { clicks["plain"]++ })
			ctButton(c, th, "t:primary", "主要", ctButtonPrimary, "", func() { clicks["primary"]++ })
			ctButton(c, th, "t:row", "行内", ctButtonRow, "", func() { clicks["row"]++ })
			ctButton(c, th, "t:rowdanger", "删除", ctButtonRowDanger, "", func() { clicks["rowdanger"]++ })
			ctButton(c, th, "t:danger", "清空", ctButtonDanger, "", func() { clicks["danger"]++ })
			ctButtonOn(c, th, "t:off", "不可用", ctButtonRow, "", false, func() { clicks["off"]++ })
			ctButtonAt(c, th, "t:icon", "连接 prod", "连接", "terminal", ctButtonPrimary, "连接 prod", true, func() { clicks["icon"]++ })
		})
	}, 800, 120)
	tt.Frame()
	rects = map[string]ui.Rect{}
	for _, label := range []string{"普通", "主要", "行内", "删除", "清空", "不可用", "连接"} {
		r, ok := tt.Find(label)
		if !ok || r.W <= 0 {
			t.Fatalf("the %q button paints no visible label: %v", label, tt.Texts())
		}
		rects[label] = r
	}
	for _, label := range []string{"普通", "主要", "行内", "删除", "清空", "不可用", "连接"} {
		if err := tt.Click(label); err != nil {
			t.Fatalf("click %q: %v", label, err)
		}
		tt.Frame()
	}
	for _, want := range []string{"plain", "primary", "row", "rowdanger", "danger", "icon"} {
		if clicks[want] != 1 {
			t.Errorf("the %s button ran its action %d times, want 1", want, clicks[want])
		}
	}
	if clicks["off"] != 0 {
		t.Errorf("the disabled button ran its action %d times", clicks["off"])
	}
	// The row kinds are the compact ones; the plain, primary and danger kinds
	// are the full-height ones.
	if rects["行内"].H >= rects["普通"].H {
		t.Errorf("the row button (h=%.0f) is not shorter than the plain one (h=%.0f)", rects["行内"].H, rects["普通"].H)
	}
	if rects["删除"].H >= rects["清空"].H {
		t.Errorf("the row danger button (h=%.0f) is not shorter than the full danger one (h=%.0f)", rects["删除"].H, rects["清空"].H)
	}
	// One danger look: both danger sizes sit on the same tinted ground.
	img := tt.Image()
	if img == nil {
		t.Fatal("no image")
	}
	pick := func(r ui.Rect) (uint32, uint32, uint32) {
		// Just inside the button's top-left corner, clear of the label.
		x, y := int(r.X)+2, int(r.Y)+2
		i := img.PixOffset(x, y)
		return uint32(img.Pix[i]), uint32(img.Pix[i+1]), uint32(img.Pix[i+2])
	}
	r1, g1, b1 := pick(rects["删除"])
	r2, g2, b2 := pick(rects["清空"])
	if r1 != r2 || g1 != g2 || b1 != b2 {
		t.Errorf("the two danger buttons have different grounds: row (%d,%d,%d) vs full (%d,%d,%d)", r1, g1, b1, r2, g2, b2)
	}
	// And the danger ground differs from the plain button's.
	if r3, g3, b3 := pick(rects["普通"]); r3 == r1 && g3 == g1 && b3 == b1 {
		t.Errorf("the danger button has the plain button's ground (%d,%d,%d)", r3, g3, b3)
	}
}
