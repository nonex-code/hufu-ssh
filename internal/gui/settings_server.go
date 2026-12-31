package gui

// The 本服务端 half of the settings page, editable: the server's own vault
// settings that a device holding the admin capability may change from this
// window.
//
// Every form here goes through the path the catalogue edits already had
// (a.configEdit → proto.OpConfigEdit): ai_save, mcp_save, notify_save,
// monitor_save and defaults_save were already actions of that op, so a save
// takes the same approval gate, the same audit row and the same if_rev check
// as host_save (see internal/daemon/configedit.go). No new op, no new
// capability.
//
// # Secrets stay where they are
//
// config_get never sends a literal secret back: a stored ai.api_key or
// notify.webhook.url comes back as "" with a sibling "<key>_set": true, and an
// MCP header value as "" (headers_set) or an env entry as "KEY=" (env_set)
// (daemon/configget.go). The snapshot a.config() answers with is also the one
// object every page draws from, so it is only ever READ here — each save builds
// a payload from the drafts and sends:
//
//   - ai_save / notify_save / monitor_save / defaults_save are deep-merge
//     patches: an omitted key keeps its stored value. The patch therefore names
//     only the keys the human changed, and api_key / webhook.url only when a
//     new value was typed — the redacted "" is never echoed back (sending ""
//     would clear the stored secret).
//   - mcp_save is a whole-block REPLACE on the server (configedit.go): the
//     payload is the complete mcp.* block built from the snapshot, so the
//     servers travel unchanged and their redacted header / env values stay ""
//     / "KEY=" — the sentinel keepMcpSecrets understands (same server name,
//     same key, keeps the stored value). Omitting them would delete the rows.

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/config"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// The note tone of one section's save result, drawn inside that section's card.
const (
	noteInfo = iota // a hint ("没有改动"), drawn muted
	noteOK          // saved, drawn in the success colour
	noteErr         // refused, drawn in the danger colour
)

// serverNote is the last thing one server-settings card said about its save.
// Main thread only.
type serverNote struct {
	text string
	tone int
}

func (n *serverNote) set(tone int, text string) {
	n.tone, n.text = tone, text
}

// serverSettingsUI is the 本服务端 half's form state: the draft of every field
// and the last note of each section. Main thread only, like the page it belongs
// to.
type serverSettingsUI struct {
	// seed is the snapshot the drafts were read from ("<server id>@<rev>"):
	// a repaint keeps what the human typed, a new snapshot (after a save, a
	// switch of server, a config_changed event) refills the drafts.
	seed string

	// AI — ai.*
	aiEnabled       bool
	aiEndpoint      string
	aiAPIKey        string // never seeded from the snapshot: "" = keep the stored key
	aiApproval      int
	aiTerminal      int
	aiParticipation int
	aiMaxConcurrent string
	aiCtxServer     bool
	aiCtxHealth     bool
	aiMemEnabled    bool
	aiMemPath       string

	// MCP — mcp.*
	mcpPermissions string
	mcpMaxBytes    string
	mcpMaxConc     string

	// Notify — notify.*
	notifyEnabled bool
	notifyURL     string // never seeded: "" = keep the stored URL
	notifySev     int

	// Monitor — defaults.health.monitor
	monMode       int
	monSave       bool
	monInterval   string
	monDeep       string
	monDir        string
	monRetainDays string

	// Health sampling — defaults.health
	hInterval string
	hTimeout  string
	hRetries  string
	hRetain   string
	hWarn     string
	hCrit     string
	hCooldown string
	hServices string
	hNotify   bool

	// Defaults — a few top-level defaults.* keys
	dTimeout   string
	dMaxOutput string
	dApproval  int

	// The last note of each card, drawn inside that card.
	aiNote       serverNote
	mcpNote      serverNote
	notifyNote   serverNote
	monNote      serverNote
	healthNote   serverNote
	defaultsNote serverNote
}

// The choice lists of the segmented controls, in the order the config spells
// them.
var (
	srvApprovalModes      = []string{config.ApprovalAuto, config.ApprovalElevate, config.ApprovalAlways}
	srvTerminalModes      = []string{config.TerminalFill, config.TerminalExecute, config.TerminalOff}
	srvParticipationModes = []string{config.AIParticipationAsk, config.AIParticipationAllow, config.AIParticipationDeny}
	srvMonitorModes       = []string{config.MonitorModeWhileSession, config.MonitorModeAlways, config.MonitorModeOff}
	srvNotifySeverities   = []string{"warning", "critical"}
)

// srvModeAt is the mode at index i of list, clamped so a stray index can never
// panic or write a value the config refuses.
func srvModeAt(list []string, i int) string {
	if i < 0 {
		i = 0
	}
	if i >= len(list) {
		i = len(list) - 1
	}
	return list[i]
}

// srvModeIndex is the index of v in list (0 when it is not there, which is the
// default the config fills in anyway).
func srvModeIndex(list []string, v string) int {
	return indexOf(list, strings.ToLower(strings.TrimSpace(v)))
}

