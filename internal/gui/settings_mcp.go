package gui

// MCP settings are the external tool-server list. The page edits config.MCP,
// tests a server by starting it, and imports/exports the common mcpServers
// JSON shape used by other MCP hosts.

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/config"
	"github.com/nonex-code/hufu-ssh/internal/mcpclient"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

func (a *App) mcpSettings(c *ui.Context, t *ui.Theme) {
	cfg := a.config()
	if cfg == nil {
		ui.Text(c, tr("请先解锁 vault")).FontSize(fontSmall).TextColor(t.TextMuted)
		return
	}
	servers := append([]config.MCPServer(nil), cfg.MCP.Servers...)

	section(c, t, "外部 MCP 服务器")
	ui.Text(c, "连接外部 stdio / HTTP MCP server：权限、审计与配置里的键用 server.tool，发给模型的工具名按 [a-zA-Z0-9_-] 规整为 server__tool（供应商不接受点号）。").FontSize(fontMicro).TextColor(t.TextMuted)
	ui.Row(c).Gap(gapSmall).Children(func() {
		if ui.Button(c.Key("mcp:import"), "导入 JSON").Height(controlH).Clicked() {
			go a.importMCPConfig()
		}
		if ui.Button(c.Key("mcp:export"), "导出 JSON").Height(controlH).Clicked() {
			go a.exportMCPConfig()
		}
		if ui.Button(c.Key("mcp:add"), "＋ 添加服务器").Height(controlH).Clicked() {
			servers = append(servers, config.MCPServer{Name: "server", Enabled: true, Transport: "stdio", Timeout: config.Duration(30 * time.Second)})
			a.saveMCPServers(servers)
		}
	})
	if a.mcpMsg != "" {
		ui.Text(c, a.mcpMsg).FontSize(fontSmall).TextColor(t.TextMuted)
	}

	for i := range servers {
		srv := &servers[i]
		ui.Column(c).FillWidth().Padding(12).Gap(6).Border(1, t.Border).Radius(8).Children(func() {
			ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
				en := srv.Enabled
				if ui.Checkbox(c.Key(fmt.Sprintf("mcp:en:%d", i)), &en, "").Changed() {
					srv.Enabled = en
					a.saveMCPServers(servers)
				}
				name := srv.Name
				if ui.TextInput(c.Key(fmt.Sprintf("mcp:name:%d", i)), &name).Grow(1).Height(controlH).Placeholder("server").Changed() {
					srv.Name = name
					a.saveMCPServers(servers)
				}
				del := ui.ButtonBase(c.Key(fmt.Sprintf("mcp:del:%d", i))).Width(controlH).Height(controlH).Radius(radiusTab)
				del.Children(func() { ui.Text(c, "✕").FontSize(fontSmall).TextColor(t.TextMuted) })
				if del.Hovered() {
					del.Background(t.SurfaceHover)
				}
				if del.Clicked() {
					// Removing a server is one press away from its config and its
					// tools: the card asks once more, right here (#510 P2-4).
					a.mcpDelFor = srv.Name
					a.invalidate()
				}
			})

			transport := srv.Transport
			if transport == "" {
				transport = "stdio"
			}
			ui.Row(c).Gap(gapSmall).AlignItems(ui.Center).Children(func() {
				sel := 0
				if transport == "http" {
					sel = 1
				}
				if ui.Segmented(c.Key(fmt.Sprintf("mcp:transport:%d", i)), &sel, "stdio", "http").Changed() {
					if sel == 0 {
						srv.Transport = "stdio"
					} else {
						srv.Transport = "http"
					}
					a.saveMCPServers(servers)
				}
				to := int(time.Duration(srv.Timeout) / time.Second)
				if to <= 0 {
					to = 30
				}
				ui.Text(c, "超时(s)").FontSize(fontMicro).TextColor(t.TextMuted)
				toF := float64(to)
				if ui.NumberInput(c.Key(fmt.Sprintf("mcp:timeout:%d", i)), &toF, 1, 600, 1).Changed() {
					srv.Timeout = config.Duration(time.Duration(int(toF)) * time.Second)
					a.saveMCPServers(servers)
				}
				if ui.Button(c.Key(fmt.Sprintf("mcp:test:%d", i)), "测试连接").Height(controlH).Clicked() {
					go a.testMCPServer(*srv)
				}
			})

			if transport == "http" {
				url := srv.URL
				if ui.TextInput(c.Key(fmt.Sprintf("mcp:url:%d", i)), &url).Height(controlH).Placeholder("https://example.com/mcp").Changed() {
					srv.URL = url
					a.saveMCPServers(servers)
				}
			} else {
				cmd := srv.Command
				if ui.TextInput(c.Key(fmt.Sprintf("mcp:cmd:%d", i)), &cmd).Height(controlH).Placeholder("npx").Changed() {
					srv.Command = cmd
					a.saveMCPServers(servers)
				}
				args := strings.Join(srv.Args, " ")
				if ui.TextInput(c.Key(fmt.Sprintf("mcp:args:%d", i)), &args).Height(controlH).Placeholder("-y @modelcontextprotocol/server-filesystem /tmp").Changed() {
					srv.Args = strings.Fields(args)
					a.saveMCPServers(servers)
				}
			}

			headers := headerLines(srv.Headers)
			if ui.TextArea(c, &headers).Height(56).Placeholder("Header: env:NAME").Changed() {
				srv.Headers = parseHeaderLines(headers)
				a.saveMCPServers(servers)
			}

			// What 测试连接 answered is stated in this card, under the button
			// that asked (#507 P1-2⑦).
			if a.mcpTestFor == srv.Name && a.mcpTestNote != "" {
				ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
					ui.Icon(c, icon("alert")).Size(iconSize, iconSize).TextColor(t.TextMuted)
					ui.Text(c, a.mcpTestNote).FontSize(fontSmall).TextColor(t.TextMuted).Grow(1).Shrink(1)
				})
			}
			// The second confirmation of ✕ sits in the same card.
			if a.mcpDelFor == srv.Name {
				ui.Row(c).FillWidth().Wrap().GapX(gapSmall).GapY(gapSmall).AlignItems(ui.Center).Children(func() {
					ui.Text(c, fmt.Sprintf(tr("确认删除 MCP 服务器 %s？"), srv.Name)).
						FontSize(fontSmall).Bold().TextColor(t.Warning)
					if ui.PrimaryButton(c.Key("mcp:del:yes:"+srv.Name), tr("确认删除")).Clicked() {
						a.mcpDelFor = ""
						a.deleteMCPServer(srv.Name)
					}
					if ui.Button(c.Key("mcp:del:no:"+srv.Name), tr("取消")).Clicked() {
						a.mcpDelFor = ""
						a.invalidate()
					}
				})
			}
		})
	}
	section(c, t, "工具权限")
	perm := permissionLines(cfg.MCP.Permissions)
	if ui.TextArea(c, &perm).Height(90).Placeholder("server.tool=allow\nserver=deny\n*=approval").Changed() {
		a.saveMCPPermissions(parsePermissionLines(perm))
	}
	ui.Text(c, tr("allow 直接调用；approval 每次调用先在窗口里弹出确认，拒绝则不执行；deny 直接拒绝。未列出的工具依次按 server.tool、server、* 匹配，默认 allow。")).
		FontSize(fontMicro).TextColor(t.TextMuted)
}

