package config

import (
	"testing"
	"time"
)

func TestMonitorForDefaults(t *testing.T) {
	cfg := &Config{}
	cfg.Defaults.Health.HealthSettings.Interval = Duration(20 * time.Second)
	got := cfg.MonitorFor("web")
	if !got.Enabled || got.Save {
		t.Fatalf("defaults = %+v (enabled must be true, save false)", got)
	}
	if got.Interval != 20*time.Second {
		t.Fatalf("interval must follow health.interval: %v", got.Interval)
	}
	if got.DeepInterval != 0 {
		t.Fatalf("deep sampling must default to off: %v", got.DeepInterval)
	}
}

func TestMonitorForHostOverride(t *testing.T) {
	off := false
	cfg := &Config{
		Defaults: Defaults{Health: HealthDefaults{HealthSettings: HealthSettings{
			Monitor: &MonitorSettings{Save: true, Interval: Duration(30 * time.Second)},
		}}},
		Hosts: map[string]*Host{
			"web": {Alias: "web", Health: &HealthSettings{
				Monitor: &MonitorSettings{Enabled: &off, DeepInterval: Duration(2 * time.Minute), Dir: "/tmp/mon"},
			}},
		},
	}
	got := cfg.MonitorFor("web")
	if got.Enabled {
		t.Fatal("a host with enabled=false must not be sampled")
	}
	if !got.Save {
		t.Fatal("save from the defaults must carry over")
	}
	if got.Interval != 30*time.Second || got.DeepInterval != 2*time.Minute || got.Dir != "/tmp/mon" {
		t.Fatalf("resolved = %+v", got)
	}
	// Another host keeps the defaults.
	other := cfg.MonitorFor("db")
	if !other.Enabled || !other.Save || other.Interval != 30*time.Second {
		t.Fatalf("other host = %+v", other)
	}
}

func TestMonitorEnvOverrides(t *testing.T) {
	t.Setenv("HUFU_MONITOR_DIR", "/var/tmp/hufu-mon")
	t.Setenv("HUFU_MONITOR_SAVE", "1")
	cfg := &Config{}
	got := cfg.MonitorFor("web")
	if got.Dir != "/var/tmp/hufu-mon" || !got.Save {
		t.Fatalf("env override = %+v", got)
	}
}

func TestMonitorValidation(t *testing.T) {
	build := func(ms *MonitorSettings) *Config {
		cfg := &Config{
			Defaults: Defaults{Health: HealthDefaults{HealthSettings: HealthSettings{Monitor: ms}}},
		}
		return cfg
	}
	for _, tc := range []struct {
		name string
		ms   *MonitorSettings
	}{
		{"interval too small", &MonitorSettings{Interval: Duration(500 * time.Millisecond)}},
		{"interval too large", &MonitorSettings{Interval: Duration(2 * time.Hour)}},
		{"deep interval too small", &MonitorSettings{DeepInterval: Duration(200 * time.Millisecond)}},
		{"deep interval too large", &MonitorSettings{DeepInterval: Duration(3 * time.Hour)}},
		{"retain negative", &MonitorSettings{RetainDays: -1}},
	} {
		if err := build(tc.ms).prepareMonitor(); err == nil {
			t.Fatalf("%s: expected a validation error", tc.name)
		}
	}
	if err := build(&MonitorSettings{Interval: Duration(time.Minute), DeepInterval: Duration(5 * time.Minute)}).prepareMonitor(); err != nil {
		t.Fatalf("valid monitor settings: %v", err)
	}
}

func TestMonitorMarshalRoundTrip(t *testing.T) {
	cfg := parseHealthConfig(t, `{"hosts": {"a": {"addr": "h:22", "user": "u", "auth": {"type": "key", "key": "/k"},
		"health": {"monitor": {"enabled": false, "save": true, "deep_interval": "1m", "groups": {"system": true}}}}}}`)
	data, err := cfg.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	again, err := Parse(data, "")
	if err != nil {
		t.Fatalf("reparse: %v", err)
	}
	got := again.MonitorFor("a")
	if got.Enabled || !got.Save || got.DeepInterval != time.Minute {
		t.Fatalf("monitor settings lost: %+v", got)
	}
	if !got.Groups["system"] {
		t.Fatalf("groups lost: %v", got.Groups)
	}
}
