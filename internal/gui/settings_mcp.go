package gui

// MCP settings are added by A6. The page is registered from settings.go; the
// snippet helpers below are the part the copy button already uses.

import (
	"fmt"
	"os"
	"time"
)

// --- host actions ------------------------------------------------------------

func (a *App) copyMCPConfig() {
	snippet := a.mcpSnippet()
	a.copyText(snippet)
	a.mu.Lock()
	a.copied = true
	a.mu.Unlock()
	a.invalidate()
	go func() {
		time.Sleep(2 * time.Second)
		a.onMain(func() {
			a.mu.Lock()
			a.copied = false
			a.mu.Unlock()
			a.invalidate()
		})
	}()
}

func (a *App) mcpSnippet() string {
	exe, err := os.Executable()
	if err != nil {
		exe = "hufu-ssh"
	}
	return fmt.Sprintf(`{
  "mcpServers": {
    "ssh": {
      "command": %q,
      "args": ["mcp"]
    }
  }
}`, exe)
}