// seedServerSettings refills the drafts from the snapshot when the snapshot
// moved on. The snapshot itself is never modified: the drafts are copies.
func (a *App) seedServerSettings() *serverSettingsUI {
	st := &a.srvSet
	cfg := a.config()
	if cfg == nil {
		return st
	}
	id := ""
	if e := a.currentServer(); e != nil {
		id = e.ID
	}
	seed := fmt.Sprintf("%s@%d", id, cfg.ConfigRev)
	if st.seed == seed {
		return st
	}
	st.seed = seed
	fillServerSettings(st, cfg)
	return st
}

// fillServerSettings copies the snapshot's settings into the drafts. It only
// reads cfg: the snapshot is the object every page draws from.
func fillServerSettings(st *serverSettingsUI, cfg *config.Config) {
	ai := aiBase(cfg)
	st.aiEnabled = ai.Enabled
	st.aiEndpoint = ai.Endpoint
	st.aiAPIKey = ""
	st.aiApproval = srvModeIndex(srvApprovalModes, ai.Policy.Approval)
	st.aiTerminal = srvModeIndex(srvTerminalModes, ai.Policy.Terminal)
	st.aiParticipation = srvModeIndex(srvParticipationModes, ai.Policy.Participation)
	st.aiMaxConcurrent = intText(ai.Policy.MaxConcurrent)
	st.aiCtxServer = ai.Context.IncludeServerInfo
	st.aiCtxHealth = ai.Context.IncludeHealth
	st.aiMemEnabled = ai.Memory.Enabled
	st.aiMemPath = ai.Memory.Path

	st.mcpPermissions = permissionLines(cfg.MCP.Permissions)
	st.mcpMaxBytes = intText(cfg.MCP.MaxBytes)
	st.mcpMaxConc = intText(cfg.MCP.MaxConcurrent)

	if cfg.Notify != nil && cfg.Notify.Webhook != nil {
		w := cfg.Notify.Webhook
		st.notifyEnabled = w.Enabled
		st.notifySev = srvModeIndex(srvNotifySeverities, w.MinSeverity)
	} else {
		st.notifyEnabled = false
		st.notifySev = 0
	}
	st.notifyURL = ""

	effMode := config.MonitorModeWhileSession
	st.monSave = false
	st.monInterval, st.monDeep, st.monDir, st.monRetainDays = "", "", "", "0"
	if mon := cfg.Defaults.Health.Monitor; mon != nil {
		effMode = strings.ToLower(strings.TrimSpace(mon.Mode))
		if effMode == "" {
			effMode = config.MonitorModeWhileSession
		}
		// Enabled=false is the older spelling of off and still wins over mode.
		if mon.Enabled != nil && !*mon.Enabled {
			effMode = config.MonitorModeOff
		}
		st.monSave = mon.Save
		st.monInterval = durationSecondsText(mon.Interval)
		st.monDeep = durationSecondsText(mon.DeepInterval)
		st.monDir = mon.Dir
		st.monRetainDays = intText(mon.RetainDays)
	}
	st.monMode = srvModeIndex(srvMonitorModes, effMode)

	h := cfg.Defaults.Health.HealthSettings
	st.hInterval = durationSecondsText(h.Interval)
	st.hTimeout = durationSecondsText(h.Timeout)
	st.hRetries = intText(h.Retries)
	st.hRetain = intText(h.Retain)
	st.hWarn = floatText(h.Warn)
	st.hCrit = floatText(h.Crit)
	st.hCooldown = durationSecondsText(h.Cooldown)
	st.hServices = strings.Join(h.Services, ", ")
	st.hNotify = h.Notify

	d := cfg.Defaults
	st.dTimeout = durationSecondsText(d.Timeout)
	st.dMaxOutput = strconv.FormatInt(d.MaxOutput, 10)
	approval := d.Approval
	if approval == "" {
		approval = config.ApprovalAuto
	}
	st.dApproval = srvModeIndex(srvApprovalModes, approval)
}

// aiBase is the AI block the form reads: the snapshot's, or zero when the
// snapshot carries none (the save then creates it).
func aiBase(cfg *config.Config) *config.AIConfig {
	if cfg != nil && cfg.AI != nil {
		return cfg.AI
	}
	return &config.AIConfig{}
}

// --- rendering -------------------------------------------------------------

// serverSettingsForms draws the six cards of the editable 本服务端 half: AI,
// MCP, notify, monitor, health sampling and a few defaults. Each card saves on
// its own and says its outcome inside the card.
func (a *App) serverSettingsForms(c *ui.Context, t *ui.Theme) {
	st := a.seedServerSettings()
	a.serverAICard(c, t, st)
	a.serverMCPCard(c, t, st)
	a.serverNotifyCard(c, t, st)
	a.serverMonitorCard(c, t, st)
	a.serverHealthCard(c, t, st)
	a.serverDefaultsCard(c, t, st)
}

