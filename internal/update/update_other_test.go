//go:build !js

package update

import "testing"

// Everywhere but a browser the updater is available: the platform hook says so.
// The browser half lives in update_js_test.go, built only for GOOS=js; that
// every entry point is refused there is asserted there, and here only the
// platform split itself is checked (no network is touched by this test).
func TestUpdaterAvailableOffBrowser(t *testing.T) {
	if err := updateSupported(); err != nil {
		t.Fatalf("updateSupported() = %v, want nil", err)
	}
	if ErrUnsupported == nil {
		t.Fatal("ErrUnsupported must be defined on every platform so callers can match it without a build tag")
	}
}
