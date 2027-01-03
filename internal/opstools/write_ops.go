package opstools

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/nonex-code/hufu-ssh/internal/container"
	"github.com/nonex-code/hufu-ssh/internal/cronjobs"
	"github.com/nonex-code/hufu-ssh/internal/firewall"
	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/systemd"
)

// ── ssh_firewall_write ─────────────────────────────────────────────────────

// firewallWrite opens or closes one port on firewalld or ufw. The plan is
// built by firewall.BuildPlan — the very function the window's confirmation
// strip uses — so the two front ends can never disagree about the command;
// nftables and iptables writes are refused by that same builder.
func firewallWrite(ctx context.Context, d Deps, name string, data []byte) Result {
	var a struct {
		Host      string `json:"host"`
		Backend   string `json:"backend"`
		Action    string `json:"action"`
		Port      string `json:"port"`
		Proto     string `json:"proto"`
		Permanent bool   `json:"permanent"`
		Confirm   bool   `json:"confirm"`
		DryRun    *bool  `json:"dry_run"`
	}
	if r, ok := decodeWriteArgs(name, data, &a); !ok {
		return r
	}
	if strings.TrimSpace(a.Host) == "" {
		return Usage("host is required")
	}
	protoName := strings.TrimSpace(a.Proto)
	if protoName == "" {
		protoName = firewall.DefaultProto
	}
	// The whole call — probe included — is refused under deny/before a real
	// run under ask. The plan itself is free of side effects, but the gate is
	// checked here so nothing at all is sent when the AI is told to stay out.
	execute, refusal, ok := writeExecute(d, name, a.Confirm, a.DryRun)
	if !ok {
		return refusal
	}
	backend := strings.ToLower(strings.TrimSpace(a.Backend))
	if backend == "auto" {
		backend = ""
	}
	if backend != "" && !firewallBackend(backend) {
		return Usage(fmt.Sprintf("unknown backend %q (one of: %s)", a.Backend, strings.Join(firewall.Backends, ", ")))
	}
	var probe *firewall.Probe
	if backend == "" {
		run, rerr := runSSHCommandMeta(ctx, d, name, a.Host, firewall.ProbeCommand, false)
		if rerr != nil {
			return errorResult(proto.ErrRemote, rerr.Error())
		}
		p := firewall.ParseProbe(run.Out)
		probe = &p
		backend = p.Effective
		if backend == "" {
			return errorResult(proto.ErrUnsupported, "没有发现处于生效状态的防火墙后端（firewalld/ufw/nftables/iptables）；可用 backend 指定一个再试")
		}
	}
	plan, err := firewall.BuildPlan(backend, firewall.Action(a.Action), a.Port, protoName, a.Permanent)
	if err != nil {
		return Usage(err.Error())
	}
	script := plan.Script()
	planLines := append([]string{}, plan.Commands...)
	planLines = append(planLines, fmt.Sprintf("后端 %s：%s 端口 %s/%s%s", plan.Backend, plan.Action, plan.Target.Port, plan.Target.Proto,
		map[bool]string{true: "（永久，随后 reload）", false: ""}[plan.Permanent]))
	extra := map[string]any{
		"backend":   plan.Backend,
		"action":    string(plan.Action),
		"port":      plan.Target.Port,
		"proto":     plan.Target.Proto,
		"permanent": plan.Permanent,
		"commands":  plan.Commands,
	}
	if probe != nil {
		extra["probed"] = true
		extra["probe"] = *probe
	}
	return writeFinish(ctx, d, name, a.Host, script, planLines, extra, execute)
}

// ── ssh_service_* ──────────────────────────────────────────────────────────

