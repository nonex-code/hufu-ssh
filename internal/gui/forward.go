package gui

import (
	"context"
	"fmt"
	"net"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/agent"
	"github.com/nonex-code/hufu-ssh/internal/client"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// forwardProbeScript asks sshd for its effective configuration (-T): the one
// setting that decides whether a tunnel may open at all, and the one that
// decides whether a -R listener on 0.0.0.0 is reachable from outside. Anything
// missing on the host (no sshd binary, no permission, a restricted shell)
// leaves the policy unknown instead of failing the pane.
const forwardProbeScript = `sshd -T 2>/dev/null | grep -iE '^(allowtcpforwarding|gatewayports|allowstreamlocalforwarding)'`

// forwardProbeTimeout is the OpExec timeout in seconds; sshd -T answers at
// once, the cap only stops a wedged host from holding the banner in 检测中.
const forwardProbeTimeout = 10

// forwardProbeMaxBytes caps the probe output: at most three short lines.
const forwardProbeMaxBytes int64 = 8 << 10

// forwardPane is the tunnel panel of one session tab (issue #36). Everything
// that changes as the user works sits behind forwardState: the pane is
// embedded in terminalTab, which has a size budget (perf_test.go), so the
// newest state lives on the heap as the ops pane does.
type forwardPane struct {
	open bool
	// st is the form, the policy probe and the saved rules.
	st *forwardState
	// list is the live tunnels; stopForward indexes into it.
	list []*agent.Forward
}

// forwardState is the heap half of forwardPane.
type forwardState struct {
	// kind, listen and target are the form.
	kind   string
	listen string
	target string
	// err is the raw error of the last start attempt; formErr is the inline
	// validation message. showErrRaw unfolds the original under the hint.
	err        string
	formErr    string
	showErrRaw bool
	// fromConfig marks the live forwards that came from a host's saved rules.
	fromConfig map[*agent.Forward]bool
	// config keeps the saved rules themselves, so one still starting or one
	// that failed is shown with its 来自配置 badge too.
	config []*configForward
	// policy is what the host's sshd allowed when last probed. The zero value
	// means nothing is known yet: unknown, so nothing is blocked.
	policy    forwardPolicy
	probeBusy bool
	probeGen  int
	// hooks is the headless-test seam; nil means a.forwardExec.
	hooks *forwardHooks
	// openRow is the one rule whose panel is open under it ("" for none):
	// the list lists rules only and a click opens what belongs to one
	// (#533 原则 2).
	openRow string
}

// configForward is one saved tunnel rule from the host's vault entry.
type configForward struct {
	kind, listen, target string
	fwd                  *agent.Forward
	err                  string
}

func newForwardPane() forwardPane {
	return forwardPane{st: &forwardState{kind: agent.ForwardLocal, listen: "127.0.0.1:8080"}}
}

// forwardStateOf returns the pane's heap state, creating the defaults on first
// use so a zero-value pane still works.
func forwardStateOf(tb *terminalTab) *forwardState {
	if tb.forwardPane.st == nil {
		tb.forwardPane.st = &forwardState{kind: agent.ForwardLocal, listen: "127.0.0.1:8080"}
	}
	return tb.forwardPane.st
}

func (a *App) showForward(tb *terminalTab) {
	tb.filesPane.open = false
	tb.monitorPane.open = false
	tb.containerPane.open = false
	tb.closeSystem()
	tb.closeScript()
	tb.closeOps()
	a.stopMonitor(tb)
	tb.forwardPane.open = true
	a.probeForwardPolicy(tb)
	a.invalidate()
}

func (a *App) showFiles(tb *terminalTab) {
	tb.forwardPane.open = false
	tb.containerPane.open = false
	tb.closeSystem()
	tb.closeScript()
	tb.closeOps()
	a.stopMonitor(tb)
	a.toggleFiles(tb)
}

func (a *App) showTerminal(tb *terminalTab) {
	tb.filesPane.open = false
	tb.forwardPane.open = false
	tb.containerPane.open = false
	tb.closeSystem()
	tb.closeScript()
	tb.closeOps()
	// The monitor owns the pane while it samples: leave it, or the view
	// keeps showing it (it is checked before the terminal).
	a.stopMonitor(tb)
	a.invalidate()
}

// ── server forwarding policy ───────────────────────────────────────────────

// forwardPolicyKind is the banner's state, distilled from AllowTcpForwarding.
type forwardPolicyKind uint8

const (
	forwardPolicyUnknown    forwardPolicyKind = iota
	forwardPolicyAllowed                      // yes | all
	forwardPolicyLocalOnly                    // local: -L and -D only
	forwardPolicyRemoteOnly                   // remote: -R only
	forwardPolicyDenied                       // no: every kind is blocked
)

// forwardPolicy is what sshd -T said about port forwarding on the host.
type forwardPolicy struct {
	kind         forwardPolicyKind
	allowTCP     string // the raw AllowTcpForwarding value, e.g. "yes", "local"
	gatewayPorts string // the raw GatewayPorts value; "" when the probe did not say
}

// forwardHooks is the seam a headless test replaces: exec runs one read-only
// probe on the host through OpExec. Production leaves it nil and forwardExec
// is used.
type forwardHooks struct {
	exec func(ctx context.Context, host, command string) (string, error)
}

func (a *App) forwardHooksFor(tb *terminalTab) forwardHooks {
	h := forwardHooks{}
	if st := tb.forwardPane.st; st != nil && st.hooks != nil {
		h = *st.hooks
	}
	if h.exec == nil {
		h.exec = a.forwardExec
	}
	return h
}

// forwardExec runs the sshd probe as one OpExec with source=gui, the same path
// the container and ops panes take. A non-zero exit comes back as an error;
// the parser turns that into "unknown" rather than an error banner.
func (a *App) forwardExec(ctx context.Context, host, command string) (string, error) {
	resp := client.Call(ctx, a.opts.Endpoint, proto.Request{
		Op:       proto.OpExec,
		Source:   proto.SourceGUI,
		Tool:     "forward_probe",
		Host:     host,
		Command:  []string{command},
		Timeout:  forwardProbeTimeout,
		MaxBytes: forwardProbeMaxBytes,
	})
	if resp.Error != nil {
		return "", fmt.Errorf("%s", resp.Error.Message)
	}
	if resp.ExitCode != nil && *resp.ExitCode != 0 {
		msg := strings.TrimSpace(resp.Stderr)
		if msg == "" {
			msg = "exit " + strconv.Itoa(*resp.ExitCode)
		}
		return resp.Stdout, fmt.Errorf("%s", msg)
	}
	return resp.Stdout, nil
}

// probeForwardPolicy asks the host's sshd what it allows and applies the
// answer to the banner. Any failure lands on "unknown": the panel never claims
// a forward is impossible when it could not read the configuration.
func (a *App) probeForwardPolicy(tb *terminalTab) {
	st := forwardStateOf(tb)
	st.probeGen++
	gen := st.probeGen
	st.probeBusy = true
	hooks := a.forwardHooksFor(tb)
	host := tb.host
	a.invalidate()

	work := func() forwardPolicy {
		out, err := hooks.exec(context.Background(), host, forwardProbeScript)
		return parseForwardPolicy(out, err)
	}
	apply := func(p forwardPolicy) {
		if st.probeGen != gen {
			return
		}
		st.probeBusy = false
		st.policy = p
		a.invalidate()
	}
	if a.window() == nil {
		// Headless: a test that stubs the hooks wants its answer before it
		// frames; one that does not has no daemon to ask, so the probe stops
		// here with the policy left unknown.
		if st.hooks == nil {
			st.probeBusy = false
			return
		}
		apply(work())
		return
	}
	go func() {
		p := work()
		a.onMain(func() { apply(p) })
	}()
}

// parseForwardPolicy reads the sshd -T lines the probe kept. It is pure so the
// states are unit tested without a host. A non-nil err only matters when the
// output said nothing: "unknown" is the safe answer.
func parseForwardPolicy(out string, err error) forwardPolicy {
	p := forwardPolicy{}
	_ = err
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(strings.TrimSpace(line))
		if len(f) < 2 {
			continue
		}
		switch strings.ToLower(f[0]) {
		case "allowtcpforwarding":
			p.allowTCP = strings.ToLower(f[1])
		case "gatewayports":
			p.gatewayPorts = strings.ToLower(f[1])
		}
	}
	switch p.allowTCP {
	case "yes", "all":
		p.kind = forwardPolicyAllowed
	case "local":
		p.kind = forwardPolicyLocalOnly
	case "remote":
		p.kind = forwardPolicyRemoteOnly
	case "no":
		p.kind = forwardPolicyDenied
	default:
		p.kind = forwardPolicyUnknown
	}
	return p
}

