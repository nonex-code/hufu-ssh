package gui

import (
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/config"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// The per-host AI switches in the server manager (#960): 「允许 AI 操作」and
// 「AI 连接时需要确认」plus the confirmation window. They are the host's own
// settings (hosts.<alias>.ai / ai_confirm / ai_confirm_window in the vault);
// the daemon enforces them for every AI and MCP request, and the manager shows
// and edits them in both shapes — the wide window's detail pane and the narrow
// window's open row — so a host reads the same either way.
//
// Every edit goes through ag.UpdateConfig, then the list is fetched again: the
// daemon answers with the effective values (a host that inherits the window
// reports the global one), so what the pane shows is what is enforced.

// aiHostForm is the AI section's typed state: the window text box holds a
// string while the human types, and the last failure stays until the next save.
// It lives outside App so this feature adds no field to the shared App struct,
// and is keyed by *App because a test may build several apps in one process.
type aiHostForm struct {
	host   string // the host the text below belongs to
	window string // the 确认空窗期（分钟） box
	err    string // the last refusal to save, shown under the box
	loaded bool   // the box was filled for host at least once
	// inherit is the effective global default in minutes, carried from the
	// host's HostInfo, so the hint under the box can name it without reading
	// the config on every frame.
	inherit int
}

var aiHostForms sync.Map

func (a *App) aiHostForm() *aiHostForm {
	v, _ := aiHostForms.LoadOrStore(a, &aiHostForm{})
	return v.(*aiHostForm)
}

// aiHostWindowMinutes is the effective confirmation window of a host in whole
// minutes. The daemon fills HostInfo.AIConfirmWindow with the effective value
// in seconds (the host's own, else ai.policy.confirm_window, else 15 minutes);
// 0 means an older daemon, which knows only the default.
func aiHostWindowMinutes(h proto.HostInfo) int {
	secs := h.AIConfirmWindow
	if secs <= 0 {
		return int(config.DefaultAIConfirmWindow / time.Minute)
	}
	return (secs + 30) / 60
}

// syncAIHostForm fills the window box when the pane starts showing another
// host. What the human typed (or cleared) is kept while the same host is shown,
// so a redraw never overwrites the box under their hands.
func (a *App) syncAIHostForm(form *aiHostForm, h proto.HostInfo) {
	if form.loaded && form.host == h.Alias {
		return
	}
	form.host = h.Alias
	form.window = strconv.Itoa(aiHostWindowMinutes(h))
	form.inherit = aiHostWindowMinutes(h)
	form.err = ""
	form.loaded = true
}

// updateHostAI applies one edit to a host's catalogue entry and refreshes the
// manager. The write is the same one the editor and 删除 use: one config_edit
// carrying the revision the snapshot was read at, and a refusal (an
// out-of-range window) is put in the manager's error strip instead of passing
// silently.
func (a *App) updateHostAI(alias string, edit func(h *config.Host) error) {
	if a.client() == nil {
		a.setServersErr(tr("agent 未就绪"))
		return
	}
	a.setServersErr("")
	go func() {
		var err error
		// The edit is worked out on a copy of the snapshot and sent as one
		// host_save carrying the three AI fields. A stale snapshot (another
		// writer saved first, or this window's own previous save had not been
		// reread yet) is refused with config_stale: rebuild from the reread
		// snapshot and try again.
		for attempt := 0; attempt < 3; attempt++ {
			// a.config() is the nil-safe snapshot: the connection can drop
			// while this goroutine runs (lock, server exit), and
			// a.client().Config() would dereference a nil client.
			cfg := a.config()
			if cfg == nil {
				err = errNotReady()
				break
			}
			cur := cfg.Hosts[alias]
			if cur == nil {
				err = fmt.Errorf(tr("连接 %s 已经不存在"), alias)
				break
			}
			cp := *cur
			if eerr := edit(&cp); eerr != nil {
				err = eerr
				break
			}
			ai := cp.AI
			confirm := cp.AIConfirm
			window := ""
			if cp.AIConfirmWindow != 0 {
				window = time.Duration(cp.AIConfirmWindow).String()
			}
			err = a.configEdit(proto.ConfigEdit{
				Action: proto.ConfigHostSave, Alias: alias, From: alias,
				Host: &proto.HostEdit{AI: &ai, AIConfirm: &confirm, AIConfirmWindow: &window},
			})
			if err == nil || !isConfigStale(err) {
				break
			}
		}
		a.onMain(func() {
			if err != nil {
				a.setServersErr(tr("保存失败：") + err.Error())
				return
			}
			a.refreshHosts()
			a.invalidateServers()
		})
	}()
}

// setHostAIAllowed is 「允许 AI 操作」: unchecked stores "deny" (the AI and MCP
// stop seeing the host and every request naming it is refused), checked goes
// back to "" — the default, which is allow.
func (a *App) setHostAIAllowed(alias string, allowed bool) {
	a.updateHostAI(alias, func(h *config.Host) error {
		if allowed {
			h.AI = ""
		} else {
			h.AI = config.HostAIDeny
		}
		return nil
	})
}

// setHostAIConfirm is 「AI 连接时需要确认」: with it on, the first AI request to
// this host after the confirmation window expires asks a human first.
func (a *App) setHostAIConfirm(alias string, confirm bool) {
	a.updateHostAI(alias, func(h *config.Host) error {
		h.AIConfirm = confirm
		return nil
	})
}

// saveHostAIWindow writes the confirmation window from the minutes box. An
// empty box means "inherit the global default" and stores 0; anything else has
// to be a whole number of minutes in (0, 24h], which is what the config's own
// validation accepts, so a bad number is refused before the vault is touched.
func (a *App) saveHostAIWindow(alias, text string) {
	form := a.aiHostForm()
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		form.err = ""
		a.updateHostAI(alias, func(h *config.Host) error {
			h.AIConfirmWindow = 0
			return nil
		})
		return
	}
	mins, err := strconv.Atoi(trimmed)
	if err != nil {
		form.err = fmt.Sprintf(tr("空窗期要写整数分钟（例如 15）；留空表示继承全局默认。实际输入：%q"), trimmed)
		a.invalidateServers()
		return
	}
	if mins <= 0 || time.Duration(mins)*time.Minute > config.MaxAIConfirmWindow {
		form.err = tr("空窗期需大于 0 且不超过 1440 分钟（24 小时）；留空表示继承全局默认。")
		a.invalidateServers()
		return
	}
	form.err = ""
	form.window = strconv.Itoa(mins)
	a.updateHostAI(alias, func(h *config.Host) error {
		h.AIConfirmWindow = config.Duration(time.Duration(mins) * time.Minute)
		return nil
	})
}

