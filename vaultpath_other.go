//go:build !js

package main

import "github.com/nonex-code/hufu-ssh/internal/agent"

// defaultVaultPath is the vault path when --vault was not given.
func defaultVaultPath(flagValue string) (string, error) {
	return agent.DefaultVaultPath(flagValue)
}