// serverCard is one section of the editable server settings: its title, the
// 保存 button of that section, the fields and the last note, all in one card.
func (a *App) serverCard(c *ui.Context, t *ui.Theme, key, title, saveLabel string, note *serverNote, save func(), body func()) {
	ui.Column(c).FillWidth().Padding(12).Gap(gapSmall).Border(1, t.Border).Radius(8).Children(func() {
		ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
			ui.Text(c, title).FontSize(fontBody).Bold()
			ui.Spacer(c)
			if ui.PrimaryButton(c.Key("srvset:"+key+":save"), saveLabel).Height(controlH).Clicked() {
				save()
			}
		})
		body()
		if note.text != "" {
			color := t.TextMuted
			switch note.tone {
			case noteOK:
				color = t.Success
			case noteErr:
				color = t.Danger
			}
			ui.Text(c, note.text).FontSize(fontSmall).TextColor(color)
		}
	})
}

// serverRow is one label / field row of a card: the label in a fixed column so
// the fields of a card line up. The label is also handed to the control, which
// gives its input the same accessible name (and a test can click it by name).
func serverRow(c *ui.Context, t *ui.Theme, label string, control func(label string)) {
	ui.Row(c).FillWidth().Gap(gapMid).AlignItems(ui.Center).Children(func() {
		ui.Text(c, label).FontSize(fontSmall).TextColor(t.TextMuted).Width(150)
		control(label)
	})
}

func (a *App) serverAICard(c *ui.Context, t *ui.Theme, st *serverSettingsUI) {
	a.serverCard(c, t, "ai", "AI", tr("保存 AI 设置"), &st.aiNote, a.saveServerAI, func() {
		serverRow(c, t, tr("启用 Copilot"), func(label string) {
			ui.Checkbox(c.Key("srvset:ai:enabled"), &st.aiEnabled, "")
		})
		serverRow(c, t, tr("API Endpoint"), func(label string) {
			ui.TextInput(c.Key("srvset:ai:endpoint"), &st.aiEndpoint).Label(label).
				Placeholder("https://api.openai.com/v1").Grow(1).Height(controlH)
		})
		serverRow(c, t, tr("API Key"), func(label string) {
			ui.TextInput(c.Key("srvset:ai:apikey"), &st.aiAPIKey).Label(label).
				Placeholder(tr("留空 = 不改动；可填 sk-…、env:NAME 或 file:PATH")).Grow(1).Height(controlH)
		})
		serverRow(c, t, tr("审批口径"), func(label string) {
			ui.Segmented(c.Key("srvset:ai:approval"), &st.aiApproval,
				tr("auto 自动执行"), tr("elevate 提权审批"), tr("always 全部审批"))
		})
		serverRow(c, t, tr("终端输入"), func(label string) {
			ui.Segmented(c.Key("srvset:ai:terminal"), &st.aiTerminal,
				tr("fill 只填入"), tr("execute 确认后执行"), tr("off 关闭"))
		})
		serverRow(c, t, tr("AI 参与程度"), func(label string) {
			ui.Segmented(c.Key("srvset:ai:participation"), &st.aiParticipation,
				tr("ask 只规划"), tr("allow 可执行"), tr("deny 仅人处理"))
		})
		serverRow(c, t, tr("工具并发上限"), func(label string) {
			ui.TextInput(c.Key("srvset:ai:maxconcurrent"), &st.aiMaxConcurrent).Label(label).
				Width(80).Height(controlH).Placeholder("5")
		})
		serverRow(c, t, tr("上下文"), func(label string) {
			ui.Checkbox(c.Key("srvset:ai:ctxserver"), &st.aiCtxServer, tr("当前主机信息"))
			ui.Checkbox(c.Key("srvset:ai:ctxhealth"), &st.aiCtxHealth, tr("主机健康详情"))
		})
		serverRow(c, t, tr("记忆"), func(label string) {
			ui.Checkbox(c.Key("srvset:ai:memory"), &st.aiMemEnabled, tr("长期记忆"))
		})
		serverRow(c, t, tr("记忆文件"), func(label string) {
			ui.TextInput(c.Key("srvset:ai:memorypath"), &st.aiMemPath).Label(label).
				Placeholder("~/.hufu-ssh/ai-memory.md").Grow(1).Height(controlH)
		})
		ui.Text(c, tr("模型列表在「AI Copilot」页管理；这里只改服务端 vault 里的 ai.* 设置。")).
			FontSize(fontMicro).TextColor(t.TextMuted)
	})
}

func (a *App) serverMCPCard(c *ui.Context, t *ui.Theme, st *serverSettingsUI) {
	a.serverCard(c, t, "mcp", "MCP", tr("保存 MCP 设置"), &st.mcpNote, a.saveServerMCP, func() {
		serverRow(c, t, tr("工具权限"), func(label string) {
			ui.TextArea(c.Key("srvset:mcp:permissions"), &st.mcpPermissions).Label(label).
				Grow(1).Height(90).Placeholder("server.tool=allow\nserver=deny\n*=approval")
		})
		serverRow(c, t, tr("结果字节上限"), func(label string) {
			ui.TextInput(c.Key("srvset:mcp:maxbytes"), &st.mcpMaxBytes).Label(label).
				Width(120).Height(controlH).Placeholder("1048576")
		})
		serverRow(c, t, tr("并发上限"), func(label string) {
			ui.TextInput(c.Key("srvset:mcp:maxconc"), &st.mcpMaxConc).Label(label).
				Width(80).Height(controlH).Placeholder("2")
		})
		ui.Text(c, tr("服务器增删在「MCP」页；这里保存会把整块 mcp.* 写回，留空的密钥行由服务端保留原值。")).
			FontSize(fontMicro).TextColor(t.TextMuted)
	})
}

