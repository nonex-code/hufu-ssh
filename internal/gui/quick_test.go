package gui

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/config"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

func TestClassifyQuick(t *testing.T) {
	hosts := []proto.HostInfo{
		{Alias: "prod", User: "deploy", Addr: "10.0.0.5:22"},
		{Alias: "staging", User: "ci", Addr: "10.0.0.9:22"},
	}
	cases := []struct {
		in   string
		kind quickKind
		name string // alias for the saved kinds, user@host:port for temp
	}{
		{"", quickEmpty, ""},
		{"   ", quickEmpty, ""},
		{"prod", quickSavedAlias, "prod"},
		{"deploy@10.0.0.5:22", quickSavedAddr, "prod"}, // exactly the saved login and address
		{"deploy@10.0.0.5", quickSavedAddr, "prod"},    // the port default makes it the same host
		{"ops@10.0.0.9", quickTemp, "ops@10.0.0.9:22"}, // the saved host logs in as someone else
		{"deploy@10.0.0.5:2222", quickTemp, "deploy@10.0.0.5:2222"},
		{"10.0.0.5:2200", quickTemp, osUser() + "@10.0.0.5:2200"},
		{":22", quickBad, ""},
		{"foo bar", quickBad, ""},
		{"user@", quickBad, ""},
	}
	for _, c := range cases {
		got := classifyQuick(c.in, hosts)
		if got.kind != c.kind {
			t.Errorf("%q: kind = %v, want %v", c.in, got.kind, c.kind)
			continue
		}
		switch got.kind {
		case quickSavedAlias, quickSavedAddr:
			if got.alias != c.name {
				t.Errorf("%q: alias = %q, want %q", c.in, got.alias, c.name)
			}
		case quickTemp:
			if got.name() != c.name {
				t.Errorf("%q: name = %q, want %q", c.in, got.name(), c.name)
			}
		}
	}
}

func TestQuickHintFollowsTheField(t *testing.T) {
	a := readyApp(demoHosts...)
	cases := []struct {
		typed string
		want  string
	}{
		{"", "输入 user@host 后按 Enter 连接；+ 新建配置"},
		{"prod", "Enter 打开已保存的连接 prod"},
		{"deploy@10.0.0.5", "Enter 打开已保存的连接 prod"},
		{"ops@10.0.0.9", "Enter 直接连接，不保存 · + 保存为配置"},
		{"foo bar", "写不成连接，改成 user@host 或 user@host:端口"},
	}
	for _, c := range cases {
		a.quick = c.typed
		if got := a.quickHint(demoHosts); got != c.want {
			t.Errorf("quick %q hint = %q, want %q", c.typed, got, c.want)
		}
	}
}

func TestQuickEnterOpensSavedConnection(t *testing.T) {
	a := readyApp(demoHosts...)
	a.quick = "prod"
	a.quickEnter()

	if len(a.tabs) != 1 || a.tabs[0].host != "prod" || a.tabs[0].temp != nil {
		t.Fatalf("tabs = %+v", a.tabs)
	}
	if len(a.recent) != 1 || a.recent[0].Alias != "prod" {
		t.Fatalf("recent = %+v", a.recent)
	}
	if a.quick != "" {
		t.Fatalf("the field should be cleared, got %q", a.quick)
	}
}

func TestQuickEnterOnSavedAddressSaysWhichAlias(t *testing.T) {
	a := readyApp(demoHosts...)
	a.quick = "deploy@10.0.0.5"
	a.quickEnter()

	if len(a.tabs) != 1 || a.tabs[0].host != "prod" || a.tabs[0].temp != nil {
		t.Fatalf("tabs = %+v", a.tabs)
	}
	if !strings.Contains(a.flash, "prod") {
		t.Fatalf("the flash should name the saved connection, got %q", a.flash)
	}
}