// allows reports whether the server's policy lets this tunnel kind open.
// Unknown allows everything: the panel does not pre-emptively block a tunnel
// it could not get an answer about.
func (p forwardPolicy) allows(kind string) bool {
	switch p.kind {
	case forwardPolicyLocalOnly:
		return kind == agent.ForwardLocal || kind == agent.ForwardDynamic
	case forwardPolicyRemoteOnly:
		return kind == agent.ForwardRemote
	case forwardPolicyDenied:
		return false
	}
	return true
}

// blocksAll reports whether the server forbids every kind of forward.
func (p forwardPolicy) blocksAll() bool { return p.kind == forwardPolicyDenied }

// forwardPolicyTitle is the banner's headline.
func forwardPolicyTitle(p forwardPolicy) string {
	switch p.kind {
	case forwardPolicyAllowed:
		return tr("服务器允许端口转发")
	case forwardPolicyLocalOnly:
		return tr("服务器仅允许本地转发（-L/-D），-R 不可用")
	case forwardPolicyRemoteOnly:
		return tr("服务器仅允许远程转发（-R），-L/-D 不可用")
	case forwardPolicyDenied:
		return tr("服务器禁止端口转发（AllowTcpForwarding no）")
	default:
		return tr("未能读取服务器 sshd 配置（转发可能可用，也可能被禁）")
	}
}

