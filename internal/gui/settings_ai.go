package gui

// AI Copilot settings live here so A4 can grow the page without touching the
// generic settings shell. The page is registered from settings.go.

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/config"
	"github.com/nonex-code/hufu-ssh/internal/opstools"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// aiSettings is the AI Copilot settings page.
func (a *App) aiSettings(c *ui.Context, t *ui.Theme) {
	cfg := a.config()
	if cfg == nil {
		ui.Text(c, tr("请先解锁 vault")).FontSize(fontSmall).TextColor(t.TextMuted)
		return
	}
	if cfg.AI == nil {
		return
	}
	aiCfg := cfg.AI

	// ══════════════════════════════════════════════════════════════════
	// Section 1: LLM 连接（全局配置）
	// ══════════════════════════════════════════════════════════════════
	section(c, t, "LLM 连接")

	ui.Row(c).Gap(gapMid).AlignItems(ui.Center).Children(func() {
		ui.Text(c, "启用 Copilot").FontSize(fontBody)
		enabled := aiCfg.Enabled
		if ui.Checkbox(c.Key("ai:enabled"), &enabled, "").Changed() {
			a.updateAIConfig(func(cfg *AIConfigUpdate) {
				cfg.Enabled = &enabled
			})
		}
	})

	ui.Text(c, "API Endpoint").FontSize(fontSmall).TextColor(t.TextMuted)
	endpoint := aiCfg.Endpoint
	if ui.TextInput(c.Key("ai:endpoint"), &endpoint).Placeholder("https://api.openai.com/v1").Changed() {
		a.updateAIConfig(func(cfg *AIConfigUpdate) {
			cfg.Endpoint = endpoint
		})
	}

	ui.Text(c, "API Key").FontSize(fontSmall).TextColor(t.TextMuted)
	apiKey := aiCfg.APIKeyRef()
	if ui.TextInput(c.Key("ai:apikey"), &apiKey).Placeholder("sk-… 或 env:HUFU_AI_KEY").Changed() {
		a.updateAIConfig(func(cfg *AIConfigUpdate) {
			cfg.APIKey = apiKey
		})
	}

	ui.Spacer(c).Height(gapMid)
	ui.Divider(c)
	ui.Spacer(c).Height(gapMid)

	// ══════════════════════════════════════════════════════════════════
	// Section 2: 模型管理（每个模型独立配置 Temperature / MaxTokens）
	// ══════════════════════════════════════════════════════════════════
	section(c, t, "模型管理")
	ui.Text(c, "选择活跃模型，并为每个模型单独设置参数。").FontSize(fontMicro).TextColor(t.TextMuted)

	models := aiCfg.Models
	activeModel := aiCfg.ActiveModel

	// Render each model row. deleteModel removes one model once its card asked
	// once more (the second confirmation sits in that card).
	deleteModel := func(idx int) {
		if idx < 0 || idx >= len(models) {
			return
		}
		newModels := make([]config.AIModel, 0, len(models)-1)
		for i, m := range models {
			if i != idx {
				newModels = append(newModels, m)
			}
		}
		newActive := activeModel
		if models[idx].ID == activeModel {
			newActive = ""
			if len(newModels) > 0 {
				newActive = newModels[0].ID
			}
		}
		a.updateAIConfig(func(cfg *AIConfigUpdate) {
			cfg.Models = newModels
			cfg.ActiveModel = newActive
		})
	}
	for i := range models {
		m := &models[i]
		isActive := m.ID == activeModel

		// Model card: subtle background to group per-model fields.
		ui.Column(c).FillWidth().Padding(10, 12).Gap(6).
			Border(1, t.Border).Radius(8).Children(func() {

			// Row 1: active radio + editable model ID + delete button.
			ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
				// Active radio.
				active := isActive
				if ui.Checkbox(c.Key("ai:model:active:"+m.ID), &active, "").Changed() {
					a.updateAIConfig(func(cfg *AIConfigUpdate) {
						cfg.ActiveModel = m.ID
					})
				}

				// Editable model ID.
				modelID := m.ID
				idInput := ui.TextInput(c.Key("ai:model:id:"+m.ID), &modelID).
					Grow(1).Height(controlH).Placeholder("gpt-4o")
				if idInput.Changed() && modelID != "" && modelID != m.ID {
					a.updateAIConfig(func(cfg *AIConfigUpdate) {
						newModels := copyModels(aiCfg.Models)
						if i < len(newModels) {
							oldID := newModels[i].ID
							newModels[i].ID = modelID
							cfg.Models = newModels
							if cfg.ActiveModel == "" || cfg.ActiveModel == oldID {
								cfg.ActiveModel = modelID
							}
						}
					})
				}

				// Delete button. A model carries its id, its parameters and
				// possibly the active choice: the card asks once more before
				// it is removed (#510 P2-4).
				delBtn := ui.ButtonBase(c.Key("ai:model:del:" + m.ID)).
					Width(controlH).Height(controlH).Radius(radiusTab)
				delBtn.Children(func() {
					ui.Text(c, "✕").FontSize(fontSmall).TextColor(t.TextMuted)
				})
				if delBtn.Hovered() {
					delBtn.Background(t.SurfaceHover)
				}
				if delBtn.Clicked() {
					a.modelDelFor = m.ID
					a.invalidate()
				}
			})
			if a.modelDelFor == m.ID {
				ui.Row(c).FillWidth().Wrap().GapX(gapSmall).GapY(gapSmall).AlignItems(ui.Center).Children(func() {
					ui.Text(c, fmt.Sprintf(tr("确认删除模型 %s？"), m.ID)).
						FontSize(fontSmall).Bold().TextColor(t.Warning)
					if ui.PrimaryButton(c.Key("ai:model:del:yes:"+m.ID), tr("确认删除")).Clicked() {
						a.modelDelFor = ""
						deleteModel(i)
					}
					if ui.Button(c.Key("ai:model:del:no:"+m.ID), tr("取消")).Clicked() {
						a.modelDelFor = ""
						a.invalidate()
					}
				})
			}

			// Row 2: Temperature + MaxTokens.
			ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
				// Temperature.
				ui.Text(c, "Temp").FontSize(fontMicro).TextColor(t.TextMuted)
				tempStr := ""
				if m.Temperature > 0 {
					tempStr = fmt.Sprintf("%.1f", m.Temperature)
				}
				ti := ui.TextInput(c.Key("ai:model:temp:"+m.ID), &tempStr).
					Width(60).Height(controlH).Placeholder("0.3")
				if ti.Changed() {
					v := 0.0
					if tempStr != "" {
						var err error
						v, err = strconv.ParseFloat(tempStr, 64)
						if err != nil || v < 0 || v > 2 {
							v = 0 // ignore invalid input
						}
					}
					a.updateAIConfig(func(cfg *AIConfigUpdate) {
						newModels := copyModels(aiCfg.Models)
						if i < len(newModels) {
							newModels[i].Temperature = v
						}
						cfg.Models = newModels
					})
				}

				ui.Spacer(c).Width(gapSmall)

				// MaxTokens.
				ui.Text(c, "MaxTokens").FontSize(fontMicro).TextColor(t.TextMuted)
				tokStr := ""
				if m.MaxTokens > 0 {
					tokStr = strconv.Itoa(m.MaxTokens)
				}
				ti2 := ui.TextInput(c.Key("ai:model:tok:"+m.ID), &tokStr).
					Width(80).Height(controlH).Placeholder("4096")
				if ti2.Changed() {
					v := 0
					if tokStr != "" {
						var err error
						v, err = strconv.Atoi(tokStr)
						if err != nil || v < 0 {
							v = 0
						}
					}
					a.updateAIConfig(func(cfg *AIConfigUpdate) {
						newModels := copyModels(aiCfg.Models)
						if i < len(newModels) {
							newModels[i].MaxTokens = v
						}
						cfg.Models = newModels
					})
				}
			})
		})
	}

	ui.Spacer(c).Height(8)

	// Action buttons: detect models + manual add.
	ui.Row(c).Gap(gapSmall).Children(func() {
		// Detect models button: probes API and auto-saves all.
		detectBtn := ui.Button(c.Key("ai:listmodels"), "🔍 探测模型")
		if detectBtn.Clicked() {
			go a.detectAndSaveModels()
		}

		// Manual add.
		if ui.Button(c.Key("ai:addmodel"), "＋ 手动添加").Clicked() {
			a.updateAIConfig(func(cfg *AIConfigUpdate) {
				newModels := copyModels(aiCfg.Models)
				newModels = append(newModels, config.AIModel{
					ID:          "new-model",
					Temperature: 0.3,
					MaxTokens:   4096,
				})
				cfg.Models = newModels
				if cfg.ActiveModel == "" || activeModel == "" {
					cfg.ActiveModel = "new-model"
				}
			})
		}
	})

	// Show detection result inline (not on main window).
	if a.modelDetectMsg != "" {
		clr := t.Success
		if !a.modelDetectOK {
			clr = t.Danger
		}
		ui.Text(c, a.modelDetectMsg).FontSize(fontSmall).TextColor(clr)
	}

	ui.Spacer(c).Height(gapMid)
	ui.Divider(c)
	ui.Spacer(c).Height(gapMid)

	// ══════════════════════════════════════════════════════════════════
	// Section 3: 执行策略
	// ══════════════════════════════════════════════════════════════════
	section(c, t, "执行策略")

	approvalSel := indexOf([]string{"auto", "elevate", "always"}, aiCfg.Policy.Approval)
	if approvalSel < 0 {
		approvalSel = 0
	}
	if ui.Segmented(c.Key("ai:approval"), &approvalSel, "auto 自动执行", "elevate 提权审批", "always 全部审批").Changed() {
		modes := []string{"auto", "elevate", "always"}
		a.updateAIConfig(func(cfg *AIConfigUpdate) {
			cfg.Approval = modes[approvalSel]
		})
	}

	// What the AI may do with the terminal the user is looking at: bytes
	// written into a live shell bypass the daemon's policy, so the default
	// fills the input line and leaves Enter to the human.
	ui.Row(c).Gap(gapSmall).AlignItems(ui.Center).Children(func() {
		ui.Text(c, tr("终端输入")).FontSize(fontSmall).TextColor(t.TextMuted)
		termModes := []string{config.TerminalFill, config.TerminalExecute, config.TerminalOff}
		termSel := indexOf(termModes, aiCfg.Policy.Terminal)
		if termSel < 0 {
			termSel = 0
		}
		if ui.Segmented(c.Key("ai:terminal"), &termSel,
			tr("fill 只填入"), tr("execute 确认后执行"), tr("off 关闭")).Changed() {
			a.updateAIConfig(func(cfg *AIConfigUpdate) {
				cfg.Terminal = termModes[termSel]
			})
		}
	})

	// The global AI participation (issue #44 phase 2): how far the AI may go
	// with a changing ops scene or write tool that declares no `ai` of its
	// own. It lives in the vault config (ai.policy.participation) and is read
	// by the shared ops gate (opstools.AIParticipation).
	ui.Row(c).Gap(gapSmall).AlignItems(ui.Center).Children(func() {
		ui.Text(c, tr("AI 参与程度")).FontSize(fontSmall).TextColor(t.TextMuted)
		partModes := []string{config.AIParticipationAsk, config.AIParticipationAllow, config.AIParticipationDeny}
		partSel := indexOf(partModes, aiCfg.Policy.Participation)
		if partSel < 0 {
			partSel = 0
		}
		if ui.Segmented(c.Key("ai:participation"), &partSel,
			tr("ask 只规划"), tr("allow 可执行"), tr("deny 仅人处理")).Changed() {
			a.updateAIConfig(func(cfg *AIConfigUpdate) {
				cfg.Participation = partModes[partSel]
			})
		}
	})
	ui.Text(c, tr("AI 参与程度：脚本未声明 ai 时生效——ask 只让 AI dry-run、真正执行由人在界面完成；allow 允许 AI 执行（每次改动仍弹人工审批）；deny 让 AI 不碰任何改动。")).
		FontSize(fontMicro).TextColor(t.TextMuted)

	ui.Row(c).Gap(gapSmall).AlignItems(ui.Center).Children(func() {
		ui.Text(c, "工具并发上限").FontSize(fontSmall).TextColor(t.TextMuted)
		conc := float64(aiCfg.Policy.MaxConcurrent)
		if ui.NumberInput(c.Key("ai:max-concurrent"), &conc, 1, 32, 1).Changed() {
			n := int(conc)
			a.updateAIConfig(func(cfg *AIConfigUpdate) {
				cfg.MaxConcurrent = &n
			})
		}
	})

	ui.Spacer(c).Height(gapMid)
	ui.Divider(c)
	ui.Spacer(c).Height(gapMid)

	// ══════════════════════════════════════════════════════════════════
	// Section 4: 上下文设置
	// ══════════════════════════════════════════════════════════════════
	section(c, t, "上下文设置")

	ctxSrv := aiCfg.Context.IncludeServerInfo
	if ui.Checkbox(c.Key("ai:ctx:server"), &ctxSrv, "当前主机信息").Changed() {
		a.updateAIConfig(func(cfg *AIConfigUpdate) {
			cfg.IncludeServerInfo = &ctxSrv
		})
	}
	ctxHlt := aiCfg.Context.IncludeHealth
	if ui.Checkbox(c.Key("ai:ctx:health"), &ctxHlt, "主机健康详情").Changed() {
		a.updateAIConfig(func(cfg *AIConfigUpdate) {
			cfg.IncludeHealth = &ctxHlt
		})
	}

	ui.Spacer(c).Height(gapMid)
	ui.Divider(c)
	ui.Spacer(c).Height(gapMid)

	// ══════════════════════════════════════════════════════════════════
	// Section 5: 记忆 & 审计
	// ══════════════════════════════════════════════════════════════════
	section(c, t, "记忆 & 审计")

	memEn := aiCfg.Memory.Enabled
	if ui.Checkbox(c.Key("ai:mem"), &memEn, "长期记忆").Changed() {
		a.updateAIConfig(func(cfg *AIConfigUpdate) {
			cfg.MemoryEnabled = &memEn
		})
	}

	ui.Text(c, "记忆文件").FontSize(fontSmall).TextColor(t.TextMuted)
	memPath := aiCfg.Memory.Path
	if ui.TextInput(c.Key("ai:mem:path"), &memPath).Placeholder("~/" + ".hufu-ssh" + "/ai-memory.md").Changed() {
		a.aiMemoryLoaded = false
		a.updateAIConfig(func(cfg *AIConfigUpdate) {
			cfg.MemoryPath = memPath
		})
	}
	if !a.aiMemoryLoaded {
		a.loadAIMemoryDraft(aiCfg.Memory.Path)
	}
	if a.aiMemoryMsg != "" {
		ui.Text(c, a.aiMemoryMsg).FontSize(fontMicro).TextColor(t.TextMuted)
	}
	ui.Row(c).Gap(gapSmall).Children(func() {
		if ui.Button(c.Key("ai:mem:reload"), "重新加载").Height(controlH).Clicked() {
			a.loadAIMemoryDraft(aiCfg.Memory.Path)
		}
		if ui.Button(c.Key("ai:mem:save"), "保存记忆").Height(controlH).Clicked() {
			a.saveAIMemory(aiCfg.Memory.Path)
		}
	})
	ui.TextArea(c, &a.aiMemoryDraft).Height(140).Placeholder("写入长期记忆，例如常用主机、约定和排障偏好。")

	ui.Text(c, "AI 操作始终写入审计日志。").FontSize(fontMicro).TextColor(t.TextMuted)
}

