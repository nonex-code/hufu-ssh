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

// The changing half of the 镜像 surface for the in-app AI (issue #44 phase 2):
// pull, build, the two prunes, push, tag, save and rmi. Every command comes
// from the exported builder of internal/container/image.go — the same functions
// the 镜像 tab arms — so validation and quoting cannot drift between the window
// and the model. Plan-first: without confirm=true and dry_run=false the tool
// returns the command and the plan and changes nothing; the real run is an
// ordinary OpExec carrying RequireApproval.
func init() { RegisterToolProvider(imageWriteToolProvider) }

func imageWriteToolProvider(ep ipc.Endpoint) []extension.Callable {
	var cs []extension.Callable
	for _, a := range []string{"pull", "build", "prune", "builder_prune", "push", "tag", "save", "rm"} {
		cs = append(cs, &imageWriteCallable{ep: ep, action: a})
	}
	return cs
}

type imageWriteCallable struct {
	ep     ipc.Endpoint
	action string // pull | build | prune | builder_prune | push | tag | save | rm
}

func (c *imageWriteCallable) Name() string { return "ssh_image_" + c.action }

func imageWriteWhat(action string) string {
	switch action {
	case "pull":
		return "拉取一个镜像（pull）"
	case "build":
		return "在主机上按 Dockerfile 构建镜像（build -t）"
	case "prune":
		return "清理未使用的镜像（image prune -f；all=true 时加 -a，删除所有没被容器引用的镜像）"
	case "builder_prune":
		return "清理构建缓存（builder prune -f）"
	case "push":
		return "把镜像推送到镜像仓库（push）"
	case "tag":
		return "给镜像打一个新标签（tag <src> <dst>）"
	case "save":
		return "把镜像导出成主机上的 tar 文件（save -o，文件留在主机上）"
	case "rm":
		return "删除一个镜像（rmi；force=true 才会带 -f）"
	}
	return action
}

func (c *imageWriteCallable) Description() string {
	return imageWriteWhat(c.action) + "（会修改主机或镜像仓库的状态）。" +
		"默认 dry-run：不带 confirm 只返回将执行的命令与计划，不改动主机；" +
		"真正执行必须 confirm=true 且 dry_run=false，届时走 OpExec + RequireApproval，会先弹出人工审批并写入审计。" +
		"参数先由 internal/container 校验（镜像引用、主机路径），不合法不会生成命令。" + writeParticipationNote
}
func (c *imageWriteCallable) Meta() extension.ToolMeta {
	return extension.ToolMeta{Kind: extension.ToolKindFunction, Source: extension.HostGo,
		Effects: []admission.Effect{admission.EffectExec, admission.EffectWrite}}
}
func (c *imageWriteCallable) Schema() map[string]any {
	props := map[string]any{
		"host":    map[string]any{"type": "string", "description": "主机别名"},
		"backend": backendProp(),
		"confirm": confirmProp(),
		"dry_run": dryRunProp(),
	}
	switch c.action {
	case "pull":
		props["ref"] = map[string]any{"type": "string", "description": "镜像引用，例如 nginx:1.25 或 registry.local/app:tag"}
	case "build":
		props["tag"] = map[string]any{"type": "string", "description": "新镜像的标签（-t），例如 app:dev"}
		props["dockerfile"] = map[string]any{"type": "string", "description": "主机上的 Dockerfile 路径（可选；留空用构建目录里的默认文件）"}
		props["context"] = map[string]any{"type": "string", "description": "主机上的构建上下文目录（必填）"}
	case "prune":
		props["all"] = map[string]any{"type": "boolean", "description": "true 时加 -a：删除所有未被容器引用的镜像，默认 false 只删悬空镜像"}
	case "push":
		props["ref"] = map[string]any{"type": "string", "description": "要推送的镜像引用，例如 registry.local/app:1.0"}
	case "tag":
		props["source"] = map[string]any{"type": "string", "description": "原镜像引用"}
		props["target"] = map[string]any{"type": "string", "description": "新标签（必须与原引用不同）"}
	case "save":
		props["ref"] = map[string]any{"type": "string", "description": "要导出的镜像引用"}
		props["path"] = map[string]any{"type": "string", "description": "主机上的目标 tar 路径（不能以 - 开头）"}
	case "rm":
		props["ref"] = map[string]any{"type": "string", "description": "要删除的镜像引用"}
		props["force"] = map[string]any{"type": "boolean", "description": "是否强制删除（rmi -f），默认 false"}
	}
	return map[string]any{"type": "object", "properties": props, "required": []any{"host"}}
}

