package ai

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/go-gocel/gocel/admission"
	gocelagent "github.com/go-gocel/gocel/agent"
	"github.com/go-gocel/gocel/extension"
	"github.com/nonex-code/hufu-ssh/internal/ipc"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// newSSHExtension is the SSH tool set exposed to the gocel agent. gocel derives
// the extension's description from the callables it actually holds, so the
// domain providers' tools (ssh_read, ssh_health, …) are described alongside the
// five base ones.
func newSSHExtension(ep ipc.Endpoint) extension.Extension {
	base := []extension.Callable{
		&sshExecCallable{ep: ep},
		&sshUploadCallable{ep: ep},
		&sshDownloadCallable{ep: ep},
		&sshPingCallable{ep: ep},
		&sshListHostsCallable{ep: ep},
	}
	return extension.NewExtension("ssh", MergeTools(base, ep), nil)
}

// newLocalExtension exposes the read-only part of gocel's general tool set:
// finding files, reading them and searching their contents. write, edit and
// terminal stay out: an SSH client has no reason to let the model change or
// execute anything on the local machine.
//
// gocel v0.10.0 exposes only the whole filesystem extension, so the read-only
// subset is selected from its callables by name.
//
// No workspace is bound, by request: absolute local paths are allowed (with no
// workspace the path resolver returns the path untouched). The callables still
// declare Read only, so they never carry write or exec effects.
func newLocalExtension() extension.Extension {
	var cs []extension.Callable
	for _, c := range gocelagent.FileSystem().Callables() {
		switch c.Name() {
		case "read", "grep", "find":
			cs = append(cs, c)
		}
	}
	return extension.NewExtension("local", cs, nil)
}

// ── ssh_exec ────────────────────────────────────────────────────────────────

type sshExecCallable struct{ ep ipc.Endpoint }

func (c *sshExecCallable) Name() string { return "ssh_exec" }
func (c *sshExecCallable) Description() string {
	return "在远程主机上执行命令，返回 stdout/stderr。host 是配置的别名。"
}
func (c *sshExecCallable) Meta() extension.ToolMeta {
	return extension.ToolMeta{
		Kind:    extension.ToolKindFunction,
		Source:  extension.HostGo,
		Effects: []admission.Effect{admission.EffectExec, admission.EffectRead},
	}
}
func (c *sshExecCallable) Schema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"host":    map[string]any{"type": "string", "description": "主机别名，用 ssh_hosts 查看（只列 AI 被允许操作的主机）；标记 temporary 的主机是窗口临时连的，没保存"},
			"command": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "命令及其参数"},
			"sudo":    map[string]any{"type": "boolean", "description": "是否通过 sudo 提权执行"},
			"workdir": map[string]any{"type": "string", "description": "工作目录（可选）"},
			"timeout": map[string]any{"type": "integer", "description": "超时秒数（可选）"},
		},
		"required": []any{"host", "command"},
	}
}
func (c *sshExecCallable) Run(ctx context.Context, env extension.Run, argsJSON string) (string, error) {
	var args struct {
		Host    string   `json:"host"`
		Command []string `json:"command"`
		Elevate bool     `json:"sudo"`
		Workdir string   `json:"workdir"`
		Timeout int      `json:"timeout"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return "", fmt.Errorf("ssh_exec: %w", err)
	}
	resp := callAI(ctx, c.ep, proto.Request{
		Op:        proto.OpExec,
		Source:    proto.SourceAI,
		Tool:      "ssh_exec",
		SessionID: runSessionID(env),
		Host:      args.Host,
		Command:   args.Command,
		Elevate:   args.Elevate,
		Workdir:   args.Workdir,
		Timeout:   args.Timeout,
	})
	if resp.Error != nil {
		return "", fmt.Errorf("ssh_exec %s: %s", args.Host, resp.Error.Message)
	}
	if resp.ExitCode != nil && *resp.ExitCode != 0 {
		return fmt.Sprintf("exit %d\n%s\n%s", *resp.ExitCode, resp.Stdout, resp.Stderr), nil
	}
	return resp.Stdout, nil
}

// ── ssh_upload ──────────────────────────────────────────────────────────────

type sshUploadCallable struct{ ep ipc.Endpoint }

func (c *sshUploadCallable) Name() string { return "ssh_upload" }
func (c *sshUploadCallable) Description() string {
	return "上传本地文件到远程主机（SFTP）。"
}
func (c *sshUploadCallable) Meta() extension.ToolMeta {
	return extension.ToolMeta{
		Kind:    extension.ToolKindFunction,
		Source:  extension.HostGo,
		Effects: []admission.Effect{admission.EffectWrite, admission.EffectExec},
	}
}
func (c *sshUploadCallable) Schema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"host":   map[string]any{"type": "string", "description": "主机别名"},
			"local":  map[string]any{"type": "string", "description": "本地文件路径"},
			"remote": map[string]any{"type": "string", "description": "远程目标路径"},
			"mkdir":  map[string]any{"type": "boolean", "description": "是否创建父目录"},
			"verify": map[string]any{"type": "boolean", "description": "是否校验 SHA256"},
		},
		"required": []any{"host", "local", "remote"},
	}
}
func (c *sshUploadCallable) Run(ctx context.Context, env extension.Run, argsJSON string) (string, error) {
	var args struct {
		Host   string `json:"host"`
		Local  string `json:"local"`
		Remote string `json:"remote"`
		Mkdir  bool   `json:"mkdir"`
		Verify bool   `json:"verify"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return "", fmt.Errorf("ssh_upload: %w", err)
	}
	resp := callAI(ctx, c.ep, proto.Request{
		Op:        proto.OpUpload,
		Source:    proto.SourceAI,
		Tool:      "ssh_upload",
		SessionID: runSessionID(env),
		Host:      args.Host,
		Local:     args.Local,
		Remote:    args.Remote,
		Mkdir:     args.Mkdir,
		Verify:    args.Verify,
	})
	if resp.Error != nil {
		return "", fmt.Errorf("ssh_upload %s: %s", args.Host, resp.Error.Message)
	}
	return fmt.Sprintf("已上传 %s → %s:%s (%d bytes)", args.Local, args.Host, args.Remote, resp.Bytes), nil
}

