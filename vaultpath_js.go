//go:build js

package main

// defaultVaultPath in a browser: there is no home directory (os.UserHomeDir
// has no $HOME in a page) and no vault file here — the vault lives in the
// server the page connects to. The placeholder only gives the window-state
// file (gui.json) a parent path; reading it fails and falls back to defaults.
func defaultVaultPath(flagValue string) (string, error) {
	if flagValue != "" {
		return flagValue, nil
	}
	return "/vault", nil
}