func (c *imageWriteCallable) Run(ctx context.Context, env extension.Run, argsJSON string) (string, error) {
	var a struct {
		Host       string `json:"host"`
		Backend    string `json:"backend"`
		Ref        string `json:"ref"`
		Tag        string `json:"tag"`
		Dockerfile string `json:"dockerfile"`
		Context    string `json:"context"`
		Source     string `json:"source"`
		Target     string `json:"target"`
		Path       string `json:"path"`
		All        bool   `json:"all"`
		Force      bool   `json:"force"`
		Confirm    bool   `json:"confirm"`
		DryRun     *bool  `json:"dry_run"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &a); err != nil {
		return "", fmt.Errorf("%s: %w", c.Name(), err)
	}
	if strings.TrimSpace(a.Host) == "" {
		return "", fmt.Errorf("%s: host is required", c.Name())
	}
	// The participation gate comes first: a denied tool sends nothing at all,
	// not even the backend probe.
	execute, err := aiWriteExecute(c.Name(), a.Confirm, a.DryRun)
	if err != nil {
		return "", err
	}
	sid := runSessionID(env)
	b, _, err := pickContainerBackend(ctx, c.ep, c.Name(), a.Host, a.Backend, sid)
	if err != nil {
		if errors.Is(err, errNoContainerBackend) {
			return "", fmt.Errorf("%s: no docker or podman on %s", c.Name(), a.Host)
		}
		return "", err
	}
	var (
		cmd  string
		plan []string
	)
	switch c.action {
	case "pull":
		cmd, err = container.PullImageCommand(b, a.Ref)
		plan = []string{"拉取镜像到主机：" + strings.TrimSpace(a.Ref), "镜像仓库可访问、标签存在才会成功"}
	case "build":
		cmd, err = container.BuildImageCommand(b, a.Tag, a.Dockerfile, a.Context)
		plan = []string{"在主机上构建镜像 " + strings.TrimSpace(a.Tag), "构建上下文：" + strings.TrimSpace(a.Context)}
	case "prune":
		cmd, err = container.ImagePruneCommand(b, a.All)
		plan = []string{"清理未使用的镜像（image prune -f），删除后不可恢复"}
		if a.All {
			plan = append(plan, "all=true：-a 会把所有没被容器引用的镜像都删掉")
		}
	case "builder_prune":
		cmd, err = container.BuilderPruneCommand(b)
		plan = []string{"清理构建缓存（builder prune -f）"}
	case "push":
		cmd, err = container.PushImageCommand(b, a.Ref)
		plan = []string{"推送镜像到仓库：" + strings.TrimSpace(a.Ref), "需要远端仓库可写且已登录"}
	case "tag":
		cmd, err = container.TagImageCommand(b, a.Source, a.Target)
		plan = []string{"给镜像打新标签：" + strings.TrimSpace(a.Source) + " → " + strings.TrimSpace(a.Target)}
	case "save":
		cmd, err = container.SaveImageCommand(b, a.Ref, a.Path)
		plan = []string{"把镜像导出到主机文件：" + strings.TrimSpace(a.Path), "文件会留在主机上，注意磁盘空间"}
	case "rm":
		cmd, err = container.RemoveImageCommand(b, a.Ref, a.Force)
		plan = []string{"删除镜像：" + strings.TrimSpace(a.Ref), "删除后不可恢复"}
		if a.Force {
			plan = append(plan, "force=true：带 -f，正在被容器使用的镜像也会被删")
		}
	}
	if err != nil {
		return "", fmt.Errorf("%s: %w", c.Name(), err)
	}
	extra := map[string]any{"backend": string(b), "action": c.action}
	return writeFinish(ctx, c.ep, c.Name(), a.Host, cmd, sid, plan, extra, execute)
}
