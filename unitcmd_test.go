package main

import (
	"strings"
	"testing"
)

func testUnitSpec() unitSpec {
	return unitSpec{
		Binary:   "/opt/hufu-ssh/bin/hufu-ssh",
		Vault:    "/home/ops/.hufu-ssh/vault",
		Endpoint: "/run/user/1000/hufu-ssh-1000/agent.sock",
		DataDir:  "/home/ops/.hufu-ssh",
		LogPath:  "/home/ops/.hufu-ssh/serve.log",
	}
}

// The systemd unit names the binary and its serve arguments, restarts on
// failure and appends the log where the operator expects it.
func TestUnitTextSystemd(t *testing.T) {
	s := testUnitSpec()
	out, err := unitText("systemd", s)
	if err != nil {
		t.Fatalf("unitText: %v", err)
	}
	for _, want := range []string{
		"ExecStart=" + s.Binary + " serve --vault " + s.Vault + " --endpoint " + s.Endpoint,
		"Restart=on-failure",
		"StandardOutput=append:" + s.LogPath,
		"StandardError=append:" + s.LogPath,
		"WantedBy=default.target",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("systemd unit lacks %q:\n%s", want, out)
		}
	}
	// --no-idle-lock: a service that locks itself after 30 idle minutes would
	// drop every paired client's next request.
	if !strings.Contains(out, "--no-idle-lock") {
		t.Fatalf("systemd unit must pass --no-idle-lock:\n%s", out)
	}
	// The passphrase is never rendered: only the name of the environment
	// variable that carries it.
	if strings.Contains(out, "correct-horse") {
		t.Fatal("unit must not carry a passphrase")
	}
}

func TestUnitTextLaunchd(t *testing.T) {
	s := testUnitSpec()
	out, err := unitText("launchd", s)
	if err != nil {
		t.Fatalf("unitText: %v", err)
	}
	for _, want := range []string{
		"<string>" + s.Binary + "</string>",
		"<string>serve</string>",
		"<string>" + s.Vault + "</string>",
		"<key>RunAtLoad</key>",
		"<key>StandardOutPath</key>",
		"<string>" + s.LogPath + "</string>",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("launchd plist lacks %q:\n%s", want, out)
		}
	}
	if !strings.Contains(out, "<string>--no-idle-lock</string>") {
		t.Fatalf("launchd plist must pass --no-idle-lock:\n%s", out)
	}
}

func TestUnitTextWindows(t *testing.T) {
	s := testUnitSpec()
	out, err := unitText("windows", s)
	if err != nil {
		t.Fatalf("unitText: %v", err)
	}
	if !strings.Contains(out, "schtasks /Create") || !strings.Contains(out, s.Binary) {
		t.Fatalf("windows template lacks the task command:\n%s", out)
	}
	if !strings.Contains(out, "serve") || !strings.Contains(out, "--no-idle-lock") {
		t.Fatalf("windows template lacks the serve arguments:\n%s", out)
	}
	// It is honest about what it is not: a scheduled task, not an SCM service.
	if !strings.Contains(out, "not an SCM service binary") {
		t.Fatalf("windows template must say it is not an SCM service:\n%s", out)
	}
}

func TestUnitTextUnknownKind(t *testing.T) {
	if _, err := unitText("upstart", testUnitSpec()); err == nil {
		t.Fatal("an unknown unit kind must be an error")
	} else if !strings.Contains(err.Error(), "systemd") {
		t.Fatalf("error should name the valid kinds: %v", err)
	}
}

// An XML-special path must be escaped in the plist, not break it.
func TestUnitTextEscapesXML(t *testing.T) {
	s := testUnitSpec()
	s.Binary = "/opt/a&b/hufu<ssh>"
	out, err := unitText("launchd", s)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "&amp;") || !strings.Contains(out, "&lt;") {
		t.Fatalf("paths were not XML-escaped:\n%s", out)
	}
	if strings.Contains(out, "<string>/opt/a&b/hufu<ssh></string>") {
		t.Fatalf("unescaped path leaked into the plist:\n%s", out)
	}
}

// --print-unit parses with --vault/--endpoint and rejects other flags; the
// spec it builds is the vault's directory and the endpoint's raw address.
func TestPrintUnitSpecParses(t *testing.T) {
	kind, spec, err := printUnitSpec([]string{"--print-unit", "systemd", "--vault", "/tmp/w3b/vault", "--endpoint", "tls://10.0.0.5:7443"})
	if err != nil {
		t.Fatalf("printUnitSpec: %v", err)
	}
	if kind != "systemd" {
		t.Fatalf("kind = %q", kind)
	}
	if spec.Vault != "/tmp/w3b/vault" && !strings.HasSuffix(spec.Vault, "w3b/vault") && !strings.HasSuffix(spec.Vault, "w3b\\vault") {
		t.Fatalf("vault = %q", spec.Vault)
	}
	if spec.Endpoint != "10.0.0.5:7443" {
		t.Fatalf("endpoint = %q, want the tls address", spec.Endpoint)
	}
	if spec.Binary == "" || spec.LogPath == "" {
		t.Fatalf("binary/log missing: %+v", spec)
	}
	if _, _, err := printUnitSpec([]string{"--print-unit", "systemd", "--listen", "0.0.0.0:7443"}); err == nil {
		t.Fatal("--listen is not a --print-unit flag")
	}
}
