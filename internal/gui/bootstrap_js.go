//go:build js

package gui

// needsVaultForWindow in a browser: the vault is the server's, never the
// page's. The window cannot create one either (create:true is refused on a
// network device) — the unlock screen only asks for the master passphrase of
// an already existing vault, never "创建 vault".
func needsVaultForWindow(string) bool { return false }