// forwardPolicyHint is the banner's second line: what to do about the state.
func forwardPolicyHint(p forwardPolicy) string {
	switch p.kind {
	case forwardPolicyLocalOnly:
		return tr("AllowTcpForwarding local：-L 和 -D 可用，-R 已禁用。")
	case forwardPolicyRemoteOnly:
		return tr("AllowTcpForwarding remote：-R 可用，-L 和 -D 已禁用。")
	case forwardPolicyDenied:
		return tr("请在服务器的 sshd_config 中设置 AllowTcpForwarding yes 并重载 sshd，或联系管理员。")
	case forwardPolicyUnknown:
		return tr("转发可能可用，也可能被禁；点「重新检测」重试。")
	}
	return ""
}

// forwardGatewayHint explains GatewayPorts when sshd told us its value, since
// a -R listener on 0.0.0.0 only reaches the outside when it is yes or
// clientspecified.
func forwardGatewayHint(p forwardPolicy) string {
	switch p.gatewayPorts {
	case "yes":
		return tr("GatewayPorts yes：-R 绑定 0.0.0.0 时对外可用")
	case "clientspecified":
		return tr("GatewayPorts clientspecified：-R 按填写的地址绑定")
	case "no":
		return tr("GatewayPorts no：-R 填 0.0.0.0 时服务器仍只绑 127.0.0.1")
	}
	return ""
}

// forwardPolicyColor is the banner's accent, shared with its border and icon.
func forwardPolicyColor(p forwardPolicy, t *ui.Theme) ui.Color {
	switch p.kind {
	case forwardPolicyAllowed:
		return t.Success
	case forwardPolicyDenied:
		return t.Danger
	case forwardPolicyLocalOnly, forwardPolicyRemoteOnly:
		return t.Warning
	}
	return t.TextMuted
}

// ── form: validation, copy and labels ─────────────────────────────────────

// forwardKindCard is the copy of one tunnel type: the three cards and their
// examples live together so adding a kind is one entry.
type forwardKindCard struct {
	kind    string
	title   string
	desc    string
	diagram string
	example string
}

