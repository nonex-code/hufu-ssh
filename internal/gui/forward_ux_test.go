package gui

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/agent"
)

// --- pure helpers ---------------------------------------------------------

func TestForwardErrHint(t *testing.T) {
	cases := []struct {
		raw  string
		want string
	}{
		{"remote listen 0.0.0.0:80: ssh: tcpip-forward request denied by peer", "服务器禁止或拒绝了端口转发"},
		{"channel 3: open failed: administratively prohibited: open failed", "服务器禁止或拒绝了端口转发"},
		{"remote listen 0.0.0.0:80: request denied by peer", "服务器禁止或拒绝了端口转发"},
		{"listen 127.0.0.1:8080: listen tcp 127.0.0.1:8080: bind: address already in use", "本机端口已被占用"},
		{"remote listen 0.0.0.0:80: listen tcp 0.0.0.0:80: bind: address already in use", "服务器端口已被占用"},
		{"listen tcp 127.0.0.1:80: bind: permission denied", "端口需要特权"},
		{"dial tcp 10.0.0.9:5432: connect: connection refused", "目标不可达"},
		{"dial tcp 10.0.0.9:5432: connect: no route to host", "目标不可达"},
		{"agent 未就绪", ""},
		{"", ""},
	}
	for _, c := range cases {
		got := forwardErrHint(c.raw)
		if c.want == "" {
			if got != "" {
				t.Errorf("forwardErrHint(%q) = %q, want no hint", c.raw, got)
			}
			continue
		}
		if !strings.Contains(got, c.want) {
			t.Errorf("forwardErrHint(%q) = %q, want it to contain %q", c.raw, got, c.want)
		}
	}
}

func TestValidateForwardForm(t *testing.T) {
	good := []struct{ kind, listen, target string }{
		{agent.ForwardLocal, "127.0.0.1:8080", "10.0.0.9:5432"},
		{agent.ForwardLocal, " 127.0.0.1:8080 ", " 10.0.0.9:5432 "},
		{agent.ForwardRemote, "0.0.0.0:8080", "127.0.0.1:3000"},
		{agent.ForwardDynamic, "127.0.0.1:1080", ""},
		{agent.ForwardDynamic, "[::1]:1080", ""},
	}
	for _, c := range good {
		if msg := validateForwardForm(c.kind, c.listen, c.target); msg != "" {
			t.Errorf("validateForwardForm(%q, %q, %q) = %q, want ok", c.kind, c.listen, c.target, msg)
		}
	}
	bad := []struct {
		kind, listen, target, want string
	}{
		{agent.ForwardLocal, "127.0.0.1:8080", "", "不能为空"},
		{agent.ForwardLocal, "8080", "10.0.0.9:5432", "host:port"},
		{agent.ForwardLocal, "", "10.0.0.9:5432", "不能为空"},
		{agent.ForwardLocal, "127.0.0.1:0", "10.0.0.9:5432", "1–65535"},
		{agent.ForwardLocal, "127.0.0.1:65536", "10.0.0.9:5432", "1–65535"},
		{agent.ForwardLocal, "127.0.0.1:http", "10.0.0.9:5432", "1–65535"},
		{agent.ForwardLocal, "127.0.0.1:8080", "10.0.0.9", "host:port"},
		{agent.ForwardRemote, "0.0.0.0:8080", "127.0.0.1:99999", "1–65535"},
		{agent.ForwardDynamic, "", "", "不能为空"},
		{"bogus", "127.0.0.1:8080", "10.0.0.9:5432", "请选择转发类型"},
	}
	for _, c := range bad {
		msg := validateForwardForm(c.kind, c.listen, c.target)
		if !strings.Contains(msg, c.want) {
			t.Errorf("validateForwardForm(%q, %q, %q) = %q, want it to contain %q", c.kind, c.listen, c.target, msg, c.want)
		}
	}
}