func (a *App) serverNotifyCard(c *ui.Context, t *ui.Theme, st *serverSettingsUI) {
	a.serverCard(c, t, "notify", tr("通知"), tr("保存通知设置"), &st.notifyNote, a.saveServerNotify, func() {
		serverRow(c, t, tr("启用 webhook"), func(label string) {
			ui.Checkbox(c.Key("srvset:notify:enabled"), &st.notifyEnabled, "")
		})
		serverRow(c, t, tr("Webhook URL"), func(label string) {
			ui.TextInput(c.Key("srvset:notify:url"), &st.notifyURL).Label(label).
				Placeholder(tr("留空 = 不改动；可填 https://…、env:NAME 或 file:PATH")).Grow(1).Height(controlH)
		})
		serverRow(c, t, tr("最低级别"), func(label string) {
			ui.Segmented(c.Key("srvset:notify:sev"), &st.notifySev,
				tr("warning 警告及以上"), tr("critical 只发严重"))
		})
		ui.Text(c, tr("告警满足最低级别时把 JSON POST 到这个 URL；留空 = 不改动。")).
			FontSize(fontMicro).TextColor(t.TextMuted)
	})
}

func (a *App) serverMonitorCard(c *ui.Context, t *ui.Theme, st *serverSettingsUI) {
	a.serverCard(c, t, "monitor", tr("监控"), tr("保存监控设置"), &st.monNote, a.saveServerMonitor, func() {
		serverRow(c, t, tr("采样模式"), func(label string) {
			ui.Segmented(c.Key("srvset:monitor:mode"), &st.monMode,
				tr("while_session 有会话才采"), tr("always 常驻采样"), tr("off 关闭"))
		})
		serverRow(c, t, tr("落盘保存"), func(label string) {
			ui.Checkbox(c.Key("srvset:monitor:save"), &st.monSave, "")
		})
		serverRow(c, t, tr("心跳间隔（秒）"), func(label string) {
			ui.TextInput(c.Key("srvset:monitor:interval"), &st.monInterval).Label(label).
				Width(90).Height(controlH).Placeholder(tr("0 = 跟随健康采样"))
		})
		serverRow(c, t, tr("深度采样（秒）"), func(label string) {
			ui.TextInput(c.Key("srvset:monitor:deep"), &st.monDeep).Label(label).
				Width(90).Height(controlH).Placeholder(tr("0 = 关闭"))
		})
		serverRow(c, t, tr("保存目录"), func(label string) {
			ui.TextInput(c.Key("srvset:monitor:dir"), &st.monDir).Label(label).
				Placeholder("~/.hufu-ssh/monitor").Grow(1).Height(controlH)
		})
		serverRow(c, t, tr("保留天数"), func(label string) {
			ui.TextInput(c.Key("srvset:monitor:retaindays"), &st.monRetainDays).Label(label).
				Width(90).Height(controlH).Placeholder("0")
		})
		ui.Text(c, tr("心跳间隔 0 = 跟随健康采样的间隔；深度采样 0 = 关闭；保留天数 0 = 不自动删。")).
			FontSize(fontMicro).TextColor(t.TextMuted)
	})
}

func (a *App) serverHealthCard(c *ui.Context, t *ui.Theme, st *serverSettingsUI) {
	a.serverCard(c, t, "health", tr("健康采样"), tr("保存健康采样"), &st.healthNote, a.saveServerHealth, func() {
		serverRow(c, t, tr("采样间隔（秒）"), func(label string) {
			ui.TextInput(c.Key("srvset:health:interval"), &st.hInterval).Label(label).
				Width(90).Height(controlH).Placeholder("15")
		})
		serverRow(c, t, tr("单次超时（秒）"), func(label string) {
			ui.TextInput(c.Key("srvset:health:timeout"), &st.hTimeout).Label(label).
				Width(90).Height(controlH).Placeholder("10")
		})
		serverRow(c, t, tr("失败重试"), func(label string) {
			ui.TextInput(c.Key("srvset:health:retries"), &st.hRetries).Label(label).
				Width(90).Height(controlH).Placeholder("1")
		})
		serverRow(c, t, tr("环形缓冲"), func(label string) {
			ui.TextInput(c.Key("srvset:health:retain"), &st.hRetain).Label(label).
				Width(90).Height(controlH).Placeholder("120")
		})
		serverRow(c, t, tr("告警阈值 warn / crit"), func(label string) {
			ui.TextInput(c.Key("srvset:health:warn"), &st.hWarn).Label(label).Width(70).Height(controlH).Placeholder("80")
			ui.Text(c, "/").FontSize(fontSmall).TextColor(t.TextMuted)
			ui.TextInput(c.Key("srvset:health:crit"), &st.hCrit).Label(label).Width(70).Height(controlH).Placeholder("90")
		})
		serverRow(c, t, tr("冷却（秒）"), func(label string) {
			ui.TextInput(c.Key("srvset:health:cooldown"), &st.hCooldown).Label(label).
				Width(90).Height(controlH).Placeholder("300")
		})
		serverRow(c, t, tr("关键服务"), func(label string) {
			ui.TextInput(c.Key("srvset:health:services"), &st.hServices).Label(label).
				Placeholder("sshd, ssh").Grow(1).Height(controlH)
		})
		serverRow(c, t, tr("桌面通知"), func(label string) {
			ui.Checkbox(c.Key("srvset:health:notify"), &st.hNotify, "")
		})
		ui.Text(c, tr("间隔 1..3600 秒、超时 ≤ 60 秒、重试 0..5、缓冲 0..1000；warn 必须小于 crit。")).
			FontSize(fontMicro).TextColor(t.TextMuted)
	})
}