var forwardKindCards = []forwardKindCard{
	{
		kind:    agent.ForwardLocal,
		title:   "-L 本地转发",
		desc:    "在本机监听一个端口，经服务器转发到目标（目标在服务器视角可达）。",
		diagram: "本机监听 → 服务器 → 目标",
		example: "例：本机 127.0.0.1:5432 → 服务器侧 10.0.0.9:5432",
	},
	{
		kind:    agent.ForwardRemote,
		title:   "-R 远程转发",
		desc:    "在服务器上监听一个端口，转发回本机的目标（目标在本机视角可达）。",
		diagram: "服务器监听 → 本机 → 目标",
		example: "例：服务器 0.0.0.0:8080 → 本机 127.0.0.1:3000",
	},
	{
		kind:    agent.ForwardDynamic,
		title:   "-D 动态（SOCKS5）",
		desc:    "在本机监听一个端口作为 SOCKS5 代理，无需目标。",
		diagram: "本机监听（SOCKS5）→ 经服务器出站",
		example: "例：浏览器代理 127.0.0.1:1080 → 任意目标",
	},
}

// forwardListenLabel is the listen field's label in this kind's point of view.
func forwardListenLabel(kind string) string {
	switch kind {
	case agent.ForwardRemote:
		return tr("服务器监听地址")
	case agent.ForwardDynamic:
		return tr("本机监听（SOCKS5）")
	default:
		return tr("本机监听地址")
	}
}

// forwardTargetLabel says whose side the target is reached from.
func forwardTargetLabel(kind string) string {
	if kind == agent.ForwardRemote {
		return tr("目标（本机可达）")
	}
	return tr("目标（服务器可达）")
}

func forwardListenPlaceholder(kind string) string {
	if kind == agent.ForwardRemote {
		return "0.0.0.0:8080"
	}
	return "127.0.0.1:8080"
}

func forwardTargetPlaceholder(kind string) string {
	if kind == agent.ForwardRemote {
		return "127.0.0.1:3000"
	}
	return "10.0.0.9:5432"
}

// validateForwardForm is the form's pre-flight check: it returns the first
// inline message, or "" when the rule can be sent to the daemon. Pure so the
// rules are tested without a window.
func validateForwardForm(kind, listen, target string) string {
	listen = strings.TrimSpace(listen)
	target = strings.TrimSpace(target)
	switch kind {
	case agent.ForwardLocal, agent.ForwardRemote, agent.ForwardDynamic:
	default:
		return tr("请选择转发类型")
	}
	if msg := forwardAddrCheck(forwardListenLabel(kind), listen); msg != "" {
		return msg
	}
	if kind == agent.ForwardDynamic {
		return ""
	}
	label := forwardTargetLabel(kind)
	if target == "" {
		return fmt.Sprintf(tr("%s：不能为空"), label)
	}
	return forwardAddrCheck(label, target)
}

// forwardAddrCheck validates one host:port field.
func forwardAddrCheck(label, addr string) string {
	if addr == "" {
		return fmt.Sprintf(tr("%s：不能为空"), label)
	}
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Sprintf(tr("%s：要写 host:port，例如 127.0.0.1:8080"), label)
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 {
		return fmt.Sprintf(tr("%s：端口要在 1–65535 之间"), label)
	}
	return ""
}

// forwardErrHint turns a raw tunnel error into one sentence the user can act
// on. It returns "" for errors it does not know, so the caller shows the raw
// text instead. Pure: the table is unit tested without a window.
func forwardErrHint(raw string) string {
	s := strings.ToLower(raw)
	switch {
	case strings.Contains(s, "administratively prohibited"),
		strings.Contains(s, "tcpip-forward"),
		strings.Contains(s, "request denied by peer"):
		return tr("服务器禁止或拒绝了端口转发（AllowTcpForwarding）")
	case strings.Contains(s, "address already in use"):
		if strings.Contains(s, "remote listen") {
			return tr("服务器端口已被占用")
		}
		return tr("本机端口已被占用")
	case strings.Contains(s, "permission denied"):
		return tr("端口需要特权（1024 以下的端口需要 root/管理员权限）")
	case strings.Contains(s, "connection refused"),
		strings.Contains(s, "no route to host"),
		strings.Contains(s, "network is unreachable"),
		strings.Contains(s, "host is unreachable"):
		return tr("目标不可达")
	}
	return ""
}

// ── actions ────────────────────────────────────────────────────────────────

