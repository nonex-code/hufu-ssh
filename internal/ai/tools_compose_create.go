package ai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/go-gocel/gocel/admission"
	"github.com/go-gocel/gocel/extension"

	"github.com/nonex-code/hufu-ssh/internal/container"
	"github.com/nonex-code/hufu-ssh/internal/ipc"
)

// ssh_compose_create is the compose page's 新建编排 for the in-app AI (issue
// #44 phase 2): write a compose file into a project directory on the host and,
// unless start=false, bring the project up in the same shell line. The command
// comes from container.ComposeCreateCommand — the exact builder the 新建编排
// form uses — so the base64 write, the quoting and the "up only runs if the
// write succeeded" grouping cannot drift between the window and the model.
// Plan-first: without confirm=true and dry_run=false the tool returns the plan
// after one read-only `compose ls` guard and changes nothing; the real run is
// an ordinary OpExec carrying RequireApproval.
func init() { RegisterToolProvider(composeCreateAIToolProvider) }

func composeCreateAIToolProvider(ep ipc.Endpoint) []extension.Callable {
	return []extension.Callable{&sshComposeCreateCallable{ep: ep}}
}

type sshComposeCreateCallable struct{ ep ipc.Endpoint }

func (c *sshComposeCreateCallable) Name() string { return "ssh_compose_create" }

func (c *sshComposeCreateCallable) Description() string {
	return "新建一个 compose 编排：把 content 写进主机上 dir 目录的 compose 文件（base64 解码方式写入，不经远端 shell 解析），" +
		"start=true（默认）时紧接着在同一命令行里 up -d。会修改主机状态。" +
		"默认 dry-run：不带 confirm 只返回计划并在远端做一次只读的 compose ls 检查（项目是否已存在），不改动主机；" +
		"真正执行必须 confirm=true 且 dry_run=false，届时走 OpExec + RequireApproval，会先弹出人工审批并写入审计。" +
		"目录必须已存在；project 只接受小写字母、数字、- 和 _。" + writeParticipationNote
}
func (c *sshComposeCreateCallable) Meta() extension.ToolMeta {
	return extension.ToolMeta{Kind: extension.ToolKindFunction, Source: extension.HostGo,
		Effects: []admission.Effect{admission.EffectExec, admission.EffectWrite}}
}
func (c *sshComposeCreateCallable) Schema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"host":    map[string]any{"type": "string", "description": "主机别名"},
			"backend": backendProp(),
			"project": map[string]any{"type": "string", "description": "compose 项目名（小写字母、数字、- 和 _）"},
			"dir":     map[string]any{"type": "string", "description": "项目目录（必须已存在）；compose 文件写在该目录里"},
			"content": map[string]any{"type": "string", "description": "compose 文件内容（YAML；上限 16 KiB）"},
			"start":   map[string]any{"type": "boolean", "description": "写完后是否 up -d，默认 true；false = 只保存不启动"},
			"confirm": confirmProp(),
			"dry_run": dryRunProp(),
		},
		"required": []any{"host", "project", "dir", "content"},
	}
}

func (c *sshComposeCreateCallable) Run(ctx context.Context, env extension.Run, argsJSON string) (string, error) {
	var a struct {
		Host    string `json:"host"`
		Backend string `json:"backend"`
		Project string `json:"project"`
		Dir     string `json:"dir"`
		Content string `json:"content"`
		Start   *bool  `json:"start"`
		Confirm bool   `json:"confirm"`
		DryRun  *bool  `json:"dry_run"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &a); err != nil {
		return "", fmt.Errorf("ssh_compose_create: %w", err)
	}
	if strings.TrimSpace(a.Host) == "" {
		return "", fmt.Errorf("ssh_compose_create: host is required")
	}
	if strings.TrimSpace(a.Project) == "" || strings.TrimSpace(a.Dir) == "" || strings.TrimSpace(a.Content) == "" {
		return "", fmt.Errorf("ssh_compose_create: project, dir and content are required")
	}
	execute, err := aiWriteExecute(c.Name(), a.Confirm, a.DryRun)
	if err != nil {
		return "", err
	}
	sid := runSessionID(env)
	b, _, err := pickContainerBackend(ctx, c.ep, c.Name(), a.Host, a.Backend, sid)
	if err != nil {
		if errors.Is(err, errNoContainerBackend) {
			return "", fmt.Errorf("ssh_compose_create: no docker or podman on %s", a.Host)
		}
		return "", err
	}
	start := a.Start == nil || *a.Start
	cmd, err := container.ComposeCreateCommand(b, a.Project, a.Dir, a.Content, start)
	if err != nil {
		return "", fmt.Errorf("ssh_compose_create: %w", err)
	}
	path, perr := container.ComposeFilePath(a.Dir)
	if perr != nil {
		return "", fmt.Errorf("ssh_compose_create: %w", perr)
	}
	// Read-only guard: is a project of that name already listed?
	guardCmd, gerr := container.ComposeLSCommand(b)
	if gerr != nil {
		return "", fmt.Errorf("ssh_compose_create: %w", gerr)
	}
	guard, gerr := runContainerCommand(ctx, c.ep, c.Name(), a.Host, guardCmd, sid,
		containerRunOpts{MaxBytes: containerOutputMaxBytes})
	if gerr != nil {
		return "", gerr
	}
	existing := container.ComposeProjectListed(guard.Out, a.Project)
	lines := strings.Count(strings.TrimRight(a.Content, "\n"), "\n") + 1
	plan := []string{cmd}
	if start {
		plan = append(plan, fmt.Sprintf("写入 %s（%d 字节，%d 行），然后 up -d", path, len(a.Content), lines))
	} else {
		plan = append(plan, fmt.Sprintf("只写入 %s（%d 字节，%d 行），不启动（start=false）", path, len(a.Content), lines))
	}
	if existing {
		plan = append(plan, "目标主机上已有同名 compose 项目 "+a.Project+"：up -d 会按新文件重建有变化的服务")
	}
	extra := map[string]any{
		"backend":      string(b),
		"project":      a.Project,
		"dir":          a.Dir,
		"path":         path,
		"start":        start,
		"bytes":        len(a.Content),
		"lines":        lines,
		"found":        existing,
		"guard_output": guard.Out,
	}
	return writeFinish(ctx, c.ep, c.Name(), a.Host, cmd, sid, plan, extra, execute)
}
