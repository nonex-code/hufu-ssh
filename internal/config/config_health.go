package config

import (
	"fmt"
	"time"
)

// Health sampling defaults. The sampler runs behind a live session, so 15s is
// often enough to see a change without spending a channel every second.
const (
	DefaultHealthInterval = 15 * time.Second
	DefaultHealthTimeout  = 10 * time.Second
	DefaultHealthRetain   = 120
	DefaultHealthRetries  = 1
	DefaultHealthCooldown = 5 * time.Minute
	DefaultHealthWarn     = 80
	DefaultHealthCrit     = 90
)

// DefaultHealthServices are the SSHD names worth checking: RHEL calls it sshd,
// Debian/Ubuntu call it ssh. A host that does not know a name reports
// "unknown", which is not an alert.
func DefaultHealthServices() []string { return []string{"sshd", "ssh"} }

// HealthSettings configures sampling. The zero value means "use the next level
// up", so a host only writes what it wants to change.
type HealthSettings struct {
	// Interval between samples; the session's ring and the GUI follow it.
	Interval Duration `json:"interval,omitempty"`
	// Timeout is one collection round trip.
	Timeout Duration `json:"timeout,omitempty"`
	// Retries is how many extra attempts a failed collection gets (0..5).
	Retries int `json:"retries,omitempty"`
	// Retain is the session ring buffer size in samples.
	Retain int `json:"retain,omitempty"`
	// Warn and Crit are the percentage thresholds (80/90 by default).
	Warn float64 `json:"warn,omitempty"`
	Crit float64 `json:"crit,omitempty"`
	// Cooldown is the quiet period for one alert kind.
	Cooldown Duration `json:"cooldown,omitempty"`
	// Services are the critical services whose absence alerts.
	Services []string `json:"services,omitempty"`
	// Notify opts into desktop notifications; the in-app banner always shows.
	Notify bool `json:"notify,omitempty"`
}

// HealthDefaults is the global health block in defaults.health.
type HealthDefaults struct {
	HealthSettings
}

// ResolvedHealth is the effective policy for one host, defaults plus the
// host's own overrides.
type ResolvedHealth struct {
	Interval time.Duration
	Timeout  time.Duration
	Retries  int
	Retain   int
	Warn     float64
	Crit     float64
	Cooldown time.Duration
	Services []string
	Notify   bool
}

// HealthFor merges defaults.health with the host's health block.
func (c *Config) HealthFor(alias string) ResolvedHealth {
	res := ResolvedHealth{
		Interval: DefaultHealthInterval,
		Timeout:  DefaultHealthTimeout,
		Retries:  DefaultHealthRetries,
		Retain:   DefaultHealthRetain,
		Warn:     DefaultHealthWarn,
		Crit:     DefaultHealthCrit,
		Cooldown: DefaultHealthCooldown,
		Services: DefaultHealthServices(),
	}
	if c == nil {
		return res
	}
	apply := func(hs HealthSettings) {
		if hs.Interval > 0 {
			res.Interval = time.Duration(hs.Interval)
		}
		if hs.Timeout > 0 {
			res.Timeout = time.Duration(hs.Timeout)
		}
		if hs.Retries > 0 {
			res.Retries = hs.Retries
		}
		if hs.Retain > 0 {
			res.Retain = hs.Retain
		}
		if hs.Warn > 0 {
			res.Warn = hs.Warn
		}
		if hs.Crit > 0 {
			res.Crit = hs.Crit
		}
		if hs.Cooldown > 0 {
			res.Cooldown = time.Duration(hs.Cooldown)
		}
		if len(hs.Services) > 0 {
			res.Services = append([]string{}, hs.Services...)
		}
		if hs.Notify {
			res.Notify = true
		}
	}
	apply(c.Defaults.Health.HealthSettings)
	if h := c.Hosts[alias]; h != nil && h.Health != nil {
		apply(*h.Health)
	}
	return res
}

// prepareHealth fills the global defaults and validates the merged policy of
// every host, so a bad interval fails at load time instead of every 15s.
func (c *Config) prepareHealth() error {
	hs := &c.Defaults.Health.HealthSettings
	if hs.Interval == 0 {
		hs.Interval = Duration(DefaultHealthInterval)
	}
	if hs.Timeout == 0 {
		hs.Timeout = Duration(DefaultHealthTimeout)
	}
	if hs.Retain == 0 {
		hs.Retain = DefaultHealthRetain
	}
	if hs.Cooldown == 0 {
		hs.Cooldown = Duration(DefaultHealthCooldown)
	}
	if hs.Warn == 0 {
		hs.Warn = DefaultHealthWarn
	}
	if hs.Crit == 0 {
		hs.Crit = DefaultHealthCrit
	}
	if len(hs.Services) == 0 {
		hs.Services = DefaultHealthServices()
	}
	if err := validateHealth("defaults.health", *hs); err != nil {
		return err
	}
	for alias, h := range c.Hosts {
		if h == nil || h.Health == nil {
			continue
		}
		if err := validateHealth("host "+alias+".health", *h.Health); err != nil {
			return err
		}
	}
	return nil
}

func validateHealth(where string, hs HealthSettings) error {
	if hs.Interval < 0 {
		return fmt.Errorf("%s.interval must not be negative", where)
	}
	if hs.Interval > 0 && time.Duration(hs.Interval) < time.Second {
		return fmt.Errorf("%s.interval must be at least 1s (got %s)", where, time.Duration(hs.Interval))
	}
	if hs.Interval > 0 && time.Duration(hs.Interval) > time.Hour {
		return fmt.Errorf("%s.interval must be at most 1h (got %s)", where, time.Duration(hs.Interval))
	}
	if hs.Timeout < 0 {
		return fmt.Errorf("%s.timeout must not be negative", where)
	}
	if hs.Timeout > 0 && time.Duration(hs.Timeout) > time.Minute {
		return fmt.Errorf("%s.timeout must be at most 1m (got %s)", where, time.Duration(hs.Timeout))
	}
	if hs.Retain < 0 || hs.Retain > 1000 {
		return fmt.Errorf("%s.retain must be between 0 and 1000 (got %d)", where, hs.Retain)
	}
	if hs.Retries < 0 || hs.Retries > 5 {
		return fmt.Errorf("%s.retries must be between 0 and 5 (got %d)", where, hs.Retries)
	}
	if hs.Warn < 0 || hs.Warn > 100 {
		return fmt.Errorf("%s.warn must be between 0 and 100 (got %g)", where, hs.Warn)
	}
	if hs.Crit < 0 || hs.Crit > 100 {
		return fmt.Errorf("%s.crit must be between 0 and 100 (got %g)", where, hs.Crit)
	}
	if hs.Warn > 0 && hs.Crit > 0 && hs.Warn >= hs.Crit {
		return fmt.Errorf("%s.warn (%g) must be below %s.crit (%g)", where, hs.Warn, where, hs.Crit)
	}
	return nil
}
