package config

import (
	"strings"
	"testing"
	"time"
)

func baseHost(extra string) string {
	if extra != "" {
		extra = ", " + extra
	}
	return `{
  "defaults": {"timeout": "10s", "max_output": 1024},
  "hosts": {
    "a": {"addr": "127.0.0.1:22", "user": "u", "auth": {"type": "key", "key": "/tmp/id"}%s}
  }
}`
}

func TestConnectionSettingsHaveLayeredDefaults(t *testing.T) {
	c, err := Parse([]byte(`{"hosts": {}}`), "")
	if err != nil {
		t.Fatal(err)
	}
	if c.Defaults.DialTimeout.Or(0) != DefaultDialTimeout {
		t.Fatalf("dial timeout = %s", time.Duration(c.Defaults.DialTimeout))
	}
	if c.Defaults.HandshakeTimeout.Or(0) != DefaultHandshakeTimeout {
		t.Fatalf("handshake timeout = %s", time.Duration(c.Defaults.HandshakeTimeout))
	}
	if c.Defaults.AuthTimeout.Or(0) != DefaultAuthTimeout {
		t.Fatalf("auth timeout = %s", time.Duration(c.Defaults.AuthTimeout))
	}
	if got := c.KeepAlive(nil); got != DefaultKeepAlive {
		t.Fatalf("keepalive = %s", got)
	}
	if !c.ReconnectSettings().IsEnabled() {
		t.Fatal("reconnect should default to enabled")
	}
}

func TestConnectTimeoutIsLegacyFallback(t *testing.T) {
	c, err := Parse([]byte(`{"defaults": {"connect_timeout": "7s"}, "hosts": {}}`), "")
	if err != nil {
		t.Fatal(err)
	}
	if got := c.DialTimeout(nil); got != 7*time.Second {
		t.Fatalf("dial = %s", got)
	}
	if got := c.HandshakeTimeout(nil); got != 7*time.Second {
		t.Fatalf("handshake = %s", got)
	}
	if got := c.AuthTimeout(nil); got != 7*time.Second {
		t.Fatalf("auth = %s", got)
	}
}

func TestPerHostTimeoutOverridesAndKeepAliveDisable(t *testing.T) {
	c, err := Parse([]byte(`{
	  "defaults": {"keepalive": "30s"},
	  "hosts": {
	    "a": {"addr": "h:22", "user": "u", "auth": {"type": "key", "key": "/tmp/id"},
	          "dial_timeout": "2s", "handshake_timeout": "3s", "auth_timeout": "4s", "keepalive": "-1s"}
	  }
	}`), "")
	if err != nil {
		t.Fatal(err)
	}
	h := c.Hosts["a"]
	if got := c.DialTimeout(h); got != 2*time.Second {
		t.Fatalf("dial = %s", got)
	}
	if got := c.HandshakeTimeout(h); got != 3*time.Second {
		t.Fatalf("handshake = %s", got)
	}
	if got := c.AuthTimeout(h); got != 4*time.Second {
		t.Fatalf("auth = %s", got)
	}
	if got := c.KeepAlive(h); got != -1 {
		t.Fatalf("keepalive = %s, want disabled", got)
	}
}

func TestReconnectCanBeDisabled(t *testing.T) {
	c, err := Parse([]byte(`{"defaults": {"reconnect": {"enabled": false, "attempts": 9}}, "hosts": {}}`), "")
	if err != nil {
		t.Fatal(err)
	}
	rc := c.ReconnectSettings()
	if rc.IsEnabled() {
		t.Fatal("reconnect should be disabled")
	}
	if rc.AttemptCount() != 9 {
		t.Fatalf("attempts = %d", rc.AttemptCount())
	}
}

func TestJumpAcceptsStringChainAndFingerprint(t *testing.T) {
	c, err := Parse([]byte(`{
	  "hosts": {
	    "bastion": {"addr": "b:22", "user": "u", "auth": {"type": "key", "key": "/tmp/id"}},
	    "mid": {"addr": "m:22", "user": "u", "auth": {"type": "key", "key": "/tmp/id"}},
	    "target": {"addr": "t:22", "user": "u", "auth": {"type": "key", "key": "/tmp/id"}, "jump": "bastion,mid"}
	  }
	}`), "")
	if err != nil {
		t.Fatal(err)
	}
	j := c.Hosts["target"].Jump
	if len(j) != 2 || j[0] != "bastion" || j[1] != "mid" {
		t.Fatalf("jump = %v", j)
	}
}

func TestJumpRejectsUnknownAlias(t *testing.T) {
	_, err := Parse([]byte(`{
	  "hosts": {
	    "target": {"addr": "t:22", "user": "u", "auth": {"type": "key", "key": "/tmp/id"}, "jump": "ghost"}
	  }
	}`), "")
	if err == nil || !strings.Contains(err.Error(), "not configured") {
		t.Fatalf("unknown jump must be a config error, got %v", err)
	}
}

func TestJumpRejectsCycle(t *testing.T) {
	_, err := Parse([]byte(`{
	  "hosts": {
	    "a": {"addr": "a:22", "user": "u", "auth": {"type": "key", "key": "/tmp/id"}, "jump": "b"},
	    "b": {"addr": "b:22", "user": "u", "auth": {"type": "key", "key": "/tmp/id"}, "jump": "a"}
	  }
	}`), "")
	if err == nil || !strings.Contains(err.Error(), "cycle") {
		t.Fatalf("cycle must be a config error, got %v", err)
	}
}

func TestTagsAndNotesAreNormalised(t *testing.T) {
	c, err := Parse([]byte(`{
	  "hosts": {
	    "a": {"addr": "h:22", "user": "u", "auth": {"type": "key", "key": "/tmp/id"},
	          "tags": [" prod ", "PROD", "", "db"], "notes": "  primary  "}
	  }
	}`), "")
	if err != nil {
		t.Fatal(err)
	}
	h := c.Hosts["a"]
	if len(h.Tags) != 2 || h.Tags[0] != "prod" || h.Tags[1] != "db" {
		t.Fatalf("tags = %v", h.Tags)
	}
	if h.Notes != "primary" {
		t.Fatalf("notes = %q", h.Notes)
	}
}

func TestJumpRejectsCycleThroughAnyEdge(t *testing.T) {
	_, err := Parse([]byte(`{
	  "hosts": {
	    "a": {"addr": "a:22", "user": "u", "auth": {"type": "key", "key": "/tmp/id"}, "jump": ["b", "c"]},
	    "b": {"addr": "b:22", "user": "u", "auth": {"type": "key", "key": "/tmp/id"}, "jump": "a"},
	    "c": {"addr": "c:22", "user": "u", "auth": {"type": "key", "key": "/tmp/id"}}
	  }
	}`), "")
	if err == nil || !strings.Contains(err.Error(), "cycle") {
		t.Fatalf("cycle hidden in a later edge must be rejected, got %v", err)
	}
}