func TestParseForwardPolicy(t *testing.T) {
	yes := parseForwardPolicy("allowtcpforwarding yes\ngatewayports no\nallowstreamlocalforwarding yes\n", nil)
	if yes.kind != forwardPolicyAllowed || !yes.allows(agent.ForwardRemote) || yes.gatewayPorts != "no" {
		t.Errorf("yes = %+v", yes)
	}
	all := parseForwardPolicy("ALLOWTCPFORWARDING ALL\r\nGatewayPorts clientspecified\r\n", nil)
	if all.kind != forwardPolicyAllowed || all.gatewayPorts != "clientspecified" {
		t.Errorf("all = %+v", all)
	}
	local := parseForwardPolicy("allowtcpforwarding local\n", nil)
	if local.kind != forwardPolicyLocalOnly || !local.allows(agent.ForwardLocal) ||
		!local.allows(agent.ForwardDynamic) || local.allows(agent.ForwardRemote) {
		t.Errorf("local = %+v", local)
	}
	remote := parseForwardPolicy("allowtcpforwarding remote\n", nil)
	if remote.kind != forwardPolicyRemoteOnly || !remote.allows(agent.ForwardRemote) ||
		remote.allows(agent.ForwardLocal) || remote.allows(agent.ForwardDynamic) {
		t.Errorf("remote = %+v", remote)
	}
	denied := parseForwardPolicy("allowtcpforwarding no\n", nil)
	if denied.kind != forwardPolicyDenied || !denied.blocksAll() ||
		denied.allows(agent.ForwardLocal) || denied.allows(agent.ForwardRemote) || denied.allows(agent.ForwardDynamic) {
		t.Errorf("denied = %+v", denied)
	}
	unknown := parseForwardPolicy("", errors.New("sshd: command not found"))
	if unknown.kind != forwardPolicyUnknown || !unknown.allows(agent.ForwardLocal) ||
		!unknown.allows(agent.ForwardRemote) || !unknown.allows(agent.ForwardDynamic) {
		t.Errorf("unknown must not block any kind: %+v", unknown)
	}
}

// --- pane behaviour -------------------------------------------------------

func forwardUXApp(tb *terminalTab) *App {
	a := readyApp(demoHosts...)
	a.tabs = []*terminalTab{tb}
	a.activeTab = 0
	return a
}

func stubForwardHooks(tb *terminalTab, out string, err error, seen *[]string) {
	st := forwardStateOf(tb)
	st.hooks = &forwardHooks{exec: func(ctx context.Context, host, command string) (string, error) {
		if seen != nil {
			*seen = append(*seen, host+"|"+command)
		}
		return out, err
	}}
}

func TestForwardPolicyProbeOnOpen(t *testing.T) {
	tb := &terminalTab{id: 1, host: "prod", forwardPane: newForwardPane()}
	var seen []string
	stubForwardHooks(tb, "allowtcpforwarding local\ngatewayports no\n", nil, &seen)
	a := forwardUXApp(tb)
	a.showForward(tb)

	if len(seen) != 1 {
		t.Fatalf("opening the pane probed %d times, want 1: %v", len(seen), seen)
	}
	if !strings.HasPrefix(seen[0], "prod|") || !strings.Contains(seen[0], "sshd -T") ||
		!strings.Contains(seen[0], "allowtcpforwarding") || !strings.Contains(seen[0], "gatewayports") {
		t.Fatalf("probe command = %q", seen[0])
	}
	if got := forwardStateOf(tb).policy.kind; got != forwardPolicyLocalOnly {
		t.Fatalf("policy = %v, want local only", got)
	}

	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()
	for _, want := range []string{"服务器仅允许本地转发", "AllowTcpForwarding local", "GatewayPorts no"} {
		if !tt.HasText(want) {
			t.Fatalf("banner missing %q: %v", want, tt.Texts())
		}
	}

	// The -R card is blocked: a click must not select it.
	if err := tt.Click("-D 动态（SOCKS5）"); err != nil {
		t.Fatalf("click -D: %v", err)
	}
	tt.Frame()
	if forwardStateOf(tb).kind != agent.ForwardDynamic {
		t.Fatalf("kind after clicking -D = %q", forwardStateOf(tb).kind)
	}
	if err := tt.Click("-R 远程转发"); err != nil {
		t.Fatalf("click -R: %v", err)
	}
	tt.Frame()
	if forwardStateOf(tb).kind != agent.ForwardDynamic {
		t.Fatalf("the blocked -R card was selected: kind = %q", forwardStateOf(tb).kind)
	}
	if err := tt.Click("-L 本地转发"); err != nil {
		t.Fatalf("click -L: %v", err)
	}
	tt.Frame()
	if forwardStateOf(tb).kind != agent.ForwardLocal {
		t.Fatalf("kind after clicking -L = %q", forwardStateOf(tb).kind)
	}
}

