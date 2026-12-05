package config

// MCP server settings are added by A6. Keeping the hook here means the core
// parser does not have to grow a feature-specific switch when they land.
func (c *Config) prepareMCP() error { return nil }