func TestQuickEnterRefusesTextItCannotRead(t *testing.T) {
	a := readyApp(demoHosts...)
	a.quick = "foo bar"
	a.quickEnter()

	if len(a.tabs) != 0 {
		t.Fatalf("nothing should be dialled: %+v", a.tabs)
	}
	if a.flashStyle != flashWarning || !strings.Contains(a.flash, "foo bar") {
		t.Fatalf("flash = %q (style %v)", a.flash, a.flashStyle)
	}
}

func TestQuickPlusOnSavedAliasEditsIt(t *testing.T) {
	a := readyApp(demoHosts...)
	a.quick = "prod"
	a.quickPlus()
	if a.editAlias != "prod" {
		t.Fatalf("editAlias = %q", a.editAlias)
	}
}

func TestStartPageButtonAndHintFollowTheField(t *testing.T) {
	a := readyApp(demoHosts...)
	tt := ui.NewTester(a.view, 1000, 700)
	if !tt.HasText("添加服务器") {
		t.Fatalf("an empty field keeps the add-server button: %v", tt.Texts())
	}

	a.quick = "ops@10.0.0.9"
	tt.Frame()
	if !tt.HasText("保存为配置") || !tt.HasText("Enter 直接连接，不保存 · + 保存为配置") {
		t.Fatalf("a typed address should offer saving: %v", tt.Texts())
	}
	if tt.HasText("添加服务器") {
		t.Fatal("the button should not still say add-server while there is text")
	}

	a.quick = "prod"
	tt.Frame()
	if !tt.HasText("Enter 打开已保存的连接 prod") || !tt.HasText("编辑连接") {
		t.Fatalf("a saved alias should offer editing: %v", tt.Texts())
	}
}

// TestQuickTempConnectionNeverReachesTheCatalogue is the whole point of the
// feature, driven through a real agent and a real vault.
func TestQuickTempConnectionNeverReachesTheCatalogue(t *testing.T) {
	dir := t.TempDir()
	ep := testEndpoint(t)
	ag := openTestAgent(t, dir, ep)

	a := readyApp()
	a.opts.Endpoint = ep
	a.mu.Lock()
	a.ag = ag
	a.mu.Unlock()

	a.quick = "ops@127.0.0.1:1"
	a.quickEnter()

	if len(a.tabs) != 1 {
		t.Fatalf("tabs = %+v", a.tabs)
	}
	tb := a.tabs[0]
	if tb.temp == nil || tb.host != "ops@127.0.0.1:1" {
		t.Fatalf("tab = host %q temp %+v", tb.host, tb.temp)
	}
	if tb.temp.Addr != "127.0.0.1:1" || tb.temp.HostKey != "tofu" || tb.temp.User != "ops" {
		t.Fatalf("prepared spec = %+v", tb.temp)
	}
	// Nothing was saved: the catalogue has no such host, and the recent list
	// (which survives a restart) must not carry the dead alias either.
	if _, ok := ag.Config().Hosts[tb.host]; ok {
		t.Fatal("a temporary connection reached the catalogue")
	}
	if len(ag.Config().Hosts) != 0 {
		t.Fatalf("catalogue grew: %v", ag.Config().Aliases())
	}
	for _, r := range a.recent {
		if r.Alias == tb.host {
			t.Fatalf("a temporary alias reached the recent list: %+v", a.recent)
		}
	}

	// The dial itself fails (nothing listens on 127.0.0.1:1) on its own
	// goroutine; that the daemon resolves the alias at all is covered in
	// internal/daemon, where the wire ops are.

	// Closing the last tab forgets the record: the same address can be typed
	// again under the same name instead of being suffixed.
	a.closeTabByID(tb.id)
	alias, err := ag.RegisterTempHost("ops@127.0.0.1:1", &config.Host{
		User: "ops", Addr: "127.0.0.1:1", Auth: config.Auth{Type: "key", Key: "/k"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if alias != "ops@127.0.0.1:1" {
		t.Fatalf("the alias was not forgotten: %q", alias)
	}
	ag.ForgetTempHost(alias)
}