func (a *App) serverDefaultsCard(c *ui.Context, t *ui.Theme, st *serverSettingsUI) {
	a.serverCard(c, t, "defaults", tr("默认值"), tr("保存默认值"), &st.defaultsNote, a.saveServerDefaults, func() {
		serverRow(c, t, tr("命令超时（秒）"), func(label string) {
			ui.TextInput(c.Key("srvset:defaults:timeout"), &st.dTimeout).Label(label).
				Width(90).Height(controlH).Placeholder("60")
		})
		serverRow(c, t, tr("最大输出（字节）"), func(label string) {
			ui.TextInput(c.Key("srvset:defaults:maxoutput"), &st.dMaxOutput).Label(label).
				Width(120).Height(controlH).Placeholder("262144")
		})
		serverRow(c, t, tr("审批模式"), func(label string) {
			ui.Segmented(c.Key("srvset:defaults:approval"), &st.dApproval,
				tr("auto 自动执行"), tr("elevate 提权审批"), tr("always 全部审批"))
		})
		ui.Text(c, tr("命令超时与最大输出是 defaults 里的默认值；审批模式 auto / elevate / always。")).
			FontSize(fontMicro).TextColor(t.TextMuted)
	})
}

// --- saving ----------------------------------------------------------------

// finishServerSave sends one config edit and writes the outcome into the
// card's note. The snapshot is reloaded by configEdit itself on success, so
// the next frame reseeds the drafts from what the server stored.
func (a *App) finishServerSave(note *serverNote, action string, data json.RawMessage, okText string) bool {
	if err := a.configEdit(proto.ConfigEdit{Action: action, Data: data}); err != nil {
		note.set(noteErr, tr("保存失败：")+err.Error())
		a.invalidateSettings()
		return false
	}
	note.set(noteOK, okText)
	a.invalidateSettings()
	return true
}

func (a *App) saveServerAI() {
	st := &a.srvSet
	cfg := a.config()
	if cfg == nil {
		st.aiNote.set(noteErr, tr("服务端未连接"))
		a.invalidateSettings()
		return
	}
	patch, err := aiSettingsPatch(aiBase(cfg), st)
	if err != nil {
		st.aiNote.set(noteErr, tr("保存失败：")+err.Error())
		a.invalidateSettings()
		return
	}
	if len(patch) == 0 {
		st.aiNote.set(noteInfo, tr("没有改动"))
		a.invalidateSettings()
		return
	}
	data, err := json.Marshal(patch)
	if err != nil {
		st.aiNote.set(noteErr, tr("保存失败：")+err.Error())
		a.invalidateSettings()
		return
	}
	if a.finishServerSave(&st.aiNote, proto.ConfigAISave, data, tr("已保存 AI 设置")) {
		st.aiAPIKey = ""
	}
}

func (a *App) saveServerMCP() {
	st := &a.srvSet
	cfg := a.config()
	if cfg == nil {
		st.mcpNote.set(noteErr, tr("服务端未连接"))
		a.invalidateSettings()
		return
	}
	data, err := mcpSettingsBlock(cfg.MCP, st)
	if err != nil {
		st.mcpNote.set(noteErr, tr("保存失败：")+err.Error())
		a.invalidateSettings()
		return
	}
	if data == nil {
		st.mcpNote.set(noteInfo, tr("没有改动"))
		a.invalidateSettings()
		return
	}
	a.finishServerSave(&st.mcpNote, proto.ConfigMCPSave, data, tr("已保存 MCP 设置"))
}

func (a *App) saveServerNotify() {
	st := &a.srvSet
	cfg := a.config()
	if cfg == nil {
		st.notifyNote.set(noteErr, tr("服务端未连接"))
		a.invalidateSettings()
		return
	}
	patch, err := notifySettingsPatch(cfg.Notify, st)
	if err != nil {
		st.notifyNote.set(noteErr, tr("保存失败：")+err.Error())
		a.invalidateSettings()
		return
	}
	if len(patch) == 0 {
		st.notifyNote.set(noteInfo, tr("没有改动"))
		a.invalidateSettings()
		return
	}
	data, err := json.Marshal(patch)
	if err != nil {
		st.notifyNote.set(noteErr, tr("保存失败：")+err.Error())
		a.invalidateSettings()
		return
	}
	if a.finishServerSave(&st.notifyNote, proto.ConfigNotifySave, data, tr("已保存通知设置")) {
		st.notifyURL = ""
	}
}