// saveMCPServers writes a copy of the server list and restarts the AI engine so
// the new tool set is discovered. The whole block is one config_edit (mcp_save,
// which replaces cfg.MCP): the snapshot's permissions and limits travel with
// it, and the save is refused while config_get hid a literal MCP secret, since
// echoing the redacted value back would store "" where a token was.
func (a *App) saveMCPServers(servers []config.MCPServer) {
	cfg := a.config()
	if cfg == nil {
		return
	}
	mcp := cfg.MCP
	mcp.Servers = append([]config.MCPServer(nil), servers...)
	a.saveMCPBlock(mcp)
}

func (a *App) saveMCPPermissions(perms map[string]string) {
	cfg := a.config()
	if cfg == nil {
		return
	}
	mcp := cfg.MCP
	mcp.Permissions = perms
	a.saveMCPBlock(mcp)
}

// saveMCPBlock sends the whole mcp.* block as one mcp_save.
func (a *App) saveMCPBlock(mcp config.MCPConfig) {
	rc := a.client()
	if rc == nil {
		return
	}
	// TODO(server): mcp_save replaces the whole block, so a literal header/env
	// value that config_get redacted ("" with headers_set/env_set) cannot be
	// sent back without clearing it. Refuse rather than wipe the secret.
	if rc.mcpSecrets() {
		a.mcpMsg = tr("保存失败：") + tr("这个服务端的 MCP 配置里有口令，config_get 只回脱敏后的空值；mcp_save 整块替换会把它写成空。等 mcp_save 支持按 key 合并后再改。")
		a.invalidate()
		return
	}
	data, err := json.Marshal(map[string]any{
		// Explicit, even when empty: the server decodes the payload onto the
		// live block, and an omitted key would leave the old list in place
		// (deleting the last server would not take).
		"servers":        mcpServersOrEmpty(mcp.Servers),
		"permissions":    mcp.Permissions,
		"max_bytes":      mcp.MaxBytes,
		"max_concurrent": mcp.MaxConcurrent,
	})
	if err != nil {
		return
	}
	if err := a.configEdit(proto.ConfigEdit{Action: proto.ConfigMCPSave, Data: data}); err != nil {
		a.mcpMsg = tr("保存失败：") + err.Error()
		a.invalidate()
		return
	}
	a.updateAIConfig(func(*AIConfigUpdate) {})
}