// loadAIMemoryDraft reads the memory file into the settings editor. A missing
// file is an empty draft; the user can create it by saving.
func (a *App) loadAIMemoryDraft(path string) {
	a.aiMemoryLoaded = true
	a.aiMemoryDraft = ""
	if path == "" {
		return
	}
	b, err := os.ReadFile(path)
	if err != nil {
		if !os.IsNotExist(err) {
			a.aiMemoryMsg = "读取失败：" + err.Error()
		} else {
			a.aiMemoryMsg = "文件尚不存在，保存后创建。"
		}
		return
	}
	a.aiMemoryDraft = string(b)
	a.aiMemoryMsg = fmt.Sprintf("已加载 %d 字节", len(b))
}

// saveAIMemory writes the editor back with owner-only permissions and restarts
// the engine so the next turn sees the new text.
func (a *App) saveAIMemory(path string) {
	if path == "" {
		a.aiMemoryMsg = "记忆路径为空"
		return
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		a.aiMemoryMsg = "创建目录失败：" + err.Error()
		return
	}
	if err := os.WriteFile(path, []byte(a.aiMemoryDraft), 0o600); err != nil {
		a.aiMemoryMsg = "保存失败：" + err.Error()
		return
	}
	a.aiMemoryMsg = fmt.Sprintf("已保存 %d 字节", len(a.aiMemoryDraft))
	a.aiMemoryLoaded = true
	a.updateAIConfig(func(cfg *AIConfigUpdate) {})
}