func TestForwardPolicyDeniedDisablesStart(t *testing.T) {
	tb := &terminalTab{id: 1, host: "prod", forwardPane: newForwardPane()}
	stubForwardHooks(tb, "allowtcpforwarding no\ngatewayports no\n", nil, nil)
	a := forwardUXApp(tb)
	a.showForward(tb)

	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()
	for _, want := range []string{"服务器禁止端口转发", "sshd_config", "服务器策略不允许"} {
		if !tt.HasText(want) {
			t.Fatalf("denied banner missing %q: %v", want, tt.Texts())
		}
	}
	if err := tt.Click("开始转发"); err != nil {
		// A disabled control can refuse the synthetic click outright.
		t.Logf("click on the disabled start button: %v", err)
	}
	tt.Frame()
	if tt.HasText("agent 未就绪") {
		t.Fatal("the disabled start button still submitted the form")
	}
	if len(tb.forwardPane.list) != 0 {
		t.Fatalf("a forward was opened while the server forbids them: %d", len(tb.forwardPane.list))
	}
}

func TestForwardPolicyUnknownAndRecheck(t *testing.T) {
	tb := &terminalTab{id: 1, host: "prod", forwardPane: newForwardPane()}
	calls := 0
	forwardStateOf(tb).hooks = &forwardHooks{exec: func(ctx context.Context, host, command string) (string, error) {
		calls++
		if calls == 1 {
			return "", errors.New("sshd: command not found")
		}
		return "allowtcpforwarding yes\n", nil
	}}
	a := forwardUXApp(tb)
	a.showForward(tb)

	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()
	if !tt.HasText("未能读取服务器 sshd 配置") {
		t.Fatalf("unknown banner missing: %v", tt.Texts())
	}
	if err := tt.Click("重新检测"); err != nil {
		t.Fatalf("click 重新检测: %v", err)
	}
	tt.Frame()
	if !tt.HasText("服务器允许端口转发") {
		t.Fatalf("re-check did not update the banner: %v", tt.Texts())
	}
	if calls != 2 {
		t.Fatalf("probe ran %d times, want 2", calls)
	}
}

func TestForwardKindCardsChangeForm(t *testing.T) {
	tb := &terminalTab{id: 1, host: "prod", forwardPane: newForwardPane()}
	a := forwardUXApp(tb)
	tb.forwardPane.open = true
	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()

	for _, want := range []string{"-L 本地转发", "-R 远程转发", "-D 动态（SOCKS5）", "本机监听地址", "目标（服务器可达）"} {
		if !tt.HasText(want) {
			t.Fatalf("local form missing %q: %v", want, tt.Texts())
		}
	}
	if tt.HasText("目标（本机可达）") {
		t.Fatalf("the local form shows the remote target label: %v", tt.Texts())
	}

	if err := tt.Click("-R 远程转发"); err != nil {
		t.Fatalf("click -R: %v", err)
	}
	tt.Frame()
	if got := forwardStateOf(tb).kind; got != agent.ForwardRemote {
		t.Fatalf("kind = %q, want remote", got)
	}
	for _, want := range []string{"服务器监听地址", "目标（本机可达）"} {
		if !tt.HasText(want) {
			t.Fatalf("remote form missing %q: %v", want, tt.Texts())
		}
	}
	if tt.HasText("目标（服务器可达）") {
		t.Fatalf("the remote form still shows the local target label: %v", tt.Texts())
	}

	if err := tt.Click("-D 动态（SOCKS5）"); err != nil {
		t.Fatalf("click -D: %v", err)
	}
	tt.Frame()
	if !tt.HasText("本机监听（SOCKS5）") {
		t.Fatalf("dynamic form missing its listen label: %v", tt.Texts())
	}
	if tt.HasText("目标（服务器可达）") || tt.HasText("目标（本机可达）") {
		t.Fatalf("the dynamic form must not ask for a target: %v", tt.Texts())
	}
}