// mcpServersOrEmpty keeps an empty server list as [] rather than null/absent.
func mcpServersOrEmpty(servers []config.MCPServer) []config.MCPServer {
	if servers == nil {
		return []config.MCPServer{}
	}
	return servers
}

// deleteMCPServer drops one server from the MCP list once its card asked
// once more (#510 P2-4), and forgets the 测试连接 answer about it.
func (a *App) deleteMCPServer(name string) {
	cfg := a.config()
	if cfg == nil {
		return
	}
	out := make([]config.MCPServer, 0, len(cfg.MCP.Servers))
	for _, s := range cfg.MCP.Servers {
		if s.Name != name {
			out = append(out, s)
		}
	}
	a.saveMCPServers(out)
	if a.mcpTestFor == name {
		a.mcpTestFor, a.mcpTestNote = "", ""
	}
	a.invalidate()
}

// mcpTestNoteText is what 测试连接 says about one server: the number of tools it
// offered, or that it could not be reached at all.
func mcpTestNoteText(name string, tools int) string {
	if tools == 0 {
		return fmt.Sprintf(tr("%s：连接失败或没有工具（看终端日志）"), name)
	}
	return fmt.Sprintf(tr("%s：%d 个工具"), name, tools)
}

// mcpTestAnswer records the answer of 测试连接 for the server card it belongs
// to: a message only its own card draws (#507 P1-2⑦).
func (a *App) mcpTestAnswer(name string, tools int) {
	a.mcpTestFor = name
	a.mcpTestNote = mcpTestNoteText(name, tools)
	a.invalidate()
}