// startForward opens the tunnel described by the form.
func (a *App) startForward(tb *terminalTab) {
	ag := a.agentRef()
	st := forwardStateOf(tb)
	if ag == nil {
		st.err = tr("agent 未就绪")
		a.invalidate()
		return
	}
	if msg := validateForwardForm(st.kind, st.listen, st.target); msg != "" {
		st.formErr = msg
		st.err = ""
		a.invalidate()
		return
	}
	if !st.policy.allows(st.kind) {
		st.formErr = tr("服务器策略不允许这种转发")
		a.invalidate()
		return
	}
	kind := st.kind
	listen := strings.TrimSpace(st.listen)
	target := strings.TrimSpace(st.target)
	st.err = ""
	st.formErr = ""
	st.showErrRaw = false
	a.invalidate()

	go func() {
		fwd, err := ag.StartForward(context.Background(), tb.host, kind, listen, target)
		a.onMain(func() {
			if err != nil {
				st.err = err.Error()
				a.invalidate()
				return
			}
			tb.forwardPane.list = append(tb.forwardPane.list, fwd)
			a.invalidate()
		})
	}()
}

func (a *App) stopForward(tb *terminalTab, i int) {
	fp := &tb.forwardPane
	if i < 0 || i >= len(fp.list) {
		return
	}
	fwd := fp.list[i]
	fp.list = append(fp.list[:i], fp.list[i+1:]...)
	if st := fp.st; st != nil {
		delete(st.fromConfig, fwd)
		for j, c := range st.config {
			if c.fwd == fwd {
				st.config = append(st.config[:j], st.config[j+1:]...)
				break
			}
		}
	}
	a.invalidate()
	go func() { _ = fwd.Close() }()
}

// startConfiguredForwards opens the tunnels the host carries in the vault, so a
// saved rule is live with the session. Each one is also kept in the pane's
// config list so the row can say 来自配置 while it starts or if it fails.
func (a *App) startConfiguredForwards(tb *terminalTab) {
	ag := a.agentRef()
	if ag == nil {
		return
	}
	h, ok := ag.Config().Hosts[tb.host]
	if !ok || h == nil || len(h.Forwards) == 0 {
		return
	}
	st := forwardStateOf(tb)
	for _, fw := range h.Forwards {
		fw := fw
		cfg := &configForward{kind: fw.Kind, listen: fw.Listen, target: fw.Target}
		st.config = append(st.config, cfg)
		go func() {
			f, err := ag.StartForward(context.Background(), tb.host, fw.Kind, fw.Listen, fw.Target)
			a.onMain(func() {
				if err != nil {
					cfg.err = err.Error()
					a.invalidate()
					return
				}
				cfg.fwd = f
				if st.fromConfig == nil {
					st.fromConfig = map[*agent.Forward]bool{}
				}
				st.fromConfig[f] = true
				tb.forwardPane.list = append(tb.forwardPane.list, f)
				a.invalidate()
			})
		}()
	}
}

func (a *App) closeForwards(tb *terminalTab) {
	for _, fwd := range tb.forwardPane.list {
		_ = fwd.Close()
	}
	tb.forwardPane.list = nil
	if st := tb.forwardPane.st; st != nil {
		st.fromConfig = nil
		st.config = nil
	}
}

// ── view ───────────────────────────────────────────────────────────────────

func (a *App) forwardView(c *ui.Context, t *ui.Theme, tb *terminalTab) {
	ui.Scroll(c).Grow(1).FillWidth().Padding(gapWide).Gap(gapMid).Children(func() {
		a.forwardHeader(c, t, tb)
		a.forwardPolicyBanner(c, t, tb)
		a.forwardKindCards(c, t, tb)
		a.forwardForm(c, t, tb)
		ui.Divider(c)
		a.forwardList(c, t, tb)
	})
}

func (a *App) forwardHeader(c *ui.Context, t *ui.Theme, tb *terminalTab) {
	ui.Row(c).FillWidth().Gap(gapMid).AlignItems(ui.Center).Children(func() {
		ui.Text(c, tr("端口转发")).FontSize(fontCard).Bold()
		ui.Text(c, tr("在服务器和你这台电脑之间开一条隧道")).FontSize(fontSmall).TextColor(t.TextMuted)
		ui.Spacer(c)
		el := ui.ButtonBase(c.Key("fw:reprobe")).Label(tr("重新检测")).Tooltip(tr("重新检测服务器转发策略")).
			Height(controlH).Padding(10, 4).Radius(radiusTab)
		buttonText(c, el, tr("重新检测"), t.Text)
		if el.Hovered() {
			el.Background(t.SurfaceHover)
		}
		if el.Clicked() {
			a.probeForwardPolicy(tb)
		}
	})
}