func (a *App) saveServerMonitor() {
	st := &a.srvSet
	cfg := a.config()
	if cfg == nil {
		st.monNote.set(noteErr, tr("服务端未连接"))
		a.invalidateSettings()
		return
	}
	patch, err := monitorSettingsPatch(cfg.Defaults.Health.Monitor, st)
	if err != nil {
		st.monNote.set(noteErr, tr("保存失败：")+err.Error())
		a.invalidateSettings()
		return
	}
	if len(patch) == 0 {
		st.monNote.set(noteInfo, tr("没有改动"))
		a.invalidateSettings()
		return
	}
	data, err := json.Marshal(patch)
	if err != nil {
		st.monNote.set(noteErr, tr("保存失败：")+err.Error())
		a.invalidateSettings()
		return
	}
	a.finishServerSave(&st.monNote, proto.ConfigMonitorSave, data, tr("已保存监控设置"))
}

func (a *App) saveServerHealth() {
	st := &a.srvSet
	cfg := a.config()
	if cfg == nil {
		st.healthNote.set(noteErr, tr("服务端未连接"))
		a.invalidateSettings()
		return
	}
	patch, err := healthSettingsPatch(cfg.Defaults.Health, st)
	if err != nil {
		st.healthNote.set(noteErr, tr("保存失败：")+err.Error())
		a.invalidateSettings()
		return
	}
	if len(patch) == 0 {
		st.healthNote.set(noteInfo, tr("没有改动"))
		a.invalidateSettings()
		return
	}
	data, err := json.Marshal(patch)
	if err != nil {
		st.healthNote.set(noteErr, tr("保存失败：")+err.Error())
		a.invalidateSettings()
		return
	}
	a.finishServerSave(&st.healthNote, proto.ConfigDefaultsSave, data, tr("已保存健康采样"))
}

func (a *App) saveServerDefaults() {
	st := &a.srvSet
	cfg := a.config()
	if cfg == nil {
		st.defaultsNote.set(noteErr, tr("服务端未连接"))
		a.invalidateSettings()
		return
	}
	patch, err := defaultsSettingsPatch(cfg.Defaults, st)
	if err != nil {
		st.defaultsNote.set(noteErr, tr("保存失败：")+err.Error())
		a.invalidateSettings()
		return
	}
	if len(patch) == 0 {
		st.defaultsNote.set(noteInfo, tr("没有改动"))
		a.invalidateSettings()
		return
	}
	data, err := json.Marshal(patch)
	if err != nil {
		st.defaultsNote.set(noteErr, tr("保存失败：")+err.Error())
		a.invalidateSettings()
		return
	}
	a.finishServerSave(&st.defaultsNote, proto.ConfigDefaultsSave, data, tr("已保存默认值"))
}

// --- the payloads ----------------------------------------------------------
//
// Each builder reads the snapshot and the drafts and answers the JSON payload
// of one action, or nil when nothing changed. They are pure so the test can
// check the exact keys: only what the human touched travels, and a redacted
// secret is never echoed back as "".

// aiSettingsPatch is the ai_save payload: a deep-merge patch naming only the
// changed keys. api_key travels only when a new value was typed.
func aiSettingsPatch(base *config.AIConfig, st *serverSettingsUI) (map[string]any, error) {
	patch := map[string]any{}
	if st.aiEnabled != base.Enabled {
		patch["enabled"] = st.aiEnabled
	}
	if ep := strings.TrimSpace(st.aiEndpoint); ep != base.Endpoint {
		patch["endpoint"] = ep
	}
	if k := strings.TrimSpace(st.aiAPIKey); k != "" {
		patch["api_key"] = k
	}
	policy := map[string]any{}
	if m := srvModeAt(srvApprovalModes, st.aiApproval); m != base.Policy.Approval {
		policy["approval"] = m
	}
	if m := srvModeAt(srvTerminalModes, st.aiTerminal); m != base.Policy.Terminal {
		policy["terminal"] = m
	}
	if m := srvModeAt(srvParticipationModes, st.aiParticipation); m != base.Policy.Participation {
		policy["participation"] = m
	}
	conc, err := parseIntField(st.aiMaxConcurrent)
	if err != nil {
		return nil, fmt.Errorf("%s%s", tr("工具并发上限："), err)
	}
	if conc != base.Policy.MaxConcurrent {
		policy["max_concurrent"] = conc
	}
	if len(policy) > 0 {
		patch["policy"] = policy
	}
	ctx := map[string]any{}
	if st.aiCtxServer != base.Context.IncludeServerInfo {
		ctx["include_server_info"] = st.aiCtxServer
	}
	if st.aiCtxHealth != base.Context.IncludeHealth {
		ctx["include_health"] = st.aiCtxHealth
	}
	if len(ctx) > 0 {
		patch["context"] = ctx
	}
	mem := map[string]any{}
	if st.aiMemEnabled != base.Memory.Enabled {
		mem["enabled"] = st.aiMemEnabled
	}
	if p := strings.TrimSpace(st.aiMemPath); p != base.Memory.Path {
		mem["path"] = p
	}
	if len(mem) > 0 {
		patch["memory"] = mem
	}
	if len(patch) == 0 {
		return nil, nil
	}
	return patch, nil
}