// serverAIWindowRow is the 确认空窗期 line: the minutes box, 保存 and (in the
// wide pane) the hint saying what an expired window means. The box is disabled
// while 「需要确认」is off — no window applies to a host that never asks — but
// it is not hidden, so the section does not jump while the two switches are
// ticked.
func (a *App) serverAIWindowRow(c *ui.Context, t *ui.Theme, h proto.HostInfo, prefix string, confirm, hints bool) {
	form := a.aiHostForm()
	a.syncAIHostForm(form, h)
	ui.Row(c).FillWidth().Wrap().GapX(gapSmall).GapY(gapSmall).AlignItems(ui.Center).Children(func() {
		ui.Text(c, tr("确认空窗期（分钟）")).FontSize(fontMicro).TextColor(t.TextMuted)
		ui.TextInput(c.Key(prefix+"ai:win:"+h.Alias), &form.window).
			Placeholder(tr("留空 = 继承全局")).Width(120).Height(controlH).Disabled(!confirm)
		if ui.Button(c.Key(prefix+"ai:win:save:"+h.Alias), tr("保存")).
			Height(controlH).Disabled(!confirm).Clicked() && confirm {
			a.saveHostAIWindow(h.Alias, form.window)
		}
	})
	if hints {
		ui.Textf(c, tr("留空 = 继承全局默认（当前 %d 分钟）；到期后 AI 下一次请求会重新确认。"),
			form.inherit).FontSize(fontMicro).TextColor(t.TextMuted)
	}
	if form.err != "" {
		ui.Text(c, form.err).FontSize(fontSmall).TextColor(t.Danger)
	}
}

// serverAIPanel is one host's AI section: the two switches, the confirmation
// window and — in the wide manager's detail pane, where there is room — a line
// each saying what they do. The narrow window's open row draws the same
// switches in a compact form (hints false) so the list stays short enough to
// put the next host on screen in the smallest window.
//
// The key prefix tells the two rows of one host apart (its host group and its
// cluster): prefix + "ai:…".
func (a *App) serverAIPanel(c *ui.Context, t *ui.Theme, h proto.HostInfo, prefix string, hints bool) {
	ui.Column(c).FillWidth().Gap(gapSmall).Children(func() {
		if hints {
			ui.Text(c, tr("AI")).FontSize(fontSmall).Bold().TextColor(t.TextMuted)
		}
		ui.Row(c).FillWidth().Wrap().GapX(gapSmall).GapY(gapSmall).AlignItems(ui.Center).Children(func() {
			allow := h.AI != config.HostAIDeny
			if ui.Checkbox(c.Key(prefix+"ai:allow:"+h.Alias), &allow, tr("允许 AI 操作")).Changed() {
				a.setHostAIAllowed(h.Alias, allow)
			}
			confirm := h.AIConfirm
			if ui.Checkbox(c.Key(prefix+"ai:confirm:"+h.Alias), &confirm, tr("AI 连接时需要确认")).Changed() {
				a.setHostAIConfirm(h.Alias, confirm)
			}
		})
		if hints {
			ui.Text(c, tr("关掉后 AI 与 MCP 看不到这台主机，针对它的请求一律拒绝；命令行和窗口本身不受影响。")).
				FontSize(fontMicro).TextColor(t.TextMuted)
			ui.Text(c, tr("勾上后，AI 连这台主机前先弹窗问人；确认后在空窗期内不再问。")).
				FontSize(fontMicro).TextColor(t.TextMuted)
		}
		a.serverAIWindowRow(c, t, h, prefix, h.AIConfirm, hints)
	})
}

// hostAIBadges are the marks a host carries in the list and the pane when its
// AI switches are not the defaults: 「AI 不可见」in grey for a host the AI
// cannot see at all, 「需确认」in amber for one that asks a human first.
func hostAIBadges(c *ui.Context, t *ui.Theme, h proto.HostInfo) {
	if h.AI == config.HostAIDeny {
		ctBadge(c, t, tr("AI 不可见"), t.TextMuted, 0)
	}
	if h.AIConfirm {
		ctBadge(c, t, tr("需确认"), t.Warning, 0)
	}
}