// serviceWrite starts/stops/restarts/reloads/enables/disables one systemd
// service. A critical system service (systemd.IsCritical: sshd, the network
// stack, logind, journald, the host firewall, auditd …) is refused for every
// verb before anything else, whatever the declaration or the global setting.
func serviceWrite(ctx context.Context, d Deps, name string, data []byte) Result {
	verb, _ := serviceVerbOf(name)
	var a struct {
		Host    string `json:"host"`
		Unit    string `json:"unit"`
		Now     bool   `json:"now"`
		Confirm bool   `json:"confirm"`
		DryRun  *bool  `json:"dry_run"`
	}
	if r, ok := decodeWriteArgs(name, data, &a); !ok {
		return r
	}
	if strings.TrimSpace(a.Host) == "" || strings.TrimSpace(a.Unit) == "" {
		return Usage("host and unit are required")
	}
	unit := strings.TrimSpace(a.Unit)
	// Hard-coded deny: a critical system service is refused before anything
	// else, whatever the declaration or the global setting says.
	if systemd.IsCritical(unit) {
		return errorResult(proto.ErrBlocked, fmt.Sprintf("拒绝改动关键系统服务 %q（sshd、网络栈、logind/journald、防火墙、auditd 等受保护，任何声明都无法放开）", unit))
	}
	cmd, err := systemd.WriteCommand(verb, unit, a.Now)
	if err != nil {
		return Usage(err.Error())
	}
	execute, refusal, ok := writeExecute(d, name, a.Confirm, a.DryRun)
	if !ok {
		return refusal
	}
	plan := []string{cmd, "会修改主机状态：" + string(verb) + " " + unit}
	if verb.TakesNow() && a.Now {
		plan = append(plan, "--now：同一条命令里顺带启动/停止该服务")
	}
	extra := map[string]any{"unit": unit, "verb": string(verb), "now": a.Now}
	return writeFinish(ctx, d, name, a.Host, cmd, plan, extra, execute)
}

// ── ssh_timer_* ────────────────────────────────────────────────────────────

// timerWrite starts/stops/enables/disables a systemd timer, or triggers the
// service a timer activates. A critical system service is refused here too.
func timerWrite(ctx context.Context, d Deps, name string, data []byte) Result {
	var a struct {
		Host    string `json:"host"`
		Unit    string `json:"unit"`
		Confirm bool   `json:"confirm"`
		DryRun  *bool  `json:"dry_run"`
	}
	if r, ok := decodeWriteArgs(name, data, &a); !ok {
		return r
	}
	if strings.TrimSpace(a.Host) == "" || strings.TrimSpace(a.Unit) == "" {
		return Usage("host and unit are required")
	}
	unit := strings.TrimSpace(a.Unit)
	if systemd.IsCritical(unit) {
		return errorResult(proto.ErrBlocked, fmt.Sprintf("拒绝改动关键系统服务 %q（关键服务受保护，任何声明都无法放开）", unit))
	}
	action := timerActions[name]
	cmd, err := cronjobs.TimerCommand(action, unit)
	if err != nil {
		return Usage(err.Error())
	}
	execute, refusal, ok := writeExecute(d, name, a.Confirm, a.DryRun)
	if !ok {
		return refusal
	}
	plan := []string{cmd, timerWriteWhat(name)}
	extra := map[string]any{"unit": unit, "action": action}
	return writeFinish(ctx, d, name, a.Host, cmd, plan, extra, execute)
}

// ── ssh_crontab_write ──────────────────────────────────────────────────────

// crontabWrite replaces the whole crontab of the remote user: the text is
// base64-encoded by cronjobs.WriteCommand and piped into `crontab -`, so it
// never goes through the remote shell's parser.
func crontabWrite(ctx context.Context, d Deps, name string, data []byte) Result {
	var a struct {
		Host    string  `json:"host"`
		Content *string `json:"content"`
		Confirm bool    `json:"confirm"`
		DryRun  *bool   `json:"dry_run"`
	}
	if r, ok := decodeWriteArgs(name, data, &a); !ok {
		return r
	}
	if strings.TrimSpace(a.Host) == "" {
		return Usage("host is required")
	}
	if a.Content == nil {
		return Usage("content is required（整份写回：传完整的新 crontab 文本）")
	}
	text := *a.Content
	if strings.IndexByte(text, 0) >= 0 {
		return Usage("crontab 不能包含 NUL 字符")
	}
	if len(text) > CrontabWriteMaxBytes {
		return Usage(fmt.Sprintf("crontab 共 %d 字节，超过上限 %d 字节", len(text), CrontabWriteMaxBytes))
	}
	execute, refusal, ok := writeExecute(d, name, a.Confirm, a.DryRun)
	if !ok {
		return refusal
	}
	tab := cronjobs.ParseCrontab(text)
	empty := strings.TrimSpace(text) == ""
	cmd := cronjobs.WriteCommand(text)
	plan := []string{"整份写回当前用户的 crontab（crontab - 替换全文）"}
	if empty {
		plan = append(plan, "将清空 crontab（内容为空）")
	} else {
		plan = append(plan, fmt.Sprintf("将写入 %d 行，其中 %d 条定时任务；全文见 content 字段", len(tab.Lines), len(tab.Entries)))
	}
	extra := map[string]any{
		"content": text,
		"summary": map[string]any{
			"bytes":   len(text),
			"lines":   len(tab.Lines),
			"entries": len(tab.Entries),
			"empty":   empty,
		},
	}
	return writeFinish(ctx, d, name, a.Host, cmd, plan, extra, execute)
}

