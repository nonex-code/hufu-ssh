//go:build !js

package update

// updateSupported says whether this platform has an updater at all. Everywhere
// but a browser it does: Check, Download, Install, Rollback and StartupCheck
// behave as they always have.
func updateSupported() error { return nil }
