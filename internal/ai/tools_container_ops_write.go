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

// The remaining changing 容器 actions for the in-app AI (issue #44 phase 2):
// create (run), import, upgrade (inspect + rebuild), edit (update + rename),
// commit and export. The four simple verbs (start/stop/restart/rm) already
// live in tools_container_write.go; these six reuse every exported builder of
// internal/container/container_ops.go, so a field the window refuses is refused
// here in the same words. Plan-first: without confirm=true and dry_run=false
// the tool returns the plan (plus its read-only guard where one applies) and
// changes nothing; the real run is an ordinary OpExec carrying RequireApproval.
func init() { RegisterToolProvider(containerOpsWriteToolProvider) }

func containerOpsWriteToolProvider(ep ipc.Endpoint) []extension.Callable {
	var cs []extension.Callable
	for _, a := range []string{"create", "import", "upgrade", "edit", "commit", "export"} {
		cs = append(cs, &containerOpsWriteCallable{ep: ep, action: a})
	}
	return cs
}

type containerOpsWriteCallable struct {
	ep     ipc.Endpoint
	action string // create | import | upgrade | edit | commit | export
}

func (c *containerOpsWriteCallable) Name() string { return "ssh_container_" + c.action }

func containerOpsWhat(action string) string {
	switch action {
	case "create":
		return "按镜像新建并后台启动一个容器（run -d）"
	case "import":
		return "把主机上的 tar 导入成镜像（import）"
	case "upgrade":
		return "升级重建一个容器：先 inspect 读回配置，再 pull 镜像、stop + rm 旧容器、run 新容器"
	case "edit":
		return "修改容器的重启策略 / CPU / 内存（update），并可同时改名（rename）"
	case "commit":
		return "把容器当前的文件系统提交成新镜像（commit <容器> <repo:tag>）"
	case "export":
		return "把容器的文件系统导出成主机上的 tar 文件（export -o）"
	}
	return action
}

func (c *containerOpsWriteCallable) Description() string {
	return containerOpsWhat(c.action) + "（会修改主机状态）。" +
		"默认 dry-run：不带 confirm 只返回将执行的命令与计划（能只读检查的地方会先做一次只读守卫，如 create 查同名容器、upgrade 先 inspect），不改动主机；" +
		"真正执行必须 confirm=true 且 dry_run=false，届时走 OpExec + RequireApproval，会先弹出人工审批并写入审计。" +
		"所有参数先由 internal/container 校验；upgrade 遇到 inspect 还原不了的东西（特权、设备、compose 管理的容器等）会直接拒绝，不猜。" + writeParticipationNote
}
func (c *containerOpsWriteCallable) Meta() extension.ToolMeta {
	return extension.ToolMeta{Kind: extension.ToolKindFunction, Source: extension.HostGo,
		Effects: []admission.Effect{admission.EffectExec, admission.EffectWrite}}
}
func (c *containerOpsWriteCallable) Schema() map[string]any {
	props := map[string]any{
		"host":    map[string]any{"type": "string", "description": "主机别名"},
		"backend": backendProp(),
		"confirm": confirmProp(),
		"dry_run": dryRunProp(),
	}
	required := []any{"host"}
	switch c.action {
	case "create":
		props["image"] = map[string]any{"type": "string", "description": "镜像引用，例如 nginx:1.25"}
		props["name"] = map[string]any{"type": "string", "description": "容器名（可选）"}
		props["hostname"] = map[string]any{"type": "string", "description": "容器主机名（可选）"}
		props["domainname"] = map[string]any{"type": "string", "description": "容器域名（可选）"}
		props["ports"] = map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "端口映射列表，每项如 8080:80 或 127.0.0.1:8080:80/tcp"}
		props["env"] = map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "环境变量列表，每项 NAME=VALUE"}
		props["volumes"] = map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "挂载列表，每项 源:目标[:ro]"}
		props["labels"] = map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "标签列表，每项 KEY=VALUE"}
		props["restart"] = map[string]any{"type": "string", "description": "重启策略，例如 always / unless-stopped / on-failure:3（可选）"}
		props["entrypoint"] = map[string]any{"type": "string", "description": "入口点（可选）"}
		props["user"] = map[string]any{"type": "string", "description": "运行用户（可选）"}
		props["workdir"] = map[string]any{"type": "string", "description": "容器内工作目录（可选）"}
		props["stop_signal"] = map[string]any{"type": "string", "description": "停止信号，例如 SIGTERM（可选）"}
		props["stop_timeout"] = map[string]any{"type": "integer", "description": "停止超时秒数 0-3600（可选）"}
		props["command"] = map[string]any{"type": "string", "description": "容器内命令（一个字符串，按 shell 引号规则拆分；可选）"}
		required = append(required, "image")
	case "import":
		props["path"] = map[string]any{"type": "string", "description": "主机上的 tar 路径（import 读的是主机文件，本地文件请先上传）"}
		props["name"] = map[string]any{"type": "string", "description": "新镜像名（可选；留空用 tar 里的）"}
		required = append(required, "path")
	case "upgrade":
		props["name"] = map[string]any{"type": "string", "description": "要升级重建的容器名或 ID"}
		required = append(required, "name")
	case "edit":
		props["name"] = map[string]any{"type": "string", "description": "容器名或 ID"}
		props["restart"] = map[string]any{"type": "string", "description": "新的重启策略（可选）"}
		props["cpus"] = map[string]any{"type": "string", "description": "新的 CPU 限额，例如 1.5（可选）"}
		props["memory"] = map[string]any{"type": "string", "description": "新的内存限额，例如 512m（可选）"}
		props["new_name"] = map[string]any{"type": "string", "description": "新容器名（可选；只改名时单独给这一项）"}
		required = append(required, "name")
	case "commit":
		props["name"] = map[string]any{"type": "string", "description": "容器名或 ID"}
		props["tag"] = map[string]any{"type": "string", "description": "新镜像名（repo:tag）"}
		required = append(required, "name", "tag")
	case "export":
		props["name"] = map[string]any{"type": "string", "description": "容器名或 ID"}
		props["path"] = map[string]any{"type": "string", "description": "主机上的目标 tar 路径"}
		required = append(required, "name", "path")
	}
	return map[string]any{"type": "object", "properties": props, "required": required}
}