// ── ssh_container_create | import | upgrade | edit | commit | export ────────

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

// containerOpsWrite runs one of the six changing container actions. Every
// command comes from an exported builder of internal/container, so a field the
// window refuses is refused here in the same words.
func containerOpsWrite(ctx context.Context, d Deps, name, action string, data []byte) Result {
	var a containerOpsArgs
	if r, ok := decodeWriteArgs(name, data, &a); !ok {
		return r
	}
	if strings.TrimSpace(a.Host) == "" {
		return Usage("host is required")
	}
	// The participation gate first: a denied tool sends nothing, not even the
	// backend probe or a read-only guard.
	execute, refusal, ok := writeExecute(d, name, a.Confirm, a.DryRun)
	if !ok {
		return refusal
	}
	b, _, err := pickContainerBackend(ctx, d, name, a.Host, a.Backend)
	if err != nil {
		if errors.Is(err, errNoContainerBackend) {
			return errorResult(proto.ErrUnsupported, "no docker or podman on "+a.Host)
		}
		return errorResult(proto.ErrRemote, err.Error())
	}
	cname := strings.TrimSpace(a.Name)
	extra := map[string]any{"backend": string(b), "action": action}
	var (
		cmd  string
		plan []string
	)
	switch action {
	case "create":
		args, serr := container.SplitCommandArgs(a.Command)
		if serr != nil {
			return Usage(serr.Error())
		}
		spec := container.RunSpec{
			Image: a.Image, Name: cname, Hostname: a.Hostname, Domainname: a.Domainname,
			Ports: a.Ports, Env: a.Env, Volumes: a.Volumes, Labels: a.Labels,
			Restart: a.Restart, Entrypoint: a.Entrypoint, User: a.User, Workdir: a.Workdir,
			StopSignal: a.StopSignal, StopTimeout: a.StopTimeout, Command: args,
		}
		cmd, err = container.RunCommand(b, spec)
		if err != nil {
			return Usage(err.Error())
		}
		// Read-only guard: is a container of that name already there?
		listCmd, lerr := container.ListCommand(b, true)
		if lerr != nil {
			return Usage(lerr.Error())
		}
		guard, gerr := runContainerCommand(ctx, d, name, a.Host, listCmd,
			containerRunOpts{MaxBytes: containerOutputMaxBytes})
		if gerr != nil {
			return errorResult(proto.ErrRemote, gerr.Error())
		}
		list, perr := container.ParseList(b, guard.Out)
		if perr != nil {
			return errorResult(proto.ErrInternal, perr.Error())
		}
		found := false
		if cname != "" {
			_, found = container.Find(list, cname)
		}
		plan = []string{cmd, "新建并后台启动容器：" + strings.TrimSpace(a.Image)}
		if found {
			plan = append(plan, "注意：同名容器 "+cname+" 已存在，run --name 会因名字冲突失败，请先换名或删除旧容器")
		}
		extra["name"] = cname
		extra["found"] = found
		return writeFinish(ctx, d, name, a.Host, cmd, plan, extra, execute)

	case "import":
		cmd, err = container.ImportCommand(b, a.Path, cname)
		if err != nil {
			return Usage(err.Error())
		}
		plan = []string{cmd, "把主机上的 tar 导入成镜像：" + strings.TrimSpace(a.Path)}
		extra["path"] = a.Path
		extra["name"] = cname

	case "upgrade":
		// Read-only guard that is also the plan: inspect the container, then
		// rebuild the run spec. Anything the rebuild cannot reproduce exactly
		// is a refusal, never a silent drop.
		inspectCmd, ierr := container.InspectCommand(b, cname)
		if ierr != nil {
			return Usage(ierr.Error())
		}
		insRun, gerr := runContainerCommand(ctx, d, name, a.Host, inspectCmd,
			containerRunOpts{MaxBytes: containerOutputMaxBytes})
		if gerr != nil {
			return errorResult(proto.ErrRemote, gerr.Error())
		}
		ins, perr := container.ParseInspect(insRun.Out)
		if perr != nil {
			return errorResult(proto.ErrInternal, perr.Error())
		}
		if _, rerr := container.RebuildSpec(ins); rerr != nil {
			return Usage(rerr.Error())
		}
		cmd, err = container.UpgradeCommand(b, ins)
		if err != nil {
			return Usage(err.Error())
		}
		plan = container.RebuildPlan(ins)
		extra["name"] = cname
		extra["inspect_command"] = inspectCmd

	case "edit":
		var cmds []string
		if strings.TrimSpace(a.Restart) != "" || strings.TrimSpace(a.CPUs) != "" || strings.TrimSpace(a.Memory) != "" {
			upd, uerr := container.UpdateCommand(b, cname, container.UpdateSpec{Restart: a.Restart, CPUs: a.CPUs, Memory: a.Memory})
			if uerr != nil {
				return Usage(uerr.Error())
			}
			cmds = append(cmds, upd)
			plan = append(plan, upd, "修改运行中容器的重启策略 / CPU / 内存（update）")
		}
		if strings.TrimSpace(a.NewName) != "" {
			ren, rerr := container.RenameCommand(b, cname, a.NewName)
			if rerr != nil {
				return Usage(rerr.Error())
			}
			cmds = append(cmds, ren)
			plan = append(plan, ren, "重命名容器："+cname+" → "+strings.TrimSpace(a.NewName))
		}
		if len(cmds) == 0 {
			return Usage("至少要改一项：restart / cpus / memory / new_name")
		}
		cmd = strings.Join(cmds, " && ")
		extra["name"] = cname

	case "commit":
		cmd, err = container.CommitCommand(b, cname, a.Tag)
		if err != nil {
			return Usage(err.Error())
		}
		plan = []string{cmd, "把容器当前的文件系统提交成镜像：" + strings.TrimSpace(a.Tag)}
		extra["name"] = cname
		extra["tag"] = a.Tag

	case "export":
		cmd, err = container.ExportCommand(b, cname, a.Path)
		if err != nil {
			return Usage(err.Error())
		}
		plan = []string{cmd, "把容器文件系统导出到主机文件：" + strings.TrimSpace(a.Path)}
		extra["name"] = cname
		extra["path"] = a.Path
	}
	if err != nil {
		return Usage(err.Error())
	}
	return writeFinish(ctx, d, name, a.Host, cmd, plan, extra, execute)
}