// forwardPolicyBanner is the strip under the title that tells the user whether
// the server lets tunnels open before they type a port.
func (a *App) forwardPolicyBanner(c *ui.Context, t *ui.Theme, tb *terminalTab) {
	st := forwardStateOf(tb)
	p := st.policy
	color := forwardPolicyColor(p, t)
	border := color
	if p.kind == forwardPolicyUnknown {
		border = t.Border
	}
	iconName := "help"
	switch p.kind {
	case forwardPolicyAllowed:
		iconName = "check"
	case forwardPolicyDenied:
		iconName = "x"
	case forwardPolicyLocalOnly, forwardPolicyRemoteOnly:
		iconName = "alert"
	}
	ui.Column(c).FillWidth().Padding(12, 12).Radius(radiusCard).Background(t.Surface).
		Border(1, border).Gap(gapTight).Children(func() {
		ui.Row(c).Gap(gapSmall).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, icon(iconName)).Size(iconSize, iconSize).TextColor(color)
			ui.Text(c, forwardPolicyTitle(p)).FontSize(fontSmall).Bold().TextColor(color)
			if st.probeBusy {
				ui.Text(c, tr("检测中…")).FontSize(fontMicro).TextColor(t.TextMuted)
			}
		})
		if hint := forwardPolicyHint(p); hint != "" {
			ui.Text(c, hint).FontSize(fontMicro).TextColor(t.TextMuted)
		}
		if gw := forwardGatewayHint(p); gw != "" {
			ui.Text(c, gw).FontSize(fontMicro).TextColor(t.TextMuted)
		}
	})
}

// forwardKindCards is the single-choice row of the three tunnel kinds.
func (a *App) forwardKindCards(c *ui.Context, t *ui.Theme, tb *terminalTab) {
	st := forwardStateOf(tb)
	ui.Row(c).FillWidth().Gap(gapMid).AlignItems(ui.Stretch).Children(func() {
		for _, card := range forwardKindCards {
			card := card
			selected := st.kind == card.kind
			blocked := !st.policy.allows(card.kind)
			el := ui.ButtonBase(c.Key("fw:kind:"+card.kind)).Label(tr(card.title)).Tooltip(tr(card.title)).
				Grow(1).Basis(0).Padding(12).Radius(radiusCard).Background(t.Surface).
				Border(1, t.Border).AlignItems(ui.Start)
			if selected {
				el.Border(1, t.Accent).Background(t.SurfacePressed)
			} else if el.Hovered() && !blocked {
				el.Background(t.SurfaceHover)
			}
			if blocked {
				el.Disabled(true)
			}
			el.AccessSelected(selected)
			el.Children(func() {
				ui.Column(c).FillWidth().Gap(gapTight).Children(func() {
					ui.Row(c).Gap(gapSmall).AlignItems(ui.Center).Children(func() {
						dot := ui.Box(c).Size(12, 12).Radius(6).Border(1, t.Border).Shrink(0)
						if selected {
							dot.Background(t.Accent).Border(1, t.Accent)
						}
						titleColor := t.Text
						if blocked {
							titleColor = t.TextMuted
						}
						ui.Text(c, tr(card.title)).FontSize(fontSmall).Bold().TextColor(titleColor)
					})
					ui.Text(c, tr(card.desc)).FontSize(fontMicro).TextColor(t.TextMuted)
					ui.Text(c, tr(card.diagram)).Font(mono).FontSize(fontMicro).TextColor(t.Text)
					ui.Text(c, tr(card.example)).FontSize(fontMicro).TextColor(t.TextMuted)
					if blocked {
						ui.Text(c, tr("服务器策略不允许")).FontSize(fontMicro).TextColor(t.Danger)
					}
				})
			})
			if el.Clicked() && !blocked && !selected {
				st.kind = card.kind
				st.formErr = ""
				a.invalidate()
			}
		}
	})
}

