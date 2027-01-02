package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/appdir"
)

// Monitor defaults. Interval 0 means "follow health.interval" (15s); deep
// sampling is off (0) and so is persistence to disk (Save false): recording a
// host's numbers to disk is an explicit decision, like session recording.
const (
	DefaultMonitorDeepInterval = 0
	DefaultMonitorRetainDays   = 0 // 0 = never delete automatically
)

// Monitor modes: when the daemon samples a host.
const (
	// MonitorModeWhileSession is the default and the pre-existing behaviour:
	// samples only while a window session is open.
	MonitorModeWhileSession = "while_session"
	// MonitorModeAlways runs a background worker with no session at all: it
	// samples, evaluates the alerts and notifies (the server-side monitoring
	// an unattended server needs).
	MonitorModeAlways = "always"
	// MonitorModeOff samples nothing (what an explicit Enabled=false means).
	MonitorModeOff = "off"
)

// MonitorSettings configures server monitoring: the heartbeat, the optional
// deep sample, and the optional persistence under ~/.hufu-ssh/monitor.
//
// Enabled is a pointer so its default (true: sample while a session is live)
// can be told apart from an explicit false, the way Reconnect.Enabled is.
// Every other zero value means "use the next level up", like HealthSettings.
type MonitorSettings struct {
	// Enabled false turns sampling off for this host.
	Enabled *bool `json:"enabled,omitempty"`
	// Mode is when the daemon samples: while_session (default), always or
	// off. An explicit Enabled=false still means off; Mode wins when both
	// are set to something meaningful.
	Mode string `json:"mode,omitempty"`
	// Save persists samples to disk (default false: memory only).
	Save bool `json:"save,omitempty"`
	// Interval is the heartbeat interval; 0 follows health.interval.
	Interval Duration `json:"interval,omitempty"`
	// DeepInterval is the top/diskstats/fd sample period; 0 turns it off.
	DeepInterval Duration `json:"deep_interval,omitempty"`
	// Dir overrides ~/.hufu-ssh/monitor (HUFU_MONITOR_DIR does too).
	Dir string `json:"dir,omitempty"`
	// RetainDays is for a manual prune; 0 never deletes automatically.
	RetainDays int `json:"retain_days,omitempty"`
	// Groups is the collapsed state of the panel's groups (stored here so a
	// host can keep its own layout).
	Groups map[string]bool `json:"groups,omitempty"`
}

// ResolvedMonitor is the effective monitoring policy for one host.
type ResolvedMonitor struct {
	Enabled      bool
	Mode         string
	Save         bool
	Interval     time.Duration
	DeepInterval time.Duration
	Dir          string
	RetainDays   int
	Groups       map[string]bool
}

// MonitorFor merges defaults.health.monitor with the host's block, then
// applies the HUFU_MONITOR_DIR / HUFU_MONITOR_SAVE environment overrides.
func (c *Config) MonitorFor(alias string) ResolvedMonitor {
	res := ResolvedMonitor{
		Enabled:  true,
		Mode:     MonitorModeWhileSession,
		Interval: DefaultHealthInterval,
		Dir:      defaultMonitorDir(),
	}
	if c != nil {
		res.Interval = c.HealthFor(alias).Interval
		apply := func(ms *MonitorSettings) {
			if ms == nil {
				return
			}
			if ms.Enabled != nil {
				res.Enabled = *ms.Enabled
			}
			if m := strings.ToLower(strings.TrimSpace(ms.Mode)); m != "" {
				res.Mode = m
			}
			if ms.Save {
				res.Save = true
			}
			if ms.Interval > 0 {
				res.Interval = time.Duration(ms.Interval)
			}
			if ms.DeepInterval > 0 {
				res.DeepInterval = time.Duration(ms.DeepInterval)
			}
			if d := strings.TrimSpace(ms.Dir); d != "" {
				res.Dir = d
			}
			if ms.RetainDays > 0 {
				res.RetainDays = ms.RetainDays
			}
			if len(ms.Groups) > 0 {
				if res.Groups == nil {
					res.Groups = map[string]bool{}
				}
				for k, v := range ms.Groups {
					res.Groups[k] = v
				}
			}
		}
		apply(c.Defaults.Health.Monitor)
		if h := c.Hosts[alias]; h != nil && h.Health != nil {
			apply(h.Health.Monitor)
		}
	}
	// Enabled=false is the older spelling of mode=off; either one turns
	// sampling off, and "off" is the only mode that does.
	if !res.Enabled || res.Mode == "" {
		res.Mode = MonitorModeOff
	}
	res.Enabled = res.Mode != MonitorModeOff
	if v := strings.TrimSpace(os.Getenv("HUFU_MONITOR_DIR")); v != "" {
		res.Dir = v
	}
	if envTruthy(os.Getenv("HUFU_MONITOR_SAVE")) {
		res.Save = true
	}
	return res
}