// ── ssh_image_* ────────────────────────────────────────────────────────────

// imageWrite runs one of the eight changing image actions. Every command comes
// from the exported builder of internal/container/image.go — the same
// functions the 镜像 tab arms.
func imageWrite(ctx context.Context, d Deps, name, action string, data []byte) Result {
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
	if r, ok := decodeWriteArgs(name, data, &a); !ok {
		return r
	}
	if strings.TrimSpace(a.Host) == "" {
		return Usage("host is required")
	}
	// The participation gate comes first: a denied tool sends nothing at all,
	// not even the backend probe.
	execute, refusal, ok := writeExecute(d, name, a.Confirm, a.DryRun)
	if !ok {
		return refusal
	}
	b, _, err := pickContainerBackend(ctx, d, name, a.Host, a.Backend)
	if err != nil {
		if errors.Is(err, errNoContainerBackend) {
			return errorResult(proto.ErrUnsupported, "no docker or podman on "+a.Host)
		}
		return errorResult(proto.ErrRemote, err.Error())
	}
	var (
		cmd  string
		plan []string
	)
	switch action {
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
		return Usage(err.Error())
	}
	extra := map[string]any{"backend": string(b), "action": action}
	return writeFinish(ctx, d, name, a.Host, cmd, plan, extra, execute)
}

// ── ssh_container_network_* | volume_* | config_* ──────────────────────────