func (a *App) forwardForm(c *ui.Context, t *ui.Theme, tb *terminalTab) {
	st := forwardStateOf(tb)
	kind := st.kind
	prevKind, prevListen, prevTarget := st.kind, st.listen, st.target

	ui.Column(c).FillWidth().Gap(gapSmall).Children(func() {
		ui.Row(c).Gap(gapSmall).AlignItems(ui.Center).Children(func() {
			ui.Text(c, forwardListenLabel(kind)).Width(132).FontSize(fontBody).TextColor(t.TextMuted)
			ui.TextInput(c.Key("fw:listen"), &st.listen).
				Placeholder(forwardListenPlaceholder(kind)).Grow(1).Height(controlH)
		})
		ui.Text(c, tr("127.0.0.1 = 仅本机；0.0.0.0 = 对外")).FontSize(fontMicro).TextColor(t.TextMuted)
		if kind != agent.ForwardDynamic {
			ui.Row(c).Gap(gapSmall).AlignItems(ui.Center).Children(func() {
				ui.Text(c, forwardTargetLabel(kind)).Width(132).FontSize(fontBody).TextColor(t.TextMuted)
				ui.TextInput(c.Key("fw:target"), &st.target).
					Placeholder(forwardTargetPlaceholder(kind)).Grow(1).Height(controlH)
			})
		}
		if st.formErr != "" {
			ui.Text(c, st.formErr).FontSize(fontSmall).TextColor(t.Danger)
		}
		ui.Row(c).Gap(gapSmall).AlignItems(ui.Center).Children(func() {
			blocked := !st.policy.allows(kind)
			btn := ui.PrimaryButton(c.Key("fw:start"), tr("开始转发")).Height(controlH).Disabled(blocked)
			if blocked {
				btn.Tooltip(tr("服务器策略不允许这种转发"))
			}
			if btn.Clicked() && !blocked {
				a.startForward(tb)
			}
			ui.Spacer(c)
		})
		if st.err != "" {
			a.forwardError(c, t, tb)
		}
	})

	// Editing the form clears the inline validation message from the last
	// attempt: it was about the values that are no longer here.
	if st.kind != prevKind || st.listen != prevListen || st.target != prevTarget {
		st.formErr = ""
	}
}

// forwardError shows a failed start: the plain-language sentence, with the
// original error one click away. An error the translator does not know is
// shown as it came.
func (a *App) forwardError(c *ui.Context, t *ui.Theme, tb *terminalTab) {
	st := forwardStateOf(tb)
	hint := forwardErrHint(st.err)
	if hint == "" {
		ui.Text(c, st.err).FontSize(fontSmall).TextColor(t.Danger)
		return
	}
	ui.Column(c).FillWidth().Gap(gapTight).Children(func() {
		ui.Row(c).Gap(gapSmall).AlignItems(ui.Center).Children(func() {
			ui.Text(c, hint).FontSize(fontSmall).TextColor(t.Danger)
			ui.Spacer(c)
			label := tr("显示原文")
			if st.showErrRaw {
				label = tr("收起原文")
			}
			toggle := ui.ButtonBase(c.Key("fw:err-raw")).Label(label).Tooltip(tr("显示原始错误")).
				Height(controlH).Padding(8, 2).Radius(radiusTab)
			buttonText(c, toggle, label, t.TextMuted)
			if toggle.Hovered() {
				toggle.Background(t.SurfaceHover)
			}
			if toggle.Clicked() {
				st.showErrRaw = !st.showErrRaw
				a.invalidate()
			}
		})
		if st.showErrRaw {
			ui.Text(c, st.err).Font(mono).FontSize(fontMicro).TextColor(t.TextMuted)
		}
	})
}

// forwardKindBadge is the short -L / -R / -D label of a rule row.
func forwardKindBadge(kind string) string {
	switch kind {
	case agent.ForwardLocal:
		return "-L"
	case agent.ForwardRemote:
		return "-R"
	case agent.ForwardDynamic:
		return "-D"
	}
	return kind
}

// forwardRowData is one established (or starting, or failed) rule.
type forwardRowData struct {
	kind, listen, target string
	status               string
	statusColor          ui.Color
	raw                  string
	fromConfig           bool
	stopIdx              int // index into forwardPane.list; -1 = nothing to stop
}