// defaultMonitorDir is ~/.hufu-ssh/monitor, next to the recordings directory.
func defaultMonitorDir() string {
	dir, err := appdir.Dir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "monitor")
}

func envTruthy(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

// prepareMonitor validates the monitor block of the defaults and of every
// host, merged with the defaults, so a bad interval fails at load time.
func (c *Config) prepareMonitor() error {
	if ms := c.Defaults.Health.Monitor; ms != nil {
		if err := validateMonitor("defaults.health.monitor", *ms); err != nil {
			return err
		}
	}
	for alias, h := range c.Hosts {
		if h == nil || h.Health == nil || h.Health.Monitor == nil {
			continue
		}
		merged := mergeMonitor(c.Defaults.Health.Monitor, h.Health.Monitor)
		if err := validateMonitor("host "+alias+".health.monitor", merged); err != nil {
			return err
		}
	}
	return nil
}

func mergeMonitor(base, over *MonitorSettings) MonitorSettings {
	var out MonitorSettings
	if base != nil {
		out = *base
	}
	if over == nil {
		return out
	}
	if over.Enabled != nil {
		out.Enabled = over.Enabled
	}
	if over.Save {
		out.Save = true
	}
	if over.Interval > 0 {
		out.Interval = over.Interval
	}
	if over.DeepInterval > 0 {
		out.DeepInterval = over.DeepInterval
	}
	if d := strings.TrimSpace(over.Dir); d != "" {
		out.Dir = d
	}
	if over.RetainDays > 0 {
		out.RetainDays = over.RetainDays
	}
	if len(over.Groups) > 0 {
		out.Groups = map[string]bool{}
		if base != nil {
			for k, v := range base.Groups {
				out.Groups[k] = v
			}
		}
		for k, v := range over.Groups {
			out.Groups[k] = v
		}
	}
	return out
}

// validateMonitor uses the same bounds as the health table: a sampling
// interval is 1s..1h, and nothing is allowed to be negative.
func validateMonitor(where string, ms MonitorSettings) error {
	switch strings.ToLower(strings.TrimSpace(ms.Mode)) {
	case "", MonitorModeWhileSession, MonitorModeAlways, MonitorModeOff:
	default:
		return fmt.Errorf("%s.mode must be %s, %s or %s (got %q)", where,
			MonitorModeWhileSession, MonitorModeAlways, MonitorModeOff, ms.Mode)
	}
	if ms.Interval < 0 {
		return fmt.Errorf("%s.interval must not be negative", where)
	}
	if ms.Interval > 0 && time.Duration(ms.Interval) < time.Second {
		return fmt.Errorf("%s.interval must be at least 1s (got %s)", where, time.Duration(ms.Interval))
	}
	if ms.Interval > 0 && time.Duration(ms.Interval) > time.Hour {
		return fmt.Errorf("%s.interval must be at most 1h (got %s)", where, time.Duration(ms.Interval))
	}
	if ms.DeepInterval < 0 {
		return fmt.Errorf("%s.deep_interval must not be negative", where)
	}
	if ms.DeepInterval > 0 && time.Duration(ms.DeepInterval) < time.Second {
		return fmt.Errorf("%s.deep_interval must be at least 1s (got %s)", where, time.Duration(ms.DeepInterval))
	}
	if ms.DeepInterval > 0 && time.Duration(ms.DeepInterval) > time.Hour {
		return fmt.Errorf("%s.deep_interval must be at most 1h (got %s)", where, time.Duration(ms.DeepInterval))
	}
	if ms.RetainDays < 0 || ms.RetainDays > 3650 {
		return fmt.Errorf("%s.retain_days must be between 0 and 3650 (got %d)", where, ms.RetainDays)
	}
	if len(ms.Dir) > 512 {
		return fmt.Errorf("%s.dir is too long", where)
	}
	return nil
}
