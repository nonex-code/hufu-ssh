package gui

import (
	"testing"

	"github.com/nonex-code/hufu-ssh/internal/config"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// authPromptApp is an app with the password prompt open, for the render and
// language tests that walk every window. It carries no baked-in error text:
// the real one is produced by tr at the moment it is shown, so a string built
// here would test the wrong language.
func authPromptApp() *App {
	a := readyApp(demoHosts...)
	a.authReq = &authRequest{host: "prod"}
	return a
}

func TestAuthFailureActionFor(t *testing.T) {
	cases := []struct {
		code string
		kind authKind
		temp bool
		want authFailureAction
	}{
		{proto.ErrAuth, authPassword, false, authFailurePassword},
		{proto.ErrAuth, authPasswordRef, false, authFailureEdit},
		{proto.ErrAuth, authKey, false, authFailureEdit},
		// A temporary connection has no catalogue entry to edit, and its key
		// can be swapped for a password in memory.
		{proto.ErrAuth, authKey, true, authFailurePassword},
		{proto.ErrAuth, authPassword, true, authFailurePassword},
		{proto.ErrConnect, authPassword, false, authFailureNone},
		{proto.ErrTimeout, authPassword, false, authFailureNone},
		{proto.ErrUnknownHost, authKey, false, authFailureNone},
		{proto.ErrAuth, authPassword, true, authFailurePassword},
		{proto.ErrConnect, authKey, true, authFailureNone},
		{"", authPassword, false, authFailureNone},
	}
	for _, c := range cases {
		if got := authFailureActionFor(c.code, c.kind, c.temp); got != c.want {
			t.Errorf("code %q kind %v temp=%v = %v, want %v", c.code, c.kind, c.temp, got, c.want)
		}
	}
}

func TestSetHostPasswordRefusesWhatItDoesNotOwn(t *testing.T) {
	t.Setenv("CFG_PW_TEST", "from-env")
	cfg, err := config.Parse([]byte(`{"hosts": {
		"pw":  {"addr": "a:22", "user": "u", "auth": {"type": "password", "password": "old"}},
		"env": {"addr": "b:22", "user": "u", "auth": {"type": "password", "password": "env:CFG_PW_TEST"}},
		"key": {"addr": "c:22", "user": "u", "auth": {"type": "key", "key": "/k"}}
	}}`), "")
	if err != nil {
		t.Fatal(err)
	}

	if err := setHostPassword(cfg, "pw", "fresh"); err != nil {
		t.Fatalf("literal password host: %v", err)
	}
	if got := cfg.Hosts["pw"].Auth.PasswordRef(); got != "fresh" {
		t.Errorf("stored password = %q, want the new literal", got)
	}

	// A password the human keeps in an env var is not ours to replace with a
	// literal: that would quietly drop their secret management.
	if err := setHostPassword(cfg, "env", "fresh"); err == nil {
		t.Error("an env: reference must be refused")
	}
	if got := cfg.Hosts["env"].Auth.PasswordRef(); got != "env:CFG_PW_TEST" {
		t.Errorf("env: reference was rewritten to %q", got)
	}

	// Nor is a connection that no longer uses a password.
	if err := setHostPassword(cfg, "key", "fresh"); err == nil {
		t.Error("a key host must be refused")
	}
	if err := setHostPassword(cfg, "gone", "fresh"); err == nil {
		t.Error("a missing host must be refused")
	}
}

func TestAuthWriteErrorsAreTranslated(t *testing.T) {
	// The window shows these errors as they come back from the save, so the
	// English interface must not see the Chinese source strings.
	t.Setenv("CFG_PW_TEST", "from-env")
	cfg, err := config.Parse([]byte(`{"hosts": {
		"env": {"addr": "b:22", "user": "u", "auth": {"type": "password", "password": "env:CFG_PW_TEST"}},
		"key": {"addr": "c:22", "user": "u", "auth": {"type": "key", "key": "/k"}}
	}}`), "")
	if err != nil {
		t.Fatal(err)
	}
	setLanguage("en")
	t.Cleanup(func() { setLanguage("zh") })
	for _, c := range []struct{ alias, pw string }{
		{"gone", "fresh"},
		{"key", "fresh"},
		{"env", "fresh"},
	} {
		err := setHostPassword(cfg, c.alias, c.pw)
		if err == nil {
			t.Fatalf("%s: expected a refusal", c.alias)
		}
		if containsHan(err.Error()) {
			t.Errorf("%s: Chinese leaked into the English error: %q", c.alias, err.Error())
		}
	}
}