// ── ssh_download ────────────────────────────────────────────────────────────

type sshDownloadCallable struct{ ep ipc.Endpoint }

func (c *sshDownloadCallable) Name() string        { return "ssh_download" }
func (c *sshDownloadCallable) Description() string { return "从远程主机下载文件（SFTP）。" }
func (c *sshDownloadCallable) Meta() extension.ToolMeta {
	return extension.ToolMeta{
		Kind:    extension.ToolKindFunction,
		Source:  extension.HostGo,
		Effects: []admission.Effect{admission.EffectRead, admission.EffectExec},
	}
}
func (c *sshDownloadCallable) Schema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"host":   map[string]any{"type": "string", "description": "主机别名"},
			"remote": map[string]any{"type": "string", "description": "远程文件路径"},
			"local":  map[string]any{"type": "string", "description": "本地目标路径"},
			"verify": map[string]any{"type": "boolean", "description": "是否校验 SHA256"},
		},
		"required": []any{"host", "remote", "local"},
	}
}
func (c *sshDownloadCallable) Run(ctx context.Context, env extension.Run, argsJSON string) (string, error) {
	var args struct {
		Host   string `json:"host"`
		Remote string `json:"remote"`
		Local  string `json:"local"`
		Verify bool   `json:"verify"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return "", fmt.Errorf("ssh_download: %w", err)
	}
	resp := callAI(ctx, c.ep, proto.Request{
		Op:        proto.OpDownload,
		Source:    proto.SourceAI,
		Tool:      "ssh_download",
		SessionID: runSessionID(env),
		Host:      args.Host,
		Remote:    args.Remote,
		Local:     args.Local,
		Verify:    args.Verify,
	})
	if resp.Error != nil {
		return "", fmt.Errorf("ssh_download %s: %s", args.Host, resp.Error.Message)
	}
	return fmt.Sprintf("已下载 %s:%s → %s (%d bytes)", args.Host, args.Remote, args.Local, resp.Bytes), nil
}

// ── ssh_ping ────────────────────────────────────────────────────────────────

type sshPingCallable struct{ ep ipc.Endpoint }

func (c *sshPingCallable) Name() string        { return "ssh_ping" }
func (c *sshPingCallable) Description() string { return "验证与远程主机的连接和认证。" }
func (c *sshPingCallable) Meta() extension.ToolMeta {
	return extension.ToolMeta{
		Kind:    extension.ToolKindFunction,
		Source:  extension.HostGo,
		Effects: []admission.Effect{admission.EffectRead},
	}
}
func (c *sshPingCallable) Schema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"host":    map[string]any{"type": "string", "description": "主机别名"},
			"timeout": map[string]any{"type": "integer", "description": "超时秒数（可选）"},
		},
		"required": []any{"host"},
	}
}
func (c *sshPingCallable) Run(ctx context.Context, env extension.Run, argsJSON string) (string, error) {
	var args struct {
		Host    string `json:"host"`
		Timeout int    `json:"timeout"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return "", fmt.Errorf("ssh_ping: %w", err)
	}
	resp := callAI(ctx, c.ep, proto.Request{
		Op:        proto.OpPing,
		Source:    proto.SourceAI,
		Tool:      "ssh_ping",
		SessionID: runSessionID(env),
		Host:      args.Host,
		Timeout:   args.Timeout,
	})
	if resp.Error != nil {
		return "", fmt.Errorf("ssh_ping %s: %s", args.Host, resp.Error.Message)
	}
	return fmt.Sprintf("%s: 连接正常 (%dms)", args.Host, resp.DurationMs), nil
}