func TestForwardFormInlineValidation(t *testing.T) {
	tb := &terminalTab{id: 1, host: "prod", forwardPane: newForwardPane()}
	a := forwardUXApp(tb)
	tb.forwardPane.open = true
	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()

	msg := validateForwardForm(agent.ForwardLocal, "127.0.0.1:8080", "")
	if !strings.Contains(msg, "不能为空") {
		t.Fatalf("default local form without a target: %q", msg)
	}
	forwardStateOf(tb).formErr = msg
	tt.Frame()
	if !tt.HasText(msg) {
		t.Fatalf("inline validation is not shown: %v", tt.Texts())
	}
	r, ok := tt.Find(msg)
	if !ok {
		t.Fatalf("inline validation is not in the tree: %v", tt.Texts())
	}
	if inkIn(tt.Image(), r) == 0 {
		t.Fatalf("inline validation %q draws no pixel", msg)
	}
}

func TestForwardErrorTranslatedWithRawToggle(t *testing.T) {
	tb := &terminalTab{id: 1, host: "prod", forwardPane: newForwardPane()}
	a := forwardUXApp(tb)
	tb.forwardPane.open = true
	raw := "remote listen 0.0.0.0:80: ssh: tcpip-forward request denied by peer"
	forwardStateOf(tb).err = raw
	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()

	if !tt.HasText("服务器禁止或拒绝了端口转发") {
		t.Fatalf("translated error missing: %v", tt.Texts())
	}
	if tt.HasText("tcpip-forward request denied by peer") {
		t.Fatalf("the raw error should be folded at first: %v", tt.Texts())
	}
	if err := tt.Click("显示原文"); err != nil {
		t.Fatalf("click 显示原文: %v", err)
	}
	tt.Frame()
	if !tt.HasText("tcpip-forward request denied by peer") {
		t.Fatalf("the raw error did not unfold: %v", tt.Texts())
	}
	if err := tt.Click("收起原文"); err != nil {
		t.Fatalf("click 收起原文: %v", err)
	}
	tt.Frame()
	if tt.HasText("tcpip-forward request denied by peer") {
		t.Fatalf("the raw error did not fold back: %v", tt.Texts())
	}

	// An error the translator does not know is shown as it came.
	forwardStateOf(tb).err = "agent 未就绪"
	tt.Frame()
	if !tt.HasText("agent 未就绪") {
		t.Fatalf("unknown error was swallowed: %v", tt.Texts())
	}
}

func TestForwardListShowsConfiguredRules(t *testing.T) {
	tb := &terminalTab{id: 1, host: "prod", forwardPane: newForwardPane()}
	a := forwardUXApp(tb)
	tb.forwardPane.open = true
	forwardStateOf(tb).config = []*configForward{
		{kind: "local", listen: "127.0.0.1:5432", target: "10.0.0.9:5432"},
		{kind: "remote", listen: "0.0.0.0:8080", target: "127.0.0.1:3000",
			err: "remote listen 0.0.0.0:8080: ssh: tcpip-forward request denied by peer"},
	}
	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()
	for _, want := range []string{"来自配置", "127.0.0.1:5432", "10.0.0.9:5432", "启动中…", "服务器禁止或拒绝了端口转发"} {
		if !tt.HasText(want) {
			t.Fatalf("configured list missing %q: %v", want, tt.Texts())
		}
	}
	if tt.HasText("还没有转发规则") {
		t.Fatalf("the empty-state hint is shown with rules in the list: %v", tt.Texts())
	}
}

func TestForwardStopDropsTheRow(t *testing.T) {
	tb := &terminalTab{id: 1, host: "prod", forwardPane: newForwardPane()}
	a := forwardUXApp(tb)
	tb.forwardPane.open = true
	// A zero-value Forward is enough for the row: the badge, status and the
	// panel open, and Close is safe on it.
	tb.forwardPane.list = []*forwardHandle{{}}
	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()
	if !tt.HasText("运行中") {
		t.Fatalf("live row has no status: %v", tt.Texts())
	}
	// A rule is a list entry only: 停止 lives in the panel the row opens
	// (#533 原则 2).
	if tt.HasText("停止") {
		t.Fatalf("a folded rule already shows 停止: %v", tt.Texts())
	}
	row := mustFind(t, tt, "运行中")
	if err := tt.Click("运行中"); err != nil {
		t.Fatalf("open the rule's panel: %v", err)
	}
	tt.Frame()
	stop := mustFind(t, tt, "停止")
	if stop.Y <= row.Y {
		t.Errorf("停止 (y=%.0f) is not under its rule (y=%.0f)", stop.Y, row.Y)
	}
	if err := tt.Click("停止"); err != nil {
		t.Fatalf("click 停止: %v", err)
	}
	tt.Frame()
	if len(tb.forwardPane.list) != 0 {
		t.Fatalf("the stopped row is still listed: %d", len(tb.forwardPane.list))
	}
	if !tt.HasText("还没有转发规则") {
		t.Fatalf("empty state did not come back: %v", tt.Texts())
	}
}

