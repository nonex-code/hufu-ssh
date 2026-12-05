package config

import (
	"strings"
	"testing"
	"time"
)

func parseHealthConfig(t *testing.T, src string) *Config {
	t.Helper()
	cfg, err := Parse([]byte(src), "")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	return cfg
}

func TestHealthForDefaults(t *testing.T) {
	cfg := parseHealthConfig(t, `{"hosts": {}}`)
	res := cfg.HealthFor("anything")
	if res.Interval != DefaultHealthInterval || res.Timeout != DefaultHealthTimeout {
		t.Fatalf("interval/timeout = %s/%s", res.Interval, res.Timeout)
	}
	if res.Retain != DefaultHealthRetain || res.Warn != 80 || res.Crit != 90 {
		t.Fatalf("retain/thresholds = %d/%g/%g", res.Retain, res.Warn, res.Crit)
	}
	if res.Cooldown != DefaultHealthCooldown || len(res.Services) != 2 {
		t.Fatalf("cooldown/services = %s/%v", res.Cooldown, res.Services)
	}
	if len(cfg.Defaults.Health.HealthSettings.Services) != 2 {
		t.Fatalf("the defaults were not filled in: %+v", cfg.Defaults.Health)
	}
}

func TestHealthForHostOverride(t *testing.T) {
	cfg := parseHealthConfig(t, `{
  "defaults": {"health": {"interval": "20s", "warn": 70, "crit": 85, "retain": 60, "services": ["sshd"]}},
  "hosts": {
    "a": {"addr": "10.0.0.5:22", "user": "u", "auth": {"type": "key", "key": "/k"},
          "health": {"interval": "5s", "crit": 95, "notify": true}}
  }
}`)
	a := cfg.HealthFor("a")
	if a.Interval != 5*time.Second || a.Crit != 95 || a.Warn != 70 || a.Retain != 60 {
		t.Fatalf("host policy = %+v", a)
	}
	if !a.Notify || len(a.Services) != 1 || a.Services[0] != "sshd" {
		t.Fatalf("host policy = %+v", a)
	}
	b := cfg.HealthFor("b")
	if b.Interval != 20*time.Second || b.Crit != 85 || b.Notify {
		t.Fatalf("default policy = %+v", b)
	}
}

func TestHealthForNilConfig(t *testing.T) {
	var cfg *Config
	res := cfg.HealthFor("a")
	if res.Interval != DefaultHealthInterval || res.Crit != DefaultHealthCrit {
		t.Fatalf("nil config policy = %+v", res)
	}
}

func TestHealthValidation(t *testing.T) {
	cases := []struct {
		name string
		src  string
		want string
	}{
		{"warn above crit", `{"defaults": {"health": {"warn": 95, "crit": 90}}, "hosts": {}}`, "below"},
		{"interval too small", `{"defaults": {"health": {"interval": "500ms"}}, "hosts": {}}`, "at least 1s"},
		{"retain too big", `{"defaults": {"health": {"retain": 5000}}, "hosts": {}}`, "between 0 and 1000"},
		{"host interval", `{"hosts": {"a": {"addr": "h:22", "user": "u", "auth": {"type": "key", "key": "/k"}, "health": {"interval": "90m"}}}}`, "at most 1h"},
	}
	for _, c := range cases {
		if _, err := Parse([]byte(c.src), ""); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Fatalf("%s: err = %v, want %q", c.name, err, c.want)
		}
	}
}

func TestHealthMarshalRoundTrip(t *testing.T) {
	cfg := parseHealthConfig(t, `{"hosts": {"a": {"addr": "h:22", "user": "u", "auth": {"type": "key", "key": "/k"}, "health": {"interval": "5s", "crit": 95}}}}`)
	data, err := cfg.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	again, err := Parse(data, "")
	if err != nil {
		t.Fatalf("reparse: %v", err)
	}
	res := again.HealthFor("a")
	if res.Interval != 5*time.Second || res.Crit != 95 {
		t.Fatalf("policy after reload = %+v", res)
	}
}

func TestHostHealthThresholdValidatedAfterMerge(t *testing.T) {
	_, err := Parse([]byte(`{
	  "defaults": {"health": {"warn": 80, "crit": 90}},
	  "hosts": {"a": {"health": {"warn": 95}}}
	}`), "")
	if err == nil {
		t.Fatal("host warn 95 with inherited crit 90 was accepted")
	}
}