// mcpSettingsBlock is the mcp_save payload. mcp_save replaces the whole block
// on the server, so the payload is the complete block built from the snapshot:
// the servers travel exactly as config_get sent them (a redacted header as ""
// and a redacted env entry as "KEY=", which the server keeps the stored secret
// for — see keepMcpSecrets). Omitting the servers would delete them.
func mcpSettingsBlock(base config.MCPConfig, st *serverSettingsUI) (json.RawMessage, error) {
	maxBytes, err := parseInt64Field(st.mcpMaxBytes)
	if err != nil {
		return nil, fmt.Errorf("%s%s", tr("结果字节上限："), err)
	}
	if maxBytes < 0 || maxBytes > 1<<30 {
		return nil, fmt.Errorf("%s%s", tr("数值超出范围："), st.mcpMaxBytes)
	}
	maxConc, err := parseIntField(st.mcpMaxConc)
	if err != nil {
		return nil, fmt.Errorf("%s%s", tr("并发上限："), err)
	}
	perms := parsePermissionLines(st.mcpPermissions)
	if sameStringMap(base.Permissions, perms) && base.MaxBytes == int(maxBytes) && base.MaxConcurrent == maxConc {
		return nil, nil
	}
	next := base
	next.Permissions = perms
	next.MaxBytes = int(maxBytes)
	next.MaxConcurrent = maxConc
	data, err := json.Marshal(next)
	if err != nil {
		return nil, err
	}
	return data, nil
}

// notifySettingsPatch is the notify_save payload: a deep-merge patch naming
// only the changed webhook keys. The URL travels only when a new value was
// typed (config_get returns a stored literal as "" — echoing that clears it).
func notifySettingsPatch(base *config.NotifyConfig, st *serverSettingsUI) (map[string]any, error) {
	var cur config.WebhookConfig
	if base != nil && base.Webhook != nil {
		cur = *base.Webhook
	}
	hook := map[string]any{}
	if st.notifyEnabled != cur.Enabled {
		hook["enabled"] = st.notifyEnabled
	}
	if u := strings.TrimSpace(st.notifyURL); u != "" {
		hook["url"] = u
	}
	sev := srvModeAt(srvNotifySeverities, st.notifySev)
	curSev := strings.ToLower(strings.TrimSpace(cur.MinSeverity))
	if curSev == "" {
		curSev = "warning"
	}
	if sev != curSev {
		hook["min_severity"] = sev
	}
	if len(hook) == 0 {
		return nil, nil
	}
	return map[string]any{"webhook": hook}, nil
}

// monitorSettingsPatch is the monitor_save payload (defaults.health.monitor),
// a deep-merge patch naming only the changed keys.
func monitorSettingsPatch(base *config.MonitorSettings, st *serverSettingsUI) (map[string]any, error) {
	var cur config.MonitorSettings
	if base != nil {
		cur = *base
	}
	patch := map[string]any{}
	curMode := strings.ToLower(strings.TrimSpace(cur.Mode))
	if curMode == "" {
		curMode = config.MonitorModeWhileSession
	}
	effMode := curMode
	if cur.Enabled != nil && !*cur.Enabled {
		effMode = config.MonitorModeOff
	}
	if m := srvModeAt(srvMonitorModes, st.monMode); m != effMode {
		patch["mode"] = m
		// Enabled=false is the older spelling of off and would win over the
		// mode: send null to clear it so the mode picked here holds.
		if cur.Enabled != nil {
			patch["enabled"] = nil
		}
	}
	if st.monSave != cur.Save {
		patch["save"] = st.monSave
	}
	interval, err := parseSecondsField(st.monInterval)
	if err != nil {
		return nil, fmt.Errorf("%s%s", tr("心跳间隔："), err)
	}
	if interval != cur.Interval {
		patch["interval"] = durationJSON(interval)
	}
	deep, err := parseSecondsField(st.monDeep)
	if err != nil {
		return nil, fmt.Errorf("%s%s", tr("深度采样："), err)
	}
	if deep != cur.DeepInterval {
		patch["deep_interval"] = durationJSON(deep)
	}
	if dir := strings.TrimSpace(st.monDir); dir != strings.TrimSpace(cur.Dir) {
		patch["dir"] = dir
	}
	days, err := parseIntField(st.monRetainDays)
	if err != nil {
		return nil, fmt.Errorf("%s%s", tr("保留天数："), err)
	}
	if days != cur.RetainDays {
		patch["retain_days"] = days
	}
	if len(patch) == 0 {
		return nil, nil
	}
	return patch, nil
}