func (a *App) testMCPServer(srv config.MCPServer) {
	srv.Enabled = true
	m := mcpclient.NewManager(config.MCPConfig{Servers: []config.MCPServer{srv}}, nil, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	m.Start(ctx)
	tools := m.Tools()
	_ = m.Close()
	a.onMain(func() { a.mcpTestAnswer(srv.Name, len(tools)) })
}

func headerLines(h map[string]string) string {
	if len(h) == 0 {
		return ""
	}
	var b strings.Builder
	for k, v := range h {
		b.WriteString(k + ": " + v + "\n")
	}
	return b.String()
}

func parseHeaderLines(s string) map[string]string {
	out := map[string]string{}
	for _, line := range strings.Split(s, "\n") {
		k, v, ok := strings.Cut(line, ":")
		if !ok || strings.TrimSpace(k) == "" {
			continue
		}
		out[strings.TrimSpace(k)] = strings.TrimSpace(v)
	}
	return out
}

func permissionLines(p map[string]string) string {
	if len(p) == 0 {
		return ""
	}
	var b strings.Builder
	for k, v := range p {
		b.WriteString(k + "=" + v + "\n")
	}
	return b.String()
}

func parsePermissionLines(s string) map[string]string {
	out := map[string]string{}
	for _, line := range strings.Split(s, "\n") {
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		if k != "" && (v == "allow" || v == "approval" || v == "deny") {
			out[k] = v
		}
	}
	return out
}

// importMCPConfig reads the common {"mcpServers":{...}} JSON.
func (a *App) importMCPConfig() {
	path, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
		Title:   tr("导入 MCP 配置"),
		Filters: []mygo.FileFilter{{Name: "JSON", Extensions: []string{"json"}}},
	})
	if err != nil || len(path) == 0 {
		return
	}
	b, err := os.ReadFile(path[0])
	if err != nil {
		a.setMCPMsg("读取失败：" + err.Error())
		return
	}
	var doc struct {
		MCPServers map[string]struct {
			Command string            `json:"command"`
			Args    []string          `json:"args"`
			Env     []string          `json:"env"`
			URL     string            `json:"url"`
			Headers map[string]string `json:"headers"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		a.setMCPMsg("解析失败：" + err.Error())
		return
	}
	if a.config() == nil {
		return
	}
	cfg := a.config()
	servers := append([]config.MCPServer(nil), cfg.MCP.Servers...)
	seen := map[string]bool{}
	for _, s := range servers {
		seen[s.Name] = true
	}
	for name, s := range doc.MCPServers {
		if seen[name] {
			continue
		}
		srv := config.MCPServer{Name: name, Enabled: true, Command: s.Command, Args: s.Args, Env: s.Env, URL: s.URL, Headers: s.Headers, Timeout: config.Duration(30 * time.Second)}
		if srv.URL != "" {
			srv.Transport = "http"
		} else {
			srv.Transport = "stdio"
		}
		servers = append(servers, srv)
	}
	a.saveMCPServers(servers)
	a.setMCPMsg(fmt.Sprintf("已导入 %d 个服务器", len(doc.MCPServers)))
}

func (a *App) exportMCPConfig() {
	cfg := a.config()
	if cfg == nil {
		return
	}
	doc := map[string]any{"mcpServers": map[string]any{}}
	servers := doc["mcpServers"].(map[string]any)
	for _, s := range cfg.MCP.Servers {
		servers[s.Name] = map[string]any{
			"command": s.Command, "args": s.Args, "env": s.Env,
			"url": s.URL, "headers": s.Headers,
		}
	}
	b, _ := json.MarshalIndent(doc, "", "  ")
	path, err := mygo.Dialog.Save(mygo.SaveDialogOptions{
		Title:       tr("导出 MCP 配置"),
		DefaultPath: "mcp.json",
		Filters:     []mygo.FileFilter{{Name: "JSON", Extensions: []string{"json"}}},
	})
	if err != nil || path == "" {
		return
	}
	if err := os.WriteFile(path, b, 0o600); err != nil {
		a.setMCPMsg("导出失败：" + err.Error())
		return
	}
	a.setMCPMsg("已导出：" + path)
}

func (a *App) setMCPMsg(s string) {
	a.onMain(func() {
		a.mcpMsg = s
		a.invalidate()
	})
}

// --- host actions ------------------------------------------------------------

func (a *App) copyMCPConfig() {
	snippet := a.mcpSnippet()
	a.copyText(snippet)
	a.mu.Lock()
	a.copied = true
	a.mu.Unlock()
	a.invalidate()
	go func() {
		time.Sleep(2 * time.Second)
		a.onMain(func() {
			a.mu.Lock()
			a.copied = false
			a.mu.Unlock()
			a.invalidate()
		})
	}()
}

// mcpParticipation is the value the generated MCP config passes in
// HUFU_AI_PARTICIPATION (issue #44 phase 2): the configured global AI
// participation when the vault is unlocked, otherwise the safe default ask —
// the MCP process itself never opens the vault (internal/mcp), so this is how
// the configured "AI 参与程度" reaches it.
func (a *App) mcpParticipation() string {
	if cfg := a.config(); cfg != nil && cfg.AI != nil && cfg.AI.Policy.Participation != "" {
		return cfg.AI.Policy.Participation
	}
	return config.AIParticipationAsk
}

// mcpSnippet is the MCP config the window copies for the AI host. It carries
// HUFU_AI_PARTICIPATION so the spawned `hufu-ssh mcp` process runs with the
// same AI participation as the window (ask when the vault is still locked).
func (a *App) mcpSnippet() string {
	exe, err := os.Executable()
	if err != nil {
		exe = "hufu-ssh"
	}
	return fmt.Sprintf(`{
  "mcpServers": {
    "ssh": {
      "command": %q,
      "args": ["mcp"],
      "env": {
        "HUFU_AI_PARTICIPATION": %q
      }
    }
  }
}`, exe, a.mcpParticipation())
}