// --- pixel and layout checks ---------------------------------------------

func TestForwardPaneInkAtBothSizes(t *testing.T) {
	sizes := []struct {
		name string
		w, h int
	}{
		{"1200x900", 1200, 900},
		{"900x600", 900, 600},
	}
	for _, size := range sizes {
		t.Run(size.name, func(t *testing.T) {
			tb := &terminalTab{id: 1, host: "prod", forwardPane: newForwardPane()}
			a := forwardUXApp(tb)
			tb.forwardPane.open = true
			st := forwardStateOf(tb)
			st.policy = parseForwardPolicy("allowtcpforwarding yes\ngatewayports no\n", nil)
			st.err = "listen 127.0.0.1:8080: listen tcp 127.0.0.1:8080: bind: address already in use"
			st.config = []*configForward{{kind: "dynamic", listen: "127.0.0.1:1080"}}
			tt := ui.NewTester(a.view, size.w, size.h)
			tt.Frame()

			labels := []string{
				"端口转发", "重新检测", "服务器允许端口转发",
				"-L 本地转发", "-R 远程转发", "-D 动态（SOCKS5）",
				"本机监听地址", "目标（服务器可达）", "开始转发",
				"本机端口已被占用", "来自配置 · 启动中…", "-D",
			}
			rects := map[string]ui.Rect{}
			for _, label := range labels {
				r, ok := tt.Find(label)
				if !ok {
					t.Errorf("%s: %q is not in the tree", size.name, label)
					continue
				}
				rects[label] = r
				if ink := inkIn(tt.Image(), r); ink == 0 {
					t.Errorf("%s: %q takes %.0fx%.0f at (%.0f,%.0f) but draws no pixel",
						size.name, label, r.W, r.H, r.X, r.Y)
				}
				if r.X < 0 || r.X+r.W > float32(size.w) || r.Y < 0 || r.Y+r.H > float32(size.h) {
					t.Errorf("%s: %q is clipped at (%.0f,%.0f %.0fx%.0f)",
						size.name, label, r.X, r.Y, r.W, r.H)
				}
			}

			// The three cards sit side by side on one row, in order, with
			// room between them: nothing is squeezed off the window.
			titles := []string{"-L 本地转发", "-R 远程转发", "-D 动态（SOCKS5）"}
			for i := 1; i < len(titles); i++ {
				prev, ok1 := rects[titles[i-1]]
				cur, ok2 := rects[titles[i]]
				if !ok1 || !ok2 {
					continue
				}
				if cur.X <= prev.X+prev.W {
					t.Errorf("%s: card titles %q and %q overlap: %+v vs %+v",
						size.name, titles[i-1], titles[i], prev, cur)
				}
				if diff := cur.Y - prev.Y; diff > 2 || diff < -2 {
					t.Errorf("%s: cards are not on one row: %q y=%.0f, %q y=%.0f",
						size.name, titles[i-1], prev.Y, titles[i], cur.Y)
				}
			}
		})
	}
}

func TestForwardPaneEnglishHasNoChinese(t *testing.T) {
	tb := &terminalTab{id: 1, host: "prod", forwardPane: newForwardPane()}
	a := forwardUXApp(tb)
	setLanguage("en")
	t.Cleanup(func() { setLanguage("zh") })
	tb.forwardPane.open = true
	st := forwardStateOf(tb)
	st.policy = parseForwardPolicy("allowtcpforwarding local\ngatewayports no\n", nil)
	st.err = "remote listen 0.0.0.0:80: ssh: tcpip-forward request denied by peer"
	st.formErr = validateForwardForm(agent.ForwardLocal, "127.0.0.1:8080", "")
	st.config = []*configForward{{kind: "local", listen: "127.0.0.1:5432", target: "10.0.0.9:5432"}}
	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()
	for _, text := range tt.Texts() {
		if containsHan(text) {
			t.Errorf("Chinese leaked into the English forwarding pane: %q", text)
		}
	}
}
