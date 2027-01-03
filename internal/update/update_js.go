//go:build js

package update

// updateSupported says whether this platform has an updater at all. A browser
// (GOOS=js) does not: there is no executable to replace, and os.Executable()
// has nothing to return. Every entry point refuses with ErrUnsupported before
// it reaches the network, the disk or os.Executable, so the window's automatic
// update path sends no request and creates no directory in a browser.
func updateSupported() error { return ErrUnsupported }
