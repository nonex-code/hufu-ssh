package config

// Health sampling settings are added by A3. Keeping the hook here means the
// core parser does not have to grow a feature-specific switch when they land.
func (c *Config) prepareHealth() error { return nil }
