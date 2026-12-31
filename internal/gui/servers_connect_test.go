package gui

import (
	"encoding/json"
	"net"
	"testing"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/config"
)

// The connection form's 测试连接 and the assets page's 连接 must be one
// behaviour: the same host, the same spec and the same answer. The form used to
// resolve its draft as a catalogue of its own (config.Parse of a one-host
// payload), which refused every reference to another catalogue host — a
// ProxyJump hop above all — while the saved host dialled through the very same
// catalogue entry. This walks both paths against a real server for a plain host
// and for a host whose jump hop lives in the catalogue.
func TestServersConnectAndFormTestAgree(t *testing.T) {
	dir := t.TempDir()
	ep := testEndpoint(t)
	ag := openTestAgent(t, dir, ep)
	a := readyApp()
	attachTestServer(t, a, ep)

	// A closed local port stands in for the remote machines: the dial is what
	// fails, so no key file and no sshd is needed and the answer is the same
	// every run.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()

	if err := ag.UpdateConfig(func(cfg *config.Config) error {
		cfg.Hosts["bastion"] = &config.Host{Addr: addr, User: "deploy",
			Auth: config.Auth{Type: "password", Password: "x"}}
		cfg.Hosts["plain"] = &config.Host{Addr: addr, User: "deploy",
			Auth: config.Auth{Type: "password", Password: "x"}}
		cfg.Hosts["behind"] = &config.Host{Addr: addr, User: "deploy",
			Auth: config.Auth{Type: "password", Password: "x"}, Jump: config.JumpList{"bastion"}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	a.refreshCatalogue()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cfg := a.config(); cfg != nil && cfg.Hosts["behind"] != nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if cfg := a.config(); cfg == nil || cfg.Hosts["behind"] == nil {
		t.Fatal("the catalogue snapshot never arrived")
	}

	for _, alias := range []string{"plain", "behind"} {
		// The spec the form's 测试连接 sends is the record the assets page
		// connects with — byte for byte.
		stored, err := json.Marshal(a.config().Hosts[alias])
		if err != nil {
			t.Fatal(err)
		}
		a.openEditorDraft(draftOf(alias, a.config().Hosts[alias]), alias, false)
		draft, err := a.draftHost()
		if err != nil {
			t.Fatalf("%s: the form's draft was refused: %v", alias, err)
		}
		sent, err := json.Marshal(draft)
		if err != nil {
			t.Fatal(err)
		}
		if string(sent) != string(stored) {
			t.Errorf("%s: 测试连接 dials a different spec than 连接:\nsent:   %s\nstored: %s", alias, sent, stored)
		}

		// And the answer is the same one.
		a.editErr, a.testMsg, a.testOK, a.testing = "", "", false, false
		a.testDraft()
		deadline = time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) && a.testing {
			time.Sleep(20 * time.Millisecond)
		}
		tested, editErr := a.testMsg, a.editErr
		if editErr != "" {
			t.Fatalf("%s: 测试连接 refused the draft: %s", alias, editErr)
		}

		a.tabs = nil
		a.openTerminal(alias)
		deadline = time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			if len(a.tabs) > 0 && a.tabs[0].status != tabConnecting {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		if len(a.tabs) == 0 {
			t.Fatalf("%s: 连接 opened no session", alias)
		}
		if connected := a.tabs[0].err; connected != tested {
			t.Errorf("%s: 测试连接 says %q but 连接 says %q", alias, tested, connected)
		}
		if tested == "" {
			t.Fatalf("%s: the closed port answered nothing on either path", alias)
		}
	}
}
