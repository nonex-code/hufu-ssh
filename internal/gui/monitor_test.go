package gui

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

// TestUsageColor keeps the fallback colouring of a raw sample honest; the
// structured panel colours through the configured thresholds instead.
func TestUsageColor(t *testing.T) {
	light := ui.LightTheme()
	if got := usageColor(10, light); got != light.Text {
		t.Fatalf("low usage = %v", got)
	}
	if got := usageColor(85, light); got != light.Warning {
		t.Fatalf("85%% = %v", got)
	}
	if got := usageColor(95, light); got != light.Danger {
		t.Fatalf("95%% = %v", got)
	}
}
