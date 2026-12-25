package gui

import (
	"errors"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/config"
	"github.com/nonex-code/hufu-ssh/internal/daemon"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// failedTabApp is an app with one failed tab, the way a dial that got an
// authentication error leaves it.
func failedTabApp(code, raw string) *App {
	a := readyApp(demoHosts...)
	tb := &terminalTab{id: 1, host: "prod", status: tabFailed, err: raw, errCode: code, forwardPane: newForwardPane()}
	a.tabs = []*terminalTab{tb}
	a.activeTab = 0
	return a
}

func TestAuthKindOfHost(t *testing.T) {
	if k, ref := authOf(nil); k != authKey || ref != "" {
		t.Errorf("a missing host = %v %q, want key", k, ref)
	}
	key := &config.Host{Auth: config.Auth{Type: "key", Key: "/k"}}
	if k, ref := authOf(key); k != authKey || ref != "" {
		t.Errorf("key host = %v %q, want key", k, ref)
	}
	pass := &config.Host{Auth: config.Auth{Type: "password", Password: "hunter2"}}
	if k, _ := authOf(pass); k != authPassword {
		t.Errorf("literal password host = %v, want a stored password", k)
	}
	// A reference is the human's to change, not ours to overwrite.
	env := &config.Host{Auth: config.Auth{Type: "password", Password: "env:PROD_PASS"}}
	if k, ref := authOf(env); k != authPasswordRef || ref != "env:PROD_PASS" {
		t.Errorf("env: password host = %v %q", k, ref)
	}
	file := &config.Host{Auth: config.Auth{Type: "password", Password: "file:/run/secrets/x"}}
	if k, ref := authOf(file); k != authPasswordRef || ref != "file:/run/secrets/x" {
		t.Errorf("file: password host = %v %q", k, ref)
	}
}

func TestConnectFailureTextFollowsTheCode(t *testing.T) {
	a := readyApp(demoHosts...)
	cases := []struct {
		code string
		want string
	}{
		{proto.ErrAuth, "认证失败"},
		{proto.ErrTimeout, "连接超时"},
		{proto.ErrConnect, "连不上"},
		{proto.ErrUnknownHost, "连接已不存在"},
		{proto.ErrHostKey, "需要核对主机指纹"},
		{proto.ErrLocked, "vault 已锁定"},
		{"", "无法打开终端"},
	}
	for _, c := range cases {
		tb := &terminalTab{id: 1, host: "prod", errCode: c.code, err: "boom"}
		title, hint, _ := a.connectFailureText(tb)
		if !strings.Contains(title, c.want) {
			t.Errorf("code %q title = %q, want %q", c.code, title, c.want)
		}
		if c.code != "" && hint == "" {
			t.Errorf("code %q has no next step", c.code)
		}
	}
	// An authentication failure says the causes out loud, because SSH cannot
	// tell a wrong password from a locked account.
	tb := &terminalTab{id: 1, host: "prod", errCode: proto.ErrAuth}
	if _, hint, warn := a.connectFailureText(tb); !strings.Contains(hint, "SSH 不区分") || warn == "" {
		t.Errorf("auth hint = %q, warn = %q", hint, warn)
	}
}

func TestFailurePaneFoldsTheRawError(t *testing.T) {
	raw := "10.0.0.5:22: authentication failed for user \"deploy\""
	tt := ui.NewTester(failedTabApp(proto.ErrAuth, raw).view, 1000, 700)
	if !tt.HasText("认证失败") {
		t.Fatalf("the conclusion is missing: %v", tt.Texts())
	}
	if tt.HasText(raw) {
		t.Fatal("the raw error must start folded away")
	}
	if !tt.HasText("原始错误") {
		t.Fatalf("the raw error has no toggle: %v", tt.Texts())
	}
	if !tt.HasText("重试") || !tt.HasText("断开") {
		t.Fatalf("retry/disconnect are gone: %v", tt.Texts())
	}
}

func TestFailedTabKeepsItsErrorCode(t *testing.T) {
	// The code travels with the message, so the pane can word itself without
	// matching on prose.
	err := &daemon.CodedError{Code: proto.ErrAuth, Msg: "nope"}
	if got := codeOfErr(err); got != proto.ErrAuth {
		t.Fatalf("codeOfErr = %q", got)
	}
	if got := codeOfErr(errors.New("plain")); got != "" {
		t.Fatalf("an uncoded error must stay empty, got %q", got)
	}
	// The host-key errors are not coded errors on the daemon side; they are the
	// same failure class the daemon's own codeOf() reports as ErrHostKey.
	if got := codeOfErr(&daemon.UnknownHostKeyError{Host: "prod", Fingerprint: "SHA256:x"}); got != proto.ErrHostKey {
		t.Fatalf("unknown host key = %q, want %q", got, proto.ErrHostKey)
	}
	if got := codeOfErr(&daemon.HostKeyMismatchError{Host: "prod", Got: "a", Want: "b"}); got != proto.ErrHostKey {
		t.Fatalf("changed host key = %q, want %q", got, proto.ErrHostKey)
	}
}

func TestFailurePaneOffersTheCodesAction(t *testing.T) {
	// prod authenticates with a key: the pane points at the connection form
	// and never offers a password box, which would silently change the method.
	tt := ui.NewTester(failedTabApp(proto.ErrAuth, "boom").view, 1000, 700)
	if !tt.HasText("打开编辑连接") {
		t.Fatalf("key auth failure has no way forward: %v", tt.Texts())
	}
	if tt.HasText("改密码并重连") {
		t.Fatal("a key connection must not offer to change a password")
	}

	// A network failure has no code-specific action at all.
	tt = ui.NewTester(failedTabApp(proto.ErrConnect, "boom").view, 1000, 700)
	if tt.HasText("打开编辑连接") || tt.HasText("改密码并重连") {
		t.Fatalf("connect failure grew an action it should not have: %v", tt.Texts())
	}
}