// ── ssh_hosts ───────────────────────────────────────────────────────────────

type sshListHostsCallable struct{ ep ipc.Endpoint }

// sshHostsDescription is the one wording for what ssh_hosts answers. The
// daemon filters the list by each host's「允许 AI 操作」setting before the reply
// leaves it, so a host missing from the list is not merely unlisted — it is
// refused, and the model must not substitute another alias for it. The system
// prompt (engine.go) tells the same story, so the two are kept in step.
const sshHostsDescription = "列出 AI 被允许操作的主机别名（包含窗口临时连接、未保存的主机，输出里标 temporary）。" +
	"不在列表里的主机对 AI 不可见，对它们的操作会被 daemon 拒绝。"

func (c *sshListHostsCallable) Name() string { return "ssh_hosts" }
func (c *sshListHostsCallable) Description() string {
	return sshHostsDescription
}
func (c *sshListHostsCallable) Meta() extension.ToolMeta {
	return extension.ToolMeta{
		Kind:    extension.ToolKindFunction,
		Source:  extension.HostGo,
		Effects: []admission.Effect{admission.EffectRead},
	}
}
func (c *sshListHostsCallable) Schema() map[string]any {
	return map[string]any{
		"type":       "object",
		"properties": map[string]any{},
	}
}
func (c *sshListHostsCallable) Run(ctx context.Context, env extension.Run, argsJSON string) (string, error) {
	resp := callAI(ctx, c.ep, proto.Request{Op: proto.OpHosts, Source: proto.SourceAI, Tool: "ssh_hosts", SessionID: runSessionID(env)})
	// The daemon's message is handed on as it stands: when a host is refused
	// (「AI 不允许操作主机 …」) or an approval is denied, the model has to read
	// the same words the human sees.
	if resp.Error != nil {
		return "", fmt.Errorf("ssh_hosts: %s", resp.Error.Message)
	}
	var b strings.Builder
	for _, h := range resp.Hosts {
		// A temporary host is one the human opened from the window without
		// saving it: it works now, and is gone once its last session closes.
		mark := ""
		if h.Temporary {
			mark = " [temporary, not saved]"
		}
		fmt.Fprintf(&b, "%s (%s@%s)%s\n", h.Alias, h.User, h.Addr, mark)
	}
	return b.String(), nil
}
