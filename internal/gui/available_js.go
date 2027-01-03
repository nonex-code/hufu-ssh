//go:build js

package gui

// guiAvailable is false in a browser: there is no desktop window to show, and
// mygo's js backend only draws into a page that hosts the wasm build (see
// internal/webui). RunAuto therefore goes straight to the headless agent path.
func guiAvailable() bool { return false }