// resourceWrite runs one of the seven changing resource actions. There is no
// network prune and no config prune: internal/container exports no builder for
// them, and this file does not write commands of its own.
func resourceWrite(ctx context.Context, d Deps, name, object, action string, data []byte) Result {
	var a struct {
		Host    string `json:"host"`
		Backend string `json:"backend"`
		Name    string `json:"name"`
		Driver  string `json:"driver"`
		Subnet  string `json:"subnet"`
		Path    string `json:"path"`
		Confirm bool   `json:"confirm"`
		DryRun  *bool  `json:"dry_run"`
	}
	if r, ok := decodeWriteArgs(name, data, &a); !ok {
		return r
	}
	if strings.TrimSpace(a.Host) == "" {
		return Usage("host is required")
	}
	if action != "prune" && strings.TrimSpace(a.Name) == "" {
		return Usage("name is required")
	}
	if object == "config" && action == "create" && strings.TrimSpace(a.Path) == "" {
		return Usage("path is required")
	}
	execute, refusal, ok := writeExecute(d, name, a.Confirm, a.DryRun)
	if !ok {
		return refusal
	}
	b, _, err := pickContainerBackend(ctx, d, name, a.Host, a.Backend)
	if err != nil {
		if errors.Is(err, errNoContainerBackend) {
			return errorResult(proto.ErrUnsupported, "no docker or podman on "+a.Host)
		}
		return errorResult(proto.ErrRemote, err.Error())
	}
	var cmd string
	switch {
	case object == "network" && action == "create":
		cmd, err = container.NetworkCreateCommand(b, a.Name, a.Driver, a.Subnet)
	case object == "network" && action == "rm":
		cmd, err = container.NetworkRemoveCommand(b, a.Name)
	case object == "volume" && action == "create":
		cmd, err = container.VolumeCreateCommand(b, a.Name, a.Driver)
	case object == "volume" && action == "rm":
		cmd, err = container.VolumeRemoveCommand(b, a.Name)
	case object == "volume" && action == "prune":
		cmd, err = container.VolumePruneCommand(b)
	case object == "config" && action == "create":
		cmd, err = container.ConfigCreateCommand(b, a.Name, a.Path)
	case object == "config" && action == "rm":
		cmd, err = container.ConfigRemoveCommand(b, a.Name)
	default:
		err = fmt.Errorf("unsupported %s %s", object, action)
	}
	if err != nil {
		return Usage(err.Error())
	}
	plan := []string{cmd, resourceWriteWhat(object, action)}
	if object == "volume" && action == "prune" {
		plan = append(plan, "prune -f 会直接删掉所有未被使用的卷，不可恢复")
	}
	extra := map[string]any{"backend": string(b), "object": object, "action": action}
	if action != "prune" {
		extra["name"] = strings.TrimSpace(a.Name)
	}
	return writeFinish(ctx, d, name, a.Host, cmd, plan, extra, execute)
}

// ── ssh_compose_create ─────────────────────────────────────────────────────

// composeCreate writes a compose file into a project directory on the host
// and, unless start=false, brings the project up in the same shell line.
func composeCreate(ctx context.Context, d Deps, name string, data []byte) Result {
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
	if r, ok := decodeWriteArgs(name, data, &a); !ok {
		return r
	}
	if strings.TrimSpace(a.Host) == "" {
		return Usage("host is required")
	}
	if strings.TrimSpace(a.Project) == "" || strings.TrimSpace(a.Dir) == "" || strings.TrimSpace(a.Content) == "" {
		return Usage("project, dir and content are required")
	}
	execute, refusal, ok := writeExecute(d, name, a.Confirm, a.DryRun)
	if !ok {
		return refusal
	}
	b, _, err := pickContainerBackend(ctx, d, name, a.Host, a.Backend)
	if err != nil {
		if errors.Is(err, errNoContainerBackend) {
			return errorResult(proto.ErrUnsupported, "no docker or podman on "+a.Host)
		}
		return errorResult(proto.ErrRemote, err.Error())
	}
	start := a.Start == nil || *a.Start
	cmd, err := container.ComposeCreateCommand(b, a.Project, a.Dir, a.Content, start)
	if err != nil {
		return Usage(err.Error())
	}
	path, perr := container.ComposeFilePath(a.Dir)
	if perr != nil {
		return Usage(perr.Error())
	}
	// Read-only guard: is a project of that name already listed?
	guardCmd, gerr := container.ComposeLSCommand(b)
	if gerr != nil {
		return Usage(gerr.Error())
	}
	guard, gerr := runContainerCommand(ctx, d, name, a.Host, guardCmd,
		containerRunOpts{MaxBytes: containerOutputMaxBytes})
	if gerr != nil {
		return errorResult(proto.ErrRemote, gerr.Error())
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
	return writeFinish(ctx, d, name, a.Host, cmd, plan, extra, execute)
}