// healthSettingsPatch is the defaults_save payload for defaults.health: a
// deep-merge patch carrying only the changed health keys.
func healthSettingsPatch(base config.HealthDefaults, st *serverSettingsUI) (map[string]any, error) {
	cur := base.HealthSettings
	patch := map[string]any{}
	interval, err := parseSecondsField(st.hInterval)
	if err != nil {
		return nil, fmt.Errorf("%s%s", tr("采样间隔："), err)
	}
	if interval != cur.Interval {
		patch["interval"] = durationJSON(interval)
	}
	timeout, err := parseSecondsField(st.hTimeout)
	if err != nil {
		return nil, fmt.Errorf("%s%s", tr("单次超时："), err)
	}
	if timeout != cur.Timeout {
		patch["timeout"] = durationJSON(timeout)
	}
	retries, err := parseIntField(st.hRetries)
	if err != nil {
		return nil, fmt.Errorf("%s%s", tr("失败重试："), err)
	}
	if retries != cur.Retries {
		patch["retries"] = retries
	}
	retain, err := parseIntField(st.hRetain)
	if err != nil {
		return nil, fmt.Errorf("%s%s", tr("环形缓冲："), err)
	}
	if retain != cur.Retain {
		patch["retain"] = retain
	}
	warn, err := parseFloatField(st.hWarn)
	if err != nil {
		return nil, fmt.Errorf("%s%s", tr("告警阈值 warn："), err)
	}
	if warn != cur.Warn {
		patch["warn"] = warn
	}
	crit, err := parseFloatField(st.hCrit)
	if err != nil {
		return nil, fmt.Errorf("%s%s", tr("告警阈值 crit："), err)
	}
	if crit != cur.Crit {
		patch["crit"] = crit
	}
	cooldown, err := parseSecondsField(st.hCooldown)
	if err != nil {
		return nil, fmt.Errorf("%s%s", tr("冷却："), err)
	}
	if cooldown != cur.Cooldown {
		patch["cooldown"] = durationJSON(cooldown)
	}
	services := parseListField(st.hServices)
	if !sameStringList(services, cur.Services) {
		patch["services"] = services
	}
	if st.hNotify != cur.Notify {
		patch["notify"] = st.hNotify
	}
	if len(patch) == 0 {
		return nil, nil
	}
	return map[string]any{"health": patch}, nil
}

// defaultsSettingsPatch is the defaults_save payload for the few top-level
// defaults keys the page edits: command timeout, output cap and approval mode.
func defaultsSettingsPatch(base config.Defaults, st *serverSettingsUI) (map[string]any, error) {
	patch := map[string]any{}
	timeout, err := parseSecondsField(st.dTimeout)
	if err != nil {
		return nil, fmt.Errorf("%s%s", tr("命令超时："), err)
	}
	if timeout != base.Timeout {
		patch["timeout"] = durationJSON(timeout)
	}
	maxOut, err := parseInt64Field(st.dMaxOutput)
	if err != nil {
		return nil, fmt.Errorf("%s%s", tr("最大输出："), err)
	}
	if maxOut != base.MaxOutput {
		patch["max_output"] = maxOut
	}
	curApproval := base.Approval
	if curApproval == "" {
		curApproval = config.ApprovalAuto
	}
	if m := srvModeAt(srvApprovalModes, st.dApproval); m != curApproval {
		patch["approval"] = m
	}
	if len(patch) == 0 {
		return nil, nil
	}
	return patch, nil
}

// --- small helpers ---------------------------------------------------------

// durationJSON is a duration the way the config stores it ("15s", "1m30s").
func durationJSON(d config.Duration) string {
	return time.Duration(d).String()
}

// durationSecondsText is a draft value: the duration in seconds ("15", or
// "1.5"); "" for zero (unset).
func durationSecondsText(d config.Duration) string {
	v := time.Duration(d)
	if v == 0 {
		return ""
	}
	if v%time.Second == 0 {
		return strconv.FormatInt(int64(v/time.Second), 10)
	}
	return strconv.FormatFloat(v.Seconds(), 'f', -1, 64)
}

func intText(n int) string {
	if n == 0 {
		return ""
	}
	return strconv.Itoa(n)
}

func floatText(f float64) string {
	return strconv.FormatFloat(f, 'f', -1, 64)
}

func parseSecondsField(s string) (config.Duration, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, nil
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || f < 0 || f != f {
		return 0, fmt.Errorf("%s%s", tr("不是有效的秒数："), s)
	}
	return config.Duration(time.Duration(f * float64(time.Second))), nil
}

func parseIntField(s string) (int, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return 0, fmt.Errorf("%s%s", tr("不是有效的整数："), s)
	}
	return n, nil
}

func parseInt64Field(s string) (int64, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, nil
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("%s%s", tr("不是有效的整数："), s)
	}
	return n, nil
}

func parseFloatField(s string) (float64, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, nil
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || f != f {
		return 0, fmt.Errorf("%s%s", tr("不是有效的数字："), s)
	}
	return f, nil
}

// parseListField splits a comma / whitespace separated list (services).
func parseListField(s string) []string {
	out := []string{}
	for _, f := range strings.FieldsFunc(s, func(r rune) bool {
		return r == ',' || r == '，' || unicode.IsSpace(r)
	}) {
		if f != "" {
			out = append(out, f)
		}
	}
	return out
}

func sameStringList(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func sameStringMap(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if bv, ok := b[k]; !ok || bv != v {
			return false
		}
	}
	return true
}