func (a *App) forwardList(c *ui.Context, t *ui.Theme, tb *terminalTab) {
	fp := &tb.forwardPane
	st := forwardStateOf(tb)
	ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
		ui.Textf(c, tr("已建立 · %d"), len(fp.list)).FontSize(fontSmall).TextColor(t.TextMuted)
		ui.Spacer(c)
	})
	if len(fp.list) == 0 && len(st.config) == 0 {
		ui.Text(c, tr("还没有转发规则。选择上面的类型，填好地址后点「开始转发」。")).
			FontSize(fontSmall).TextColor(t.TextMuted)
		return
	}
	for i, fwd := range fp.list {
		i := i
		a.forwardRow(c, t, forwardRowData{
			kind: fwd.Kind(), listen: fwd.Listen(), target: fwd.Target(),
			status: tr("运行中"), statusColor: t.Success,
			fromConfig: st.fromConfig[fwd], stopIdx: i,
		}, tb)
	}
	for _, cfg := range st.config {
		if cfg.fwd != nil {
			continue
		}
		row := forwardRowData{
			kind: cfg.kind, listen: cfg.listen, target: cfg.target,
			status: tr("启动中…"), statusColor: t.TextMuted,
			fromConfig: true, stopIdx: -1,
		}
		if cfg.err != "" {
			row.raw = cfg.err
			row.status = forwardErrHint(cfg.err)
			if row.status == "" {
				row.status = cfg.err
			}
			row.statusColor = t.Danger
		}
		a.forwardRow(c, t, row, tb)
	}
}

func (a *App) forwardRow(c *ui.Context, t *ui.Theme, row forwardRowData, tb *terminalTab) {
	st := forwardStateOf(tb)
	key := "fw:row:cfg:" + row.kind + ":" + row.listen + ":" + row.target
	if row.stopIdx >= 0 {
		key = "fw:row:" + row.listen + ":" + strconv.Itoa(row.stopIdx)
	}
	open := st.openRow == key
	clicked := panelsRow(c, t, key, open, func() {
		badge := ui.Box(c).Padding(4, 8).Radius(radiusTab).Background(t.SurfaceHover).Shrink(0)
		badge.Children(func() {
			ui.Text(c, forwardKindBadge(row.kind)).Font(mono).FontSize(fontMicro).Bold().TextColor(t.Text)
		})
		ui.Column(c).Grow(1).Gap(2).Children(func() {
			ui.Row(c).Gap(gapSmall).AlignItems(ui.Center).Children(func() {
				ui.Text(c, row.listen).Font(mono).FontSize(fontSmall).TextColor(t.Text)
				if row.target != "" {
					ui.Text(c, "→").FontSize(fontSmall).TextColor(t.TextMuted)
					ui.Text(c, row.target).Font(mono).FontSize(fontSmall).TextColor(t.Text)
				}
			})
			meta := row.status
			if row.fromConfig {
				if meta != "" {
					meta = tr("来自配置") + " · " + meta
				} else {
					meta = tr("来自配置")
				}
			}
			if meta != "" {
				color := row.statusColor
				if color.A == 0 {
					color = t.TextMuted
				}
				line := ui.Text(c, meta).FontSize(fontMicro).TextColor(color)
				if row.raw != "" {
					line.Tooltip(row.raw)
				}
			}
		})
	})
	if clicked {
		st.openRow = ""
		if !open {
			st.openRow = key
		}
		open = !open
		a.invalidate()
	}
	if !open {
		return
	}
	panelsExpand(c, t, func() {
		if row.raw != "" {
			ui.Text(c, row.raw).Font(mono).FontSize(fontMicro).TextColor(t.Danger).SingleLine().Tooltip(row.raw)
		}
		panelsActions(c, func() {
			if row.stopIdx >= 0 {
				idx := row.stopIdx
				ctButton(c, t, "fw:stop:"+row.listen+":"+strconv.Itoa(idx), tr("停止"), ctButtonRowDanger,
					tr("停止这条转发"), func() { a.stopForward(tb, idx) })
				return
			}
			ui.Text(c, tr("这条转发来自这台主机的配置，不在这里停止")).
				FontSize(fontMicro).TextColor(t.TextMuted).SingleLine()
		})
	})
}