// detectAndSaveModels probes the API and automatically saves all returned
// models into the config. Existing models keep their parameters; new ones
// get sensible defaults.
func (a *App) detectAndSaveModels() {
	// The model list comes from the provider with the server's configured key
	// (ai_models): the key never leaves the server. While the probe runs the
	// page says 「测试中…」-style line it always did (modelDetectMsg), and an
	// error lands in the same place.
	// Callers run it in a goroutine (the button does `go a.detectAndSaveModels()`).
	resp := a.call(context.Background(), proto.Request{Op: "ai_models", Args: []byte(`{}`)})
	if resp.Error != nil {
		a.onMain(func() {
			a.modelDetectMsg = "无法获取模型列表: " + resp.Error.Message
			a.modelDetectOK = false
			a.invalidateSettings()
		})
		return
	}
	var doc struct {
		Models []string `json:"models"`
	}
	if len(resp.Data) > 0 {
		if err := json.Unmarshal(resp.Data, &doc); err != nil {
			a.onMain(func() {
				a.modelDetectMsg = "无法获取模型列表: " + err.Error()
				a.modelDetectOK = false
				a.invalidateSettings()
			})
			return
		}
	}
	a.saveDetectedModels(doc.Models)
}

// saveDetectedModels merges the probed model ids into the config: existing
// models keep their parameters, new ones get sensible defaults.
func (a *App) saveDetectedModels(ids []string) {
	a.onMain(func() {
		cfg := a.config()
		if cfg == nil || cfg.AI == nil {
			return
		}
		existing := map[string]config.AIModel{}
		for _, m := range cfg.AI.Models {
			existing[m.ID] = m
		}

		merged := make([]config.AIModel, 0, len(ids))
		added := 0
		for _, id := range ids {
			if m, ok := existing[id]; ok {
				merged = append(merged, m)
			} else {
				merged = append(merged, config.AIModel{ID: id, Temperature: 0.3, MaxTokens: 4096})
				added++
			}
		}

		newActive := cfg.AI.ActiveModel
		if newActive == "" || !hasModel(merged, newActive) {
			if len(merged) > 0 {
				newActive = merged[0].ID
			}
		}

		a.updateAIConfig(func(upd *AIConfigUpdate) {
			upd.Models = merged
			upd.ActiveModel = newActive
		})

		a.modelDetectMsg = fmt.Sprintf("探测到 %d 个模型（新增 %d 个），已全部保存", len(merged), added)
		a.modelDetectOK = true
		a.invalidateSettings()
	})
}

