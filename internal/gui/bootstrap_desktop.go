//go:build !js

package gui

// needsVaultForWindow: on the desktop the vault file lives next to the window
// (or the server on this machine); a missing one means this is the first run.
func needsVaultForWindow(vaultPath string) bool { return needsBootstrap(vaultPath) }
