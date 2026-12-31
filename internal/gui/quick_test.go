package gui

import (
	"os"
	"path/filepath"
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
		{"ops@10.0.0.9", "Enter 选择认证方式后连接，不保存 · + 保存为配置"},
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
	if !tt.HasText("保存为配置") || !tt.HasText("Enter 选择认证方式后连接，不保存 · + 保存为配置") {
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
// feature, driven through a real agent and a real vault. Enter on an unsaved
// address asks which authentication to use first: nothing is dialled, and no
// temporary record is prepared, until the human picks one.
func TestQuickTempConnectionNeverReachesTheCatalogue(t *testing.T) {
	dir := t.TempDir()
	ep := testEndpoint(t)
	ag := openTestAgent(t, dir, ep)

	a := readyApp()
	attachTestServer(t, a, ep)
	t.Cleanup(func() { a.closeQuickAuth() })

	a.quick = "ops@127.0.0.1:1"
	a.quickEnter()

	// Enter no longer connects on its own: the chooser is in front, nothing
	// reached the tabs and the server prepared no record yet.
	if len(a.tabs) != 0 {
		t.Fatalf("Enter dialled before the human chose an authentication method: %+v", a.tabs)
	}
	if spec := ag.TempHostSpec("ops@127.0.0.1:1"); spec != nil {
		t.Fatalf("a temporary record was prepared before the human chose: %+v", spec)
	}
	req := a.quickAuthPending()
	if req == nil {
		t.Fatal("no authentication chooser was opened")
	}
	if req.key != "" {
		t.Fatalf("the chooser pre-picked a key %q; the human must choose one", req.key)
	}

	// Choosing a key and confirming goes through the same temporary path as
	// before, with the key that was chosen.
	req.keys = []string{"~/.ssh/id_ed25519", "~/.ssh/deploy_key"}
	pt := ui.NewTester(a.quickAuthView, 520, 400)
	pt.Frame()
	if err := pt.Click("~/.ssh/deploy_key"); err != nil {
		t.Fatal(err)
	}
	if req.key != "~/.ssh/deploy_key" {
		t.Fatalf("clicking a key did not pick it: %q", req.key)
	}
	pt.Frame()
	if err := pt.Click("用这把私钥连接"); err != nil {
		t.Fatal(err)
	}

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
	if tb.temp.Auth.Type != "key" || tb.temp.Auth.Key != expandHomePath("~/.ssh/deploy_key") {
		t.Fatalf("the connection did not use the key that was chosen: %+v", tb.temp.Auth)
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

// TestQuickChooserAsksBeforeConnecting is the user's complaint in one test: on
// the start page an unsaved address used to connect with ~/.ssh/id_ed25519
// without asking. Now Enter opens the chooser, and nothing is dialled.
func TestQuickChooserAsksBeforeConnecting(t *testing.T) {
	a := readyApp(demoHosts...)
	t.Cleanup(func() { a.closeQuickAuth() })

	a.quick = "ops@10.0.0.9"
	a.quickEnter()

	if len(a.tabs) != 0 {
		t.Fatalf("a temporary connection dialled on Enter: %+v", a.tabs)
	}
	req := a.quickAuthPending()
	if req == nil {
		t.Fatal("no authentication chooser was opened")
	}
	if req.target.kind != quickTemp || req.target.name() != "ops@10.0.0.9:22" {
		t.Fatalf("chooser target = %+v", req.target)
	}
	if req.key != "" {
		t.Fatalf("the chooser pre-picked a key %q; a key must be chosen, not defaulted", req.key)
	}
	if a.quick != "ops@10.0.0.9" {
		t.Fatalf("the typed address left the field: %q", a.quick)
	}
	if len(a.recent) != 0 {
		t.Fatalf("recent = %+v", a.recent)
	}
}

// TestQuickChooserOpensAWindow: the chooser is a window of its own (the window
// seam records what was asked for), and it names the address it will connect.
func TestQuickChooserOpensAWindow(t *testing.T) {
	a := readyApp(demoHosts...)
	t.Cleanup(func() { a.closeQuickAuth() })
	spy := &windowSpy{}
	a.newWindowFn = spy.newWindow

	a.quick = "ops@10.0.0.9"
	a.quickEnter()
	if len(spy.opts) != 1 {
		t.Fatalf("the chooser asked for %d windows, want 1", len(spy.opts))
	}
	if got := spy.opts[0].Title; got != "选择认证方式" {
		t.Fatalf("window title = %q", got)
	}
	if len(a.tabs) != 0 {
		t.Fatalf("a tab was opened: %+v", a.tabs)
	}

	// Cancelling dials nothing and leaves the typed address where it was.
	req := a.quickAuthPending()
	req.keys = []string{"~/.ssh/id_ed25519", "~/.ssh/deploy"}
	pt := ui.NewTester(a.quickAuthView, 520, 400)
	pt.Frame()
	if err := pt.Click("取消"); err != nil {
		t.Fatal(err)
	}
	if a.quickAuthPending() != nil {
		t.Fatal("cancelling left the chooser pending")
	}
	if len(a.tabs) != 0 {
		t.Fatalf("cancelling dialled: %+v", a.tabs)
	}
	if a.quick != "ops@10.0.0.9" {
		t.Fatalf("cancelling cleared the field: %q", a.quick)
	}
}

// TestQuickChooserRefusesAnEmptyChoice: 连接 with neither a key nor a password
// is reported in the chooser and dials nothing.
func TestQuickChooserRefusesAnEmptyChoice(t *testing.T) {
	a := readyApp(demoHosts...)
	t.Cleanup(func() { a.closeQuickAuth() })

	a.quick = "ops@10.0.0.9"
	a.quickEnter()
	req := a.quickAuthPending()
	req.keys = []string{"~/.ssh/id_ed25519", "~/.ssh/deploy"}

	pt := ui.NewTester(a.quickAuthView, 520, 400)
	pt.Frame()
	if err := pt.Click("用这把私钥连接"); err != nil {
		t.Fatal(err)
	}
	pt.Frame()
	if !pt.HasText("先选一把私钥，或填写私钥路径") {
		t.Fatalf("an empty choice should be reported in the chooser: %v", pt.Texts())
	}
	if len(a.tabs) != 0 {
		t.Fatalf("an empty choice dialled: %+v", a.tabs)
	}
	if a.quickAuthPending() == nil {
		t.Fatal("the chooser should still be open")
	}

	// A password that is only whitespace is refused the same way.
	req.auth = "password"
	req.pw = "   "
	pt.Frame()
	if err := pt.Click("用这个密码连接"); err != nil {
		t.Fatal(err)
	}
	pt.Frame()
	if !pt.HasText("密码不能为空") {
		t.Fatalf("an empty password should be reported: %v", pt.Texts())
	}
	if len(a.tabs) != 0 {
		t.Fatalf("an empty password dialled: %+v", a.tabs)
	}
}

// TestQuickChooserPasswordStaysOutOfTheVault: a password chosen for a
// temporary connection lives in the daemon's memory only, like the rest of the
// temporary record.
func TestQuickChooserPasswordStaysOutOfTheVault(t *testing.T) {
	dir := t.TempDir()
	ep := testEndpoint(t)
	ag := openTestAgent(t, dir, ep)

	a := readyApp()
	attachTestServer(t, a, ep)
	t.Cleanup(func() { a.closeQuickAuth() })

	a.quick = "ops@127.0.0.1:1"
	a.quickEnter()
	req := a.quickAuthPending()
	if req == nil {
		t.Fatal("no authentication chooser was opened")
	}
	req.auth = "password"
	req.pw = "s3cret"

	pt := ui.NewTester(a.quickAuthView, 520, 400)
	pt.Frame()
	if err := pt.Click("用这个密码连接"); err != nil {
		t.Fatal(err)
	}

	if len(a.tabs) != 1 {
		t.Fatalf("tabs = %+v", a.tabs)
	}
	tb := a.tabs[0]
	// The spec that comes back to the window has its literal secret stripped
	// (the same rule config_get follows); the record behind it holds the password.
	if tb.temp == nil || tb.temp.Auth.Type != "password" {
		t.Fatalf("temporary spec = %+v", tb.temp)
	}
	spec := ag.TempHostSpec(tb.host)
	if spec == nil || spec.Auth.Type != "password" || spec.Auth.PasswordRef() != "s3cret" {
		t.Fatalf("the temporary record does not hold the password that was typed: %+v", spec)
	}
	if _, ok := ag.Config().Hosts[tb.host]; ok {
		t.Fatal("a temporary connection reached the catalogue")
	}
	// A second agent opening the same vault sees nothing of it.
	ag2 := openTestAgent(t, dir, testEndpoint(t))
	if _, ok := ag2.Config().Hosts[tb.host]; ok {
		t.Fatal("a temporary connection reached the vault")
	}
	a.closeTabByID(tb.id)
}

// TestQuickKeyNamesOffersOnlyKeys: only private keys are offered, never
// public keys, ssh's own files or a stray text file.
func TestQuickKeyNamesOffersOnlyKeys(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("id_ed25519", "-----BEGIN OPENSSH PRIVATE KEY-----\nabc\n")
	write("id_rsa.pub", "ssh-rsa AAAAB3NzaC1yc2EAAA tester@host\n")
	write("work_key", "-----BEGIN RSA PRIVATE KEY-----\nabc\n")
	write("config", "Host prod\n  HostName 10.0.0.5\n")
	write("known_hosts", "10.0.0.5 ssh-ed25519 AAAA\n")
	write("notes.txt", "not a key\n")

	got := privateKeyNames(dir)
	want := []string{"id_ed25519", "work_key"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("privateKeyNames = %v, want %v", got, want)
	}
	// A missing directory is no keys at all, not a failure.
	if got := privateKeyNames(filepath.Join(dir, "nope")); len(got) != 0 {
		t.Fatalf("privateKeyNames(missing) = %v", got)
	}
}

// TestQuickKeyChoicesOffersMachineAndSavedKeys: the chooser offers the keys on
// this machine and the keys saved connections already use, without repeats.
func TestQuickKeyChoicesOffersMachineAndSavedKeys(t *testing.T) {
	dir := t.TempDir()
	ep := testEndpoint(t)
	ag := openTestAgent(t, dir, ep)
	if err := ag.UpdateConfig(func(cfg *config.Config) error {
		cfg.Hosts["deploy"] = &config.Host{
			Addr: "10.0.0.5:22", User: "deploy",
			Auth: config.Auth{Type: "key", Key: "~/.ssh/deploy_key"},
		}
		cfg.Hosts["pw"] = &config.Host{
			Addr: "10.0.0.6:22", User: "ops",
			Auth: config.Auth{Type: "password", Password: "pw"},
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	a := readyApp()
	attachTestServer(t, a, ep)

	got := a.quickKeyChoicesFrom([]string{"~/.ssh/id_ed25519"})
	want := []string{"~/.ssh/id_ed25519", "~/.ssh/deploy_key"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("choices = %v, want %v", got, want)
	}
	// A key that is both on this machine and in the catalogue is offered once,
	// however each side spells the path.
	got = a.quickKeyChoicesFrom([]string{"~/.ssh/id_ed25519", expandHomePath("~/.ssh/deploy_key")})
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("choices with a repeated key = %v, want %v", got, want)
	}
}