// copyModels returns a shallow copy of the model slice.
func copyModels(src []config.AIModel) []config.AIModel {
	if src == nil {
		return nil
	}
	out := make([]config.AIModel, len(src))
	copy(out, src)
	return out
}

// hasModel checks whether a model id exists in the list.
func hasModel(models []config.AIModel, id string) bool {
	for _, m := range models {
		if m.ID == id {
			return true
		}
	}
	return false
}

// AIConfigUpdate carries the fields the settings page may change.
// Bool fields are pointers so we can tell "not set" from "set to false".
type AIConfigUpdate struct {
	Enabled                          *bool
	Endpoint, APIKey, Model          string
	Approval                         string
	Terminal                         string
	Participation                    string
	IncludeServerInfo, IncludeHealth *bool
	MemoryEnabled                    *bool
	MemoryPath                       string
	MaxConcurrent                    *int
	// Model management.
	Models      []config.AIModel // full replacement of the model list
	ActiveModel string           // separate from Model for clarity
}

// updateAIConfig writes the AI block through config_edit (ai_save). The
// payload is a patch: ai_save merges key by key onto the live block, so only
// the keys this update names travel (a literal api_key config_get never
// returned stays untouched), and a nested block (policy, context, memory) is
// sent whole, built from the snapshot.
func (a *App) updateAIConfig(fn func(*AIConfigUpdate)) {
	base := a.config()
	if base == nil || base.AI == nil {
		return
	}
	upd := &AIConfigUpdate{}
	fn(upd)
	patch := map[string]any{}
	if upd.Enabled != nil {
		patch["enabled"] = *upd.Enabled
	}
	if upd.Endpoint != "" {
		patch["endpoint"] = upd.Endpoint
	}
	if upd.APIKey != "" {
		patch["api_key"] = upd.APIKey
	}
	if upd.Model != "" {
		patch["active_model"] = upd.Model
	}
	if upd.ActiveModel != "" {
		patch["active_model"] = upd.ActiveModel
	}
	if upd.Models != nil {
		patch["models"] = upd.Models
	}
	policy := base.AI.Policy
	policyChanged := false
	if upd.Approval != "" {
		policy.Approval = upd.Approval
		policyChanged = true
	}
	if upd.Terminal != "" {
		policy.Terminal = upd.Terminal
		policyChanged = true
	}
	if upd.Participation != "" {
		policy.Participation = upd.Participation
		policyChanged = true
	}
	if upd.MaxConcurrent != nil {
		policy.MaxConcurrent = *upd.MaxConcurrent
		policyChanged = true
	}
	if policyChanged {
		patch["policy"] = policy
	}
	ctxBlock := base.AI.Context
	ctxChanged := false
	if upd.IncludeServerInfo != nil {
		ctxBlock.IncludeServerInfo = *upd.IncludeServerInfo
		ctxChanged = true
	}
	if upd.IncludeHealth != nil {
		ctxBlock.IncludeHealth = *upd.IncludeHealth
		ctxChanged = true
	}
	if ctxChanged {
		patch["context"] = ctxBlock
	}
	mem := base.AI.Memory
	memChanged := false
	if upd.MemoryEnabled != nil {
		mem.Enabled = *upd.MemoryEnabled
		memChanged = true
	}
	if upd.MemoryPath != "" {
		mem.Path = upd.MemoryPath
		memChanged = true
	}
	if memChanged {
		patch["memory"] = mem
	}
	if len(patch) > 0 {
		if data, err := json.Marshal(patch); err == nil {
			if err := a.configEdit(proto.ConfigEdit{Action: proto.ConfigAISave, Data: data}); err != nil {
				a.aiErr = err.Error()
			}
		}
	}

	// Install the global AI participation for the shared ops gate and rebuild
	// the scene catalogue, so the AI badges on the scene cards follow the new
	// value even when the AI engine is off.
	newCfg := a.config()
	if newCfg == nil {
		return
	}
	if newCfg.AI != nil {
		_ = opstools.SetAIParticipation(newCfg.AI.Policy.Participation)
	}
	a.opsReloadScenesIfLoaded()

	// The Copilot runs on the server now (copilot_send): refresh whether it is
	// available rather than restarting a client-side engine.
	a.mu.Lock()
	a.copilotOn = newCfg.AI != nil && newCfg.AI.Enabled
	a.aiErr = ""
	a.mu.Unlock()
	a.invalidateSettings()
}