// containerOpsArgs is the union of the six tools' arguments; each action reads
// only the fields its form has, and the builders ignore the rest.
type containerOpsArgs struct {
	Host        string   `json:"host"`
	Backend     string   `json:"backend"`
	Name        string   `json:"name"`
	NewName     string   `json:"new_name"`
	Image       string   `json:"image"`
	Hostname    string   `json:"hostname"`
	Domainname  string   `json:"domainname"`
	Ports       []string `json:"ports"`
	Env         []string `json:"env"`
	Volumes     []string `json:"volumes"`
	Labels      []string `json:"labels"`
	Restart     string   `json:"restart"`
	Entrypoint  string   `json:"entrypoint"`
	User        string   `json:"user"`
	Workdir     string   `json:"workdir"`
	StopSignal  string   `json:"stop_signal"`
	StopTimeout int      `json:"stop_timeout"`
	Command     string   `json:"command"`
	Path        string   `json:"path"`
	Tag         string   `json:"tag"`
	CPUs        string   `json:"cpus"`
	Memory      string   `json:"memory"`
	Confirm     bool     `json:"confirm"`
	DryRun      *bool    `json:"dry_run"`
}

func (c *containerOpsWriteCallable) Run(ctx context.Context, env extension.Run, argsJSON string) (string, error) {
	var a containerOpsArgs
	if err := json.Unmarshal([]byte(argsJSON), &a); err != nil {
		return "", fmt.Errorf("%s: %w", c.Name(), err)
	}
	if strings.TrimSpace(a.Host) == "" {
		return "", fmt.Errorf("%s: host is required", c.Name())
	}
	// The participation gate first: a denied tool sends nothing, not even the
	// backend probe or a read-only guard.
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
	name := strings.TrimSpace(a.Name)
	extra := map[string]any{"backend": string(b), "action": c.action}
	var (
		cmd  string
		plan []string
	)
	switch c.action {
	case "create":
		args, serr := container.SplitCommandArgs(a.Command)
		if serr != nil {
			return "", fmt.Errorf("%s: %w", c.Name(), serr)
		}
		spec := container.RunSpec{
			Image: a.Image, Name: name, Hostname: a.Hostname, Domainname: a.Domainname,
			Ports: a.Ports, Env: a.Env, Volumes: a.Volumes, Labels: a.Labels,
			Restart: a.Restart, Entrypoint: a.Entrypoint, User: a.User, Workdir: a.Workdir,
			StopSignal: a.StopSignal, StopTimeout: a.StopTimeout, Command: args,
		}
		cmd, err = container.RunCommand(b, spec)
		if err != nil {
			return "", fmt.Errorf("%s: %w", c.Name(), err)
		}
		// Read-only guard: is a container of that name already there?
		listCmd, lerr := container.ListCommand(b, true)
		if lerr != nil {
			return "", fmt.Errorf("%s: %w", c.Name(), lerr)
		}
		guard, gerr := runContainerCommand(ctx, c.ep, c.Name(), a.Host, listCmd, sid,
			containerRunOpts{MaxBytes: containerOutputMaxBytes})
		if gerr != nil {
			return "", gerr
		}
		list, perr := container.ParseList(b, guard.Out)
		if perr != nil {
			return "", fmt.Errorf("%s: %w", c.Name(), perr)
		}
		found := false
		if name != "" {
			_, found = container.Find(list, name)
		}
		plan = []string{cmd, "新建并后台启动容器：" + strings.TrimSpace(a.Image)}
		if found {
			plan = append(plan, "注意：同名容器 "+name+" 已存在，run --name 会因名字冲突失败，请先换名或删除旧容器")
		}
		extra["name"] = name
		extra["found"] = found
		return writeFinish(ctx, c.ep, c.Name(), a.Host, cmd, sid, plan, extra, execute)

	case "import":
		cmd, err = container.ImportCommand(b, a.Path, name)
		if err != nil {
			return "", fmt.Errorf("%s: %w", c.Name(), err)
		}
		plan = []string{cmd, "把主机上的 tar 导入成镜像：" + strings.TrimSpace(a.Path)}
		extra["path"] = a.Path
		extra["name"] = name

	case "upgrade":
		// Read-only guard that is also the plan: inspect the container, then
		// rebuild the run spec. Anything the rebuild cannot reproduce exactly
		// is a refusal, never a silent drop.
		inspectCmd, ierr := container.InspectCommand(b, name)
		if ierr != nil {
			return "", fmt.Errorf("%s: %w", c.Name(), ierr)
		}
		insRun, gerr := runContainerCommand(ctx, c.ep, c.Name(), a.Host, inspectCmd, sid,
			containerRunOpts{MaxBytes: containerOutputMaxBytes})
		if gerr != nil {
			return "", gerr
		}
		ins, perr := container.ParseInspect(insRun.Out)
		if perr != nil {
			return "", fmt.Errorf("%s: %w", c.Name(), perr)
		}
		if _, rerr := container.RebuildSpec(ins); rerr != nil {
			return "", fmt.Errorf("%s: %w", c.Name(), rerr)
		}
		cmd, err = container.UpgradeCommand(b, ins)
		if err != nil {
			return "", fmt.Errorf("%s: %w", c.Name(), err)
		}
		plan = container.RebuildPlan(ins)
		extra["name"] = name
		extra["inspect_command"] = inspectCmd

	case "edit":
		var cmds []string
		if strings.TrimSpace(a.Restart) != "" || strings.TrimSpace(a.CPUs) != "" || strings.TrimSpace(a.Memory) != "" {
			upd, uerr := container.UpdateCommand(b, name, container.UpdateSpec{Restart: a.Restart, CPUs: a.CPUs, Memory: a.Memory})
			if uerr != nil {
				return "", fmt.Errorf("%s: %w", c.Name(), uerr)
			}
			cmds = append(cmds, upd)
			plan = append(plan, upd, "修改运行中容器的重启策略 / CPU / 内存（update）")
		}
		if strings.TrimSpace(a.NewName) != "" {
			ren, rerr := container.RenameCommand(b, name, a.NewName)
			if rerr != nil {
				return "", fmt.Errorf("%s: %w", c.Name(), rerr)
			}
			cmds = append(cmds, ren)
			plan = append(plan, ren, "重命名容器："+name+" → "+strings.TrimSpace(a.NewName))
		}
		if len(cmds) == 0 {
			return "", fmt.Errorf("%s: 至少要改一项：restart / cpus / memory / new_name", c.Name())
		}
		cmd = strings.Join(cmds, " && ")
		extra["name"] = name

	case "commit":
		cmd, err = container.CommitCommand(b, name, a.Tag)
		if err != nil {
			return "", fmt.Errorf("%s: %w", c.Name(), err)
		}
		plan = []string{cmd, "把容器当前的文件系统提交成镜像：" + strings.TrimSpace(a.Tag)}
		extra["name"] = name
		extra["tag"] = a.Tag

	case "export":
		cmd, err = container.ExportCommand(b, name, a.Path)
		if err != nil {
			return "", fmt.Errorf("%s: %w", c.Name(), err)
		}
		plan = []string{cmd, "把容器文件系统导出到主机文件：" + strings.TrimSpace(a.Path)}
		extra["name"] = name
		extra["path"] = a.Path
	}
	if err != nil {
		return "", fmt.Errorf("%s: %w", c.Name(), err)
	}
	return writeFinish(ctx, c.ep, c.Name(), a.Host, cmd, sid, plan, extra, execute)
}
