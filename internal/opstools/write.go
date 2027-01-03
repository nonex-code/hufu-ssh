package opstools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/nonex-code/hufu-ssh/internal/container"
	"github.com/nonex-code/hufu-ssh/internal/firewall"
	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/systemd"
)

// The changing operations of the 服务 / 定时任务 / 防火墙 / 容器 / 镜像 / 资源 /
// compose surfaces. They used to exist only as in-app AI callables; they now
// live here so the MCP catalog (hufu_op) and the AI copilot run the *same*
// implementation — one set of commands, one gate, one plan shape, one wording.
//
// Every one of them is plan-first: without confirm=true and dry_run=false it
// returns the plan (plus the read-only guard, where one applies) and changes
// nothing; the real run is an ordinary proto.OpExec carrying RequireApproval,
// so the daemon's policy, approval gate and audit trail remain the single
// path. The AI participation gate (DecideWrite with AIParticipation) applies
// to every call from either face: deny refuses everything, ask allows only the
// dry run, allow permits the real run (still with RequireApproval).
//
// Commands come from the exported builders of internal/systemd,
// internal/cronjobs, internal/firewall and internal/container — the same
// functions the window's confirmation strip uses — so validation and quoting
// cannot drift between the GUI, the AI and MCP.

// CrontabWriteMaxBytes bounds the whole crontab ssh_crontab_write writes back.
const CrontabWriteMaxBytes = 256 << 10

// writePlanNote is the sentence every plan answer ends with.
const writePlanNote = "未执行：真正执行需要 confirm=true 且 dry_run=false，届时会先弹出人工审批。"

// writeParticipationNote is appended to every changing operation's description.
const writeParticipationNote = "受 AI 参与程度限制（场景的 ai 声明 / ai.policy.participation；默认 ask 下只允许 dry-run，真跑会被拒绝，需由人在界面执行）。"

// containerOutputMaxBytes caps one container command's output.
const containerOutputMaxBytes = 1 << 20

// ── transport helpers (the shared side of the two faces) ────────────────────

// sshRun is what one remote command came back with. The tools hand the model
// text, but they must also say when that text is not everything and how long
// the round trip took.
type sshRun struct {
	Out        string
	ExitCode   int
	Truncated  bool
	DurationMs int64
}

// containerRun is what one container command came back with, including the
// approval label the daemon attached (empty when no approval was asked).
type containerRun struct {
	sshRun
	Approval string
}

// containerRunOpts are the per-call knobs of one container command.
type containerRunOpts struct {
	Tail            bool
	MaxBytes        int64
	RequireApproval bool
	// AllowNonZero returns a non-zero exit as a result instead of an error: a
	// read-only guard asking "does this object exist" treats exit 1 as the
	// answer "no", not as a failure.
	AllowNonZero bool
}

// errNoContainerBackend means the probe found no docker and no podman, which
// is a normal answer (the host simply does not run containers), not a failure.
var errNoContainerBackend = errors.New("no container backend on this host")

func firstWord(s string) string {
	if i := strings.IndexByte(s, ' '); i > 0 {
		return s[:i]
	}
	return s
}

// runSSHCommandMeta sends one built command as an ordinary OpExec tagged with
// the caller's Source, Tool and SessionID. requireApproval forces a human
// confirmation on the daemon side. Errors carry no tool prefix: the front end
// adds it (the AI through aiOpsReply, MCP through the Result message).
func runSSHCommandMeta(ctx context.Context, d Deps, tool, host, command string, requireApproval bool) (sshRun, error) {
	if err := ensure(ctx, d); err != nil {
		return sshRun{}, err
	}
	resp := d.Call(ctx, proto.Request{
		Op:              proto.OpExec,
		Source:          d.Source,
		Tool:            tool,
		SessionID:       d.SessionID,
		Host:            host,
		Command:         []string{command},
		RequireApproval: requireApproval,
	})
	run := sshRun{Out: resp.Stdout, Truncated: resp.Truncated, DurationMs: resp.DurationMs}
	if resp.ExitCode != nil {
		run.ExitCode = *resp.ExitCode
	}
	if resp.Error != nil {
		if resp.Stderr != "" {
			return run, errors.New(resp.Error.Message + ": " + strings.TrimSpace(resp.Stderr))
		}
		return run, errors.New(resp.Error.Message)
	}
	if resp.Stderr != "" {
		run.Out = strings.TrimRight(run.Out, "\n") + "\n" + resp.Stderr
	}
	return run, nil
}

// runContainerCommand sends one built command with the container tools' knobs
// (byte cap, tail, approval) and turns a non-zero exit into an error carrying
// what the command said.
func runContainerCommand(ctx context.Context, d Deps, tool, host, command string, opts containerRunOpts) (containerRun, error) {
	if err := ensure(ctx, d); err != nil {
		return containerRun{}, err
	}
	resp := d.Call(ctx, proto.Request{
		Op:              proto.OpExec,
		Source:          d.Source,
		Tool:            tool,
		SessionID:       d.SessionID,
		Host:            host,
		Command:         []string{command},
		MaxBytes:        opts.MaxBytes,
		Tail:            opts.Tail,
		RequireApproval: opts.RequireApproval,
	})
	run := containerRun{
		sshRun: sshRun{
			Out:        resp.Stdout,
			Truncated:  resp.Truncated,
			DurationMs: resp.DurationMs,
		},
		Approval: resp.Approval,
	}
	if resp.ExitCode != nil {
		run.ExitCode = *resp.ExitCode
	}
	if resp.Error != nil {
		if resp.Stderr != "" {
			return run, errors.New(resp.Error.Message + ": " + strings.TrimSpace(resp.Stderr))
		}
		return run, errors.New(resp.Error.Message)
	}
	if resp.Stderr != "" {
		run.Out = strings.TrimRight(run.Out, "\n") + "\n" + resp.Stderr
	}
	if run.ExitCode != 0 && !opts.AllowNonZero {
		return run, fmt.Errorf("%s exited %d: %s", firstWord(command), run.ExitCode, strings.TrimSpace(run.Out))
	}
	return run, nil
}

// pickContainerBackend resolves the backend for one call: the explicit
// argument when the caller gave one, else one read-only probe (a single OpExec
// with the same audit trail as any other command) and the first available of
// docker then podman. "auto" means the same as leaving it empty.
func pickContainerBackend(ctx context.Context, d Deps, tool, host, want string) (container.Backend, container.ProbeResult, error) {
	if w := strings.TrimSpace(want); w != "" && !strings.EqualFold(w, "auto") {
		b, err := container.ParseBackend(w)
		return b, container.ProbeResult{}, err
	}
	run, err := runSSHCommandMeta(ctx, d, tool, host, container.ProbeCommand(), false)
	if err != nil {
		return "", container.ProbeResult{}, err
	}
	res := container.ParseProbe(run.Out)
	b, ok := res.Pick()
	if !ok {
		return "", res, errNoContainerBackend
	}
	return b, res, nil
}

// ── gate and result shape ──────────────────────────────────────────────────

// writeExecute combines the tool's confirm/dry_run arguments with the global
// AI participation (AIParticipation). ok is false when the call is refused; the
// Result is the refusal to hand back.
func writeExecute(d Deps, tool string, confirm bool, dryRun *bool) (execute bool, refusal Result, ok bool) {
	dry := dryRun == nil || *dryRun
	execute = confirm && !dry
	dec := DecideWrite(participationFor(d), execute, tool)
	if !dec.Allowed {
		return false, errorResult(dec.Code, dec.Message), false
	}
	return execute, Result{}, true
}

// writeRun is one real changing exec: an ordinary OpExec tagged with the
// caller's Source, carrying RequireApproval=true so a human approves it and
// the audit trail records it. Nothing here bypasses policy.
func writeRun(ctx context.Context, d Deps, tool, host, command string) (containerRun, error) {
	return runContainerCommand(ctx, d, tool, host, command,
		containerRunOpts{MaxBytes: containerOutputMaxBytes, RequireApproval: true})
}

// writeResult builds the JSON answer of a plan-first write: the plan when
// execute is false (dry_run=true, no approval asked), the real run's answer
// when it is true. extra carries the tool-specific fields; a nil value is left
// out.
func writeResult(tool, host, command string, plan []string, extra map[string]any, execute bool, run containerRun) Result {
	out := map[string]any{
		"ok":      true,
		"tool":    tool,
		"host":    host,
		"dry_run": !execute,
		"plan":    plan,
		"command": command,
	}
	for k, v := range extra {
		if v != nil {
			out[k] = v
		}
	}
	out["approval_required"] = true
	if !execute {
		out["note"] = writePlanNote
		return Result{Value: out}
	}
	out["approval"] = run.Approval
	out["exit_code"] = run.ExitCode
	out["output"] = run.Out
	out["truncated"] = run.Truncated
	out["duration_ms"] = run.DurationMs
	return Result{Value: out}
}

// writeFinish finishes a plan-first write once the caller has built the
// command: a dry run answers the plan and sends nothing, a real run sends the
// command as OpExec + RequireApproval and reports what the daemon answered.
func writeFinish(ctx context.Context, d Deps, tool, host, command string, plan []string, extra map[string]any, execute bool) Result {
	if !execute {
		return writeResult(tool, host, command, plan, extra, false, containerRun{})
	}
	run, err := writeRun(ctx, d, tool, host, command)
	if err != nil {
		return errorResult(proto.ErrRemote, err.Error())
	}
	return writeResult(tool, host, command, plan, extra, true, run)
}

// ── schema helpers ─────────────────────────────────────────────────────────

func confirmProp() map[string]any {
	return map[string]any{"type": "boolean", "description": "真正执行必须为 true；默认 false 只返回计划（不改主机）；真跑还受 AI 参与程度限制"}
}

func dryRunProp() map[string]any {
	return map[string]any{"type": "boolean", "description": "默认 true；confirm=true 且 dry_run=false 才真正执行（仍会弹出人工审批）；受 AI 参与程度限制：默认 ask 下只允许 dry-run，真跑会被拒绝"}
}

func backendProp() map[string]any {
	return map[string]any{"type": "string", "enum": []any{"docker", "podman", "auto"}, "description": "容器后端；默认 auto（docker 优先，其次 podman）"}
}

func toAnySlice(in []string) []any {
	out := make([]any, 0, len(in))
	for _, s := range in {
		out = append(out, s)
	}
	return out
}

func firewallBackend(name string) bool {
	for _, b := range firewall.Backends {
		if b == name {
			return true
		}
	}
	return false
}

// ── operation names and definitions ────────────────────────────────────────

// writeOpNames is the catalogue of changing operations this package owns, in
// the order the definitions were written; WriteNames returns a sorted copy.
var writeOpNames = []string{
	// firewall
	"ssh_firewall_write",
	// system: services, timers, crontab
	"ssh_service_start", "ssh_service_stop", "ssh_service_restart",
	"ssh_service_reload", "ssh_service_enable", "ssh_service_disable",
	"ssh_timer_start", "ssh_timer_stop", "ssh_timer_enable", "ssh_timer_disable",
	"ssh_timer_trigger",
	"ssh_crontab_write",
	// container operations
	"ssh_container_create", "ssh_container_import", "ssh_container_upgrade",
	"ssh_container_edit", "ssh_container_commit", "ssh_container_export",
	// images
	"ssh_image_pull", "ssh_image_build", "ssh_image_prune", "ssh_image_builder_prune",
	"ssh_image_push", "ssh_image_tag", "ssh_image_save", "ssh_image_rm",
	// networks / volumes / configs
	"ssh_container_network_create", "ssh_container_network_rm",
	"ssh_container_volume_create", "ssh_container_volume_rm", "ssh_container_volume_prune",
	"ssh_container_config_create", "ssh_container_config_rm",
	// compose
	"ssh_compose_create",
	// script library (local files: runbooks, policy packs, exports)
	"script_list", "script_save", "script_delete", "script_import", "script_export",
	// clusters (list/monitor/diff read-only, run changing)
	"cluster_list", "cluster_monitor", "cluster_diff", "cluster_run",
	// remaining gaps: monitor history, remote files, batch upload
	"monitor_purge", "file_mkdir", "file_rename", "batch_upload",
	// host catalogue (vault config: hosts, groups, forwards, clusters)
	"host_save", "host_delete", "group_save", "group_delete", "host_move_group",
	"forward_save", "forward_delete", "cluster_save", "cluster_delete",
	// completer preferences, window settings whitelist, AI sessions
	"completer_abbr_add", "completer_abbr_delete", "completer_prefs", "completer_clear_host",
	"settings_get", "settings_set", "ai_session_list", "ai_session_delete",
}

// writeNoExecOps are the shared operations that send no remote command at all
// (the local file operations and the read-only cluster views). They carry no
// EffectExec on the AI callable.
var writeNoExecOps = map[string]bool{
	"script_list": true, "script_save": true, "script_delete": true,
	"script_import": true, "script_export": true,
	"cluster_list": true, "cluster_monitor": true,
	"monitor_purge": true,
	"host_save":     true, "host_delete": true, "group_save": true, "group_delete": true,
	"host_move_group": true, "forward_save": true, "forward_delete": true,
	"cluster_save": true, "cluster_delete": true,
	"completer_abbr_add": true, "completer_abbr_delete": true, "completer_prefs": true,
	"completer_clear_host": true, "settings_get": true, "settings_set": true,
	"ai_session_list": true, "ai_session_delete": true,
}

// writeReadOnlyOps are the shared operations that change nothing at all: they
// skip the participation gate and carry no confirm/dry_run arguments.
var writeReadOnlyOps = map[string]bool{
	"script_list":  true,
	"cluster_list": true, "cluster_monitor": true, "cluster_diff": true,
	"settings_get": true, "ai_session_list": true,
}

// WriteChanges reports whether the named shared operation changes anything
// (and so goes through the participation gate and plan-first). Read-only
// operations (script_list, cluster_list/monitor/diff, …) do not.
func WriteChanges(name string) bool { return !writeReadOnlyOps[name] }

// WriteExec reports whether the named shared operation runs a remote command
// (EffectExec on the AI callable).
func WriteExec(name string) bool { return !writeNoExecOps[name] }

// WriteNames returns every changing operation name, sorted.
func WriteNames() []string {
	out := append([]string(nil), writeOpNames...)
	sort.Strings(out)
	return out
}

// KnownWrite reports whether name is one of the changing operations here.
func KnownWrite(name string) bool {
	for _, n := range writeOpNames {
		if n == name {
			return true
		}
	}
	return false
}

// WriteSpec returns the full description and input schema of one changing
// operation. Both faces hand these out verbatim (the AI callable's
// Description/Schema and the MCP catalog's tool definition), so there is one
// copy of each and they cannot drift.
func WriteSpec(name string) (description string, schema map[string]any, ok bool) {
	if !KnownWrite(name) {
		return "", nil, false
	}
	return writeDescription(name), writeSchema(name), true
}

// completerCaveat is the honest note every completer_* description carries:
// the window keeps its own copy of the completer preferences in memory and
// writes the whole prefs.json back when a switch in its page is flipped, so a
// change made from outside can be overwritten while that page is open.
const completerCaveat = "注意：窗口的命令补全页在内存里持有一份偏好，在页内点任何开关都会把整份 prefs.json 写回 —— 窗口此刻开着该页时，外部改动可能被它覆盖（关掉该页或重开窗口后生效）。"

// writeDescription is the one description of each changing operation.
func writeDescription(name string) string {
	switch name {
	case "ssh_firewall_write":
		return "在 firewalld 或 ufw 上开/关一个端口（会修改主机状态）：action=open 放行、close 收回；" +
			"backend 留空或 auto 时先做只读探测（firewall.ProbeCommand）再按生效后端生成命令；" +
			"permanent=true 时 firewalld 用 --permanent 并随后 --reload。命令由 firewall.BuildPlan 生成，与界面确认条完全一致。" +
			"nftables / iptables 不支持写入，会直接被拒绝（不会去改规则）。" +
			"默认 dry-run：不带 confirm 只返回命令与计划，不改动主机；真正执行必须 confirm=true 且 dry_run=false，" +
			"届时走 OpExec + RequireApproval，会先弹出人工审批并写入审计。" + writeParticipationNote
	case "ssh_crontab_write":
		return "把一个用户的整个 crontab 覆盖写回（cronjobs.WriteCommand：base64 编码经 crontab - 写入，不经远端 shell 解析）。" +
			"会修改主机状态。默认 dry-run：只返回将写入的全文、摘要（行数/条目数）和将执行的脚本，不改动主机；" +
			"真正执行必须 confirm=true 且 dry_run=false，届时走 OpExec + RequireApproval，会先弹出人工审批并写入审计。" +
			"content 是完整的新 crontab 文本（必填；空字符串表示清空 crontab）；想改一条请先用 ssh_crontab 读全文，改好再整份写回。" + writeParticipationNote
	case "ssh_compose_create":
		return "新建一个 compose 编排：把 content 写进主机上 dir 目录的 compose 文件（base64 解码方式写入，不经远端 shell 解析），" +
			"start=true（默认）时紧接着在同一命令行里 up -d。会修改主机状态。" +
			"默认 dry-run：不带 confirm 只返回计划并在远端做一次只读的 compose ls 检查（项目是否已存在），不改动主机；" +
			"真正执行必须 confirm=true 且 dry_run=false，届时走 OpExec + RequireApproval，会先弹出人工审批并写入审计。" +
			"目录必须已存在；project 只接受小写字母、数字、- 和 _。" + writeParticipationNote
	case "script_list":
		return "列出本机的脚本库：自定义与内置的流程（runbook）、策略包（pack）与策略包组合（profile），带来源层级（embedded / project / user）和是否可自定义（custom，只有 ~/.hufu-ssh 下的自定义流程与策略包能改）。只读，可选 kind=runbook|pack|profile 过滤。"
	case "script_save":
		return "新建或编辑一个自定义流程（kind=runbook）或自定义策略包（kind=pack）：document 是整份 JSON 文档（或把 JSON 文本放在 content 里），" +
			"按窗口编辑器同一套校验（runbook.Validate / checks.SavePack）校验后写入用户目录 ~/.hufu-ssh/runbooks 或 ~/.hufu-ssh/policies（覆盖同名自定义项；内置与项目级不会被改）。" +
			"会写入本机文件（不是远端主机）。默认 dry-run：不带 confirm 只返回将写入的路径与摘要，不写任何文件；" +
			"真正执行必须 confirm=true 且 dry_run=false。本机文件的写入没有 daemon 审批弹窗，人工同意就是 AI 参与程度设为 allow；写入不进入 daemon 审计（未向 daemon 发请求）。" + writeParticipationNote
	case "script_delete":
		return "删除一个自定义流程（kind=runbook）或自定义策略包（kind=pack）：只删 ~/.hufu-ssh/runbooks 或 ~/.hufu-ssh/policies 里的用户文件；" +
			"内置的、项目级（./.hufu/…）的、或目录形态的策略包一律拒绝（与窗口一致）。会删除本机文件且不可恢复。默认 dry-run：不带 confirm 只返回将删除的路径；" +
			"真正执行必须 confirm=true 且 dry_run=false。" + writeParticipationNote
	case "script_import":
		return "导入一个 JSON 文档到脚本库：带 \"steps\" 的当流程（runbook），否则当策略包（pack）——与窗口的「导入 JSON」同一判定；" +
			"校验后写入用户目录 ~/.hufu-ssh/runbooks 或 ~/.hufu-ssh/policies。会写入本机文件。默认 dry-run：只返回判定结果、路径与摘要，不写任何文件；" +
			"真正执行必须 confirm=true 且 dry_run=false。" + writeParticipationNote
	case "script_export":
		return "导出一个脚本（kind=runbook|pack|profile，缺省按 id 判断）的 JSON 文档到 ~/.hufu-ssh/exports/script-<id>-<UTC时间>.json（与窗口的「导出 JSON」同一目录）。" +
			"会写入本机文件。默认 dry-run：返回文档本身与将写入的路径，不写文件；真正执行必须 confirm=true 且 dry_run=false。" + writeParticipationNote
	case "cluster_list":
		return "列出配置好的集群（服务器管理页的集群段）：名字、解析后的成员（显式成员在前，再是选择器匹配的主机）、声明的成员、标签/分组/关键字/角色/备注。只读（读 daemon 的 OpHosts，不发任何远端命令）；可选 name 只看一个集群。"
	case "cluster_monitor":
		return "看一个集群（或显式主机列表）的监控矩阵：对每个成员做一次只读的 OpHealth 读取，返回每台主机的状态（ok/warn/alert/error）、CPU/内存/磁盘/负载与告警数——与窗口的监控矩阵同一份数据。只读（不改任何主机，不发命令）。"
	case "cluster_diff":
		return "跨主机对比一个集群（或显式主机列表）的运维事实：每台主机做一次只读的 facts 采集（OpExec of facts.CollectCommand），比较 os.id / os.version_id / os.kernel / os.arch / sshd.version 五个字段，返回每台主机的值与是否一致（same）。只读（不改任何主机）。"
	case "host_save":
		return "新增或编辑一台主机（服务器管理页的「添加服务器 / 编辑」）：alias、addr、port、user、auth 引用（auth_type=key + key 私钥路径，或 auth_type=password + password_ref=env:NAME|file:PATH）、group、tags、notes、favorite、workdir。" +
			"编辑时用 from=现有别名（alias 与 from 不同即改名），只改本次给出的字段，其余字段保持原样（旧字段不动）；from 留空 = 新增主机（需要 addr 与 user）。" +
			"会修改本机的连接目录（vault 配置里的 hosts）。默认 dry-run：不带 confirm 只返回计划，不发送任何请求；真正执行必须 confirm=true 且 dry_run=false，" +
			"届时发 proto.OpConfigEdit（daemon 的审批闸门 + 审计），由持有 vault 主密码的 agent 做一次串行的读改写并重新封存 vault（与窗口编辑器同一个 UpdateConfig）。" +
			"口令只接受 env:/file: 引用，明文口令不由工具写入。" + writeParticipationNote
	case "host_delete":
		return "从连接目录里删除一台主机（服务器管理页的「删除」）：它的认证、提权口令与隧道配置一起消失，不可恢复；正在运行的会话不会断开。" +
			"会修改本机的连接目录（vault 配置里的 hosts），走 proto.OpConfigEdit（审批 + 审计）。默认 dry-run 只返回计划；真正执行必须 confirm=true 且 dry_run=false。" + writeParticipationNote
	case "group_save":
		return "新增一个分组（不给 from）或重命名一个分组（from=现有名，name=新名字；分组顺序与组内主机的 group 字段一起改）。" +
			"会修改本机的连接目录（vault 配置里的 groups），走 proto.OpConfigEdit（审批 + 审计）。默认 dry-run 只返回计划；真正执行必须 confirm=true 且 dry_run=false。" + writeParticipationNote
	case "group_delete":
		return "删除一个分组：组内主机不会被删除，只是变成未分组（与窗口的「删除分组」一致）。" +
			"会修改本机的连接目录（vault 配置里的 groups），走 proto.OpConfigEdit（审批 + 审计）。默认 dry-run 只返回计划；真正执行必须 confirm=true 且 dry_run=false。" + writeParticipationNote
	case "host_move_group":
		return "把一台主机移到某个分组（group 给空字符串 = 移出分组；目标分组不存在时会同时加进分组顺序）。" +
			"会修改本机的连接目录（vault 配置里主机的 group），走 proto.OpConfigEdit（审批 + 审计）。默认 dry-run 只返回计划；真正执行必须 confirm=true 且 dry_run=false。" + writeParticipationNote
	case "forward_save":
		return "保存一台主机的一条隧道配置（forwards 里的 kind/listen/target；同 kind+listen 已存在则替换）。只改 vault 里的配置，**不会**现在打开隧道——端口转发由窗口打开，请求协议按设计不提供开隧道。" +
			"会修改本机的连接目录（vault 配置里主机的 forwards），走 proto.OpConfigEdit（审批 + 审计）。默认 dry-run 只返回计划；真正执行必须 confirm=true 且 dry_run=false。" + writeParticipationNote
	case "forward_delete":
		return "删除一台主机的一条隧道配置（按 kind+listen 或只按 listen 匹配）。只改 vault 里的 forwards 配置。" +
			"会修改本机的连接目录（vault 配置里主机的 forwards），走 proto.OpConfigEdit（审批 + 审计）。默认 dry-run 只返回计划；真正执行必须 confirm=true 且 dry_run=false。" + writeParticipationNote
	case "cluster_save":
		return "保存（新增或整份替换）一个集群声明：显式 members 与选择器 tags/group/keyword（选择器命中的主机自动成为成员）、可选的 roles 与 notes——与配置 clusters: 段同一份定义。" +
			"会修改本机的连接目录（vault 配置里的 clusters），走 proto.OpConfigEdit（审批 + 审计）。默认 dry-run 只返回计划；真正执行必须 confirm=true 且 dry_run=false。" + writeParticipationNote
	case "cluster_delete":
		return "删除一个集群声明（只删 clusters: 里的这一条，主机本身不受影响）。" +
			"会修改本机的连接目录（vault 配置里的 clusters），走 proto.OpConfigEdit（审批 + 审计）。默认 dry-run 只返回计划；真正执行必须 confirm=true 且 dry_run=false。" + writeParticipationNote
	case "monitor_purge":
		return "清空一台主机保存在本机的监控历史（monitor.save 存下的采样，不可恢复）：走 daemon 的 OpMonitorPurge——" +
			"与窗口的「清理监控历史」同一个 op，它会走自己的审批闸门并写入审计。会删除数据。" +
			"默认 dry-run：不带 confirm 只返回将删除的对象；真正执行必须 confirm=true 且 dry_run=false（真跑带 RequireApproval）。" + writeParticipationNote
	case "file_mkdir":
		return "在一台主机上新建目录（mkdir -p -- <path>，路径按 shell 单引号转义，空格/引号不会变成第二条命令）。会修改主机状态。" +
			"默认 dry-run：不带 confirm 只返回将执行的命令与计划，不改动主机；真正执行必须 confirm=true 且 dry_run=false，届时走 OpExec + RequireApproval，会先弹出人工审批并写入审计。" + writeParticipationNote
	case "file_rename":
		return "在一台主机上重命名（移动）一个路径（mv -- <from> <to>，两个路径都按 shell 单引号转义）。会修改主机状态。" +
			"默认 dry-run：不带 confirm 只返回将执行的命令与计划，不改动主机；真正执行必须 confirm=true 且 dry_run=false，届时走 OpExec + RequireApproval，会先弹出人工审批并写入审计。" + writeParticipationNote
	case "batch_upload":
		return "批量上传：把本机的一个文件上传到多台主机（一个集群或显式主机列表）的同一远端路径——每台主机一次普通的 OpUpload（与 ssh_transfer 的 upload 同一通道：upload_roots 限制、vault 与 ~/.ssh 永远被拒、重试与断点续传），带 RequireApproval。" +
			"会修改主机状态（在远端写入文件）。默认 dry-run：不带 confirm 只返回目标与计划，不上传任何文件；真正执行必须 confirm=true 且 dry_run=false。" + writeParticipationNote
	case "completer_abbr_add":
		return "在命令补全页的缩写表里添加一条缩写（key 在词首或空白后敲空格时展开成 value；同一个 key 已存在时替换它的 value，不产生重复行）。" +
			"会写入本机文件 ~/.hufu-ssh/complete/prefs.json 的缩写表（与补全页的「添加」同一张表）。默认 dry-run：不带 confirm 只返回计划，不写文件；" +
			"真正执行必须 confirm=true 且 dry_run=false。本机文件没有 daemon 审批弹窗、也不进 daemon 审计，人工同意就是 AI 参与程度设为 allow。" + completerCaveat + writeParticipationNote
	case "completer_abbr_delete":
		return "删除命令补全缩写表里的一条缩写（key 必须存在，否则报错）。" +
			"会写入本机文件 ~/.hufu-ssh/complete/prefs.json 的缩写表（与补全页的「删除」同一张表）。默认 dry-run 只返回计划；真正执行必须 confirm=true 且 dry_run=false。" + completerCaveat + writeParticipationNote
	case "completer_prefs":
		return "改命令补全的数据开关与保留策略：paused（暂停记录：新命令不再写入磁盘）、sanitize（落盘前脱敏 token、password= 之类的样式）、retention_days（1..3650，超过天数的记录在下次整理时删除）。" +
			"只改本次给出的项，缩写表与 pinned/hidden 列表不动。会写入本机文件 ~/.hufu-ssh/complete/prefs.json（与补全页「数据」段同一份偏好）。" +
			"默认 dry-run 只返回计划（逐项写清旧值 → 新值）；真正执行必须 confirm=true 且 dry_run=false。" + completerCaveat + writeParticipationNote
	case "completer_clear_host":
		return "清空一台主机在本机记录的补全历史（不可恢复；其它主机的记录不受影响）。dry-run 会数清将清掉多少条记录、多少字节、哪个文件（~/.hufu-ssh/complete/history/<hash>.jsonl）。" +
			"会删除本机数据。默认 dry-run 只返回计划；真正执行必须 confirm=true 且 dry_run=false。" + completerCaveat + writeParticipationNote
	case "settings_get":
		return "读窗口自己的外观与语言偏好（~/.hufu-ssh/gui.json，随 vault 路径所在目录）：主题名 theme、派生的 appearance、终端配色预设 terminal_theme 与界面语言 language（文件里没有时给默认值 system / window / system）。只读。" +
			"注意：AI 与 MCP 的设置（ai.* / mcp.*）在 vault 配置里，不经这里读、更不经任何工具改。"
	case "settings_set":
		return "改窗口的白名单偏好：theme（主题名 system|light|dark|paper|mint|navy|charcoal|forest|night）、terminal_theme（终端配色预设 window|catppuccin|tokyonight|onedark|solarized）、language（system|zh|en）；" +
			"只改本次给出的键，gui.json 里其它键（窗口位置、最近连接、更新与监控面板状态）原样保留。会写入本机文件 ~/.hufu-ssh/gui.json（随 vault 路径所在目录）。" +
			"**ai.* 与 mcp.*（AI 参与程度、审批策略、api_key、MCP 外部工具服务器）永不经这里改**，不在任何 AI 工具的能力范围里（不自我扩权）。" +
			"默认 dry-run 只返回计划（逐项写清旧值 → 新值）；真正执行必须 confirm=true 且 dry_run=false。" +
			"注意：正在运行的窗口持有一份内存里的偏好，关闭时会把整份 gui.json 写回 —— 本改动在窗口下次启动时生效，窗口此刻开着时可能被它覆盖（最稳是关掉窗口后再改）。" + writeParticipationNote
	case "ai_session_list":
		return "列出 AI 面板保存的会话（~/.hufu-ssh/ai-sessions/index.json，没有可用索引时从会话文件恢复）：id、标题、更新时间、消息数。只读。"
	case "ai_session_delete":
		return "删除一个或多个 AI 面板保存的会话（<id>.json 文件与 index.json 里的那一行；不可恢复）。会删除本机文件；dry-run 逐条列出要删的会话 id 与标题。" +
			"默认 dry-run 只返回计划；真正执行必须 confirm=true 且 dry_run=false。正在窗口里打开着的那个会话被删后，若继续在窗口里聊，窗口可能重新保存它一份。" + writeParticipationNote
	case "cluster_run":
		return "在一个集群（或显式主机列表）的多台主机上执行同一个任务：kind=command 跑一条 shell 命令（每台一次 OpExec），kind=runbook 对每台跑一个 runbook（与窗口的集群运行同一套调度：并发、fail_fast、每台超时）。会修改主机状态。" +
			"默认 dry-run：kind=command 不带 confirm 只返回目标与计划，不发任何请求；kind=runbook 的 dry-run 在每台主机上跑只读守卫（不改动主机）；" +
			"真正执行必须 confirm=true 且 dry_run=false，届时每台主机的改动请求都带 RequireApproval，逐一弹出人工审批并写入审计；runbook 还受它自己的 ai 声明约束。" + writeParticipationNote
	}
	if verb, ok := serviceVerbOf(name); ok {
		base := serviceWriteWhat(verb) + "（会修改主机状态，属于写操作）。"
		if verb.TakesNow() {
			base += "now=true 时加 --now：enable 顺带启动、disable 顺带停止（--now 只对 enable/disable 有效）。"
		}
		return base + "默认 dry-run：不带 confirm 只返回命令与计划，不改动主机；真正执行必须 confirm=true 且 dry_run=false，" +
			"届时走 OpExec + RequireApproval，会先弹出人工审批并写入审计。" +
			"只接受 .service 单元；关键系统服务（sshd、网络栈、logind、journald、防火墙、auditd 等）一律拒绝，任何声明都无法放开。" +
			writeParticipationNote
	}
	if strings.HasPrefix(name, "ssh_timer_") {
		return timerWriteWhat(name) + "（会修改主机状态）。默认 dry-run：不带 confirm 只返回命令与计划，不改动主机；" +
			"真正执行必须 confirm=true 且 dry_run=false，届时走 OpExec + RequireApproval，会先弹出人工审批并写入审计。" +
			"unit 按 systemd 命名白名单校验；关键系统服务一律拒绝。" + writeParticipationNote
	}
	if action, ok := containerOpsActionOf(name); ok {
		return containerOpsWhat(action) + "（会修改主机状态）。" +
			"默认 dry-run：不带 confirm 只返回将执行的命令与计划（能只读检查的地方会先做一次只读守卫，如 create 查同名容器、upgrade 先 inspect），不改动主机；" +
			"真正执行必须 confirm=true 且 dry_run=false，届时走 OpExec + RequireApproval，会先弹出人工审批并写入审计。" +
			"所有参数先由 internal/container 校验；upgrade 遇到 inspect 还原不了的东西（特权、设备、compose 管理的容器等）会直接拒绝，不猜。" + writeParticipationNote
	}
	if action, ok := imageWriteActionOf(name); ok {
		return imageWriteWhat(action) + "（会修改主机或镜像仓库的状态）。" +
			"默认 dry-run：不带 confirm 只返回将执行的命令与计划，不改动主机；" +
			"真正执行必须 confirm=true 且 dry_run=false，届时走 OpExec + RequireApproval，会先弹出人工审批并写入审计。" +
			"参数先由 internal/container 校验（镜像引用、主机路径），不合法不会生成命令。" + writeParticipationNote
	}
	if object, action, ok := resourceWriteOf(name); ok {
		return resourceWriteWhat(object, action) + "（会修改主机状态）。只支持 docker / podman 的资源名；" +
			"config 是 docker swarm 资源，只有 docker 后端支持。" +
			"默认 dry-run：不带 confirm 只返回将执行的命令与计划，不改动主机；" +
			"真正执行必须 confirm=true 且 dry_run=false，届时走 OpExec + RequireApproval，会先弹出人工审批并写入审计。" + writeParticipationNote
	}
	return name
}

// writeSchema is the one input schema of each changing operation.
func writeSchema(name string) map[string]any {
	if strings.HasPrefix(name, "script_") {
		return scriptSchema(name)
	}
	switch name {
	case "monitor_purge", "file_mkdir", "file_rename", "batch_upload":
		return miscSchema(name)
	case "host_save", "host_delete", "group_save", "group_delete", "host_move_group",
		"forward_save", "forward_delete", "cluster_save", "cluster_delete":
		return hostSchema(name)
	case "completer_abbr_add", "completer_abbr_delete", "completer_prefs", "completer_clear_host",
		"settings_get", "settings_set", "ai_session_list", "ai_session_delete":
		return prefsSchema(name)
	}
	if strings.HasPrefix(name, "cluster_") {
		return clusterSchema(name)
	}
	if verb, ok := serviceVerbOf(name); ok {
		props := map[string]any{
			"host":    map[string]any{"type": "string", "description": "主机别名"},
			"unit":    map[string]any{"type": "string", "description": "systemd 服务单元名，例如 nginx.service"},
			"confirm": confirmProp(),
			"dry_run": dryRunProp(),
		}
		if verb.TakesNow() {
			props["now"] = map[string]any{"type": "boolean", "description": "是否同时启动/停止（--now），默认 false"}
		}
		return map[string]any{"type": "object", "properties": props, "required": []any{"host", "unit"}}
	}
	switch {
	case strings.HasPrefix(name, "ssh_timer_"):
		unitDesc := "systemd 单元名，例如 logrotate.timer"
		if name == "ssh_timer_trigger" {
			unitDesc = "timer 触发的 service 单元名，例如 logrotate.service（ssh_timers 的 ACTIVATES 列）"
		}
		return map[string]any{
			"type": "object",
			"properties": map[string]any{
				"host":    map[string]any{"type": "string", "description": "主机别名"},
				"unit":    map[string]any{"type": "string", "description": unitDesc},
				"confirm": confirmProp(),
				"dry_run": dryRunProp(),
			},
			"required": []any{"host", "unit"},
		}
	case name == "ssh_crontab_write":
		return map[string]any{
			"type": "object",
			"properties": map[string]any{
				"host":    map[string]any{"type": "string", "description": "主机别名"},
				"content": map[string]any{"type": "string", "description": "完整的新 crontab 全文（每行一条；空字符串 = 清空）"},
				"confirm": confirmProp(),
				"dry_run": dryRunProp(),
			},
			"required": []any{"host", "content"},
		}
	case name == "ssh_firewall_write":
		return map[string]any{
			"type": "object",
			"properties": map[string]any{
				"host":      map[string]any{"type": "string", "description": "主机别名"},
				"backend":   map[string]any{"type": "string", "enum": toAnySlice(append(append([]string{}, firewall.Backends...), "auto")), "description": "防火墙后端；默认 auto（先探测再选生效后端）。只有 firewalld 与 ufw 可写"},
				"action":    map[string]any{"type": "string", "enum": []any{"open", "close"}, "description": "open 放行端口 / close 收回端口"},
				"port":      map[string]any{"type": "string", "description": "端口号 1..65535，或范围 a-b（如 8000-8010）"},
				"proto":     map[string]any{"type": "string", "enum": toAnySlice(firewall.Protocols), "description": "协议，默认 tcp"},
				"permanent": map[string]any{"type": "boolean", "description": "是否永久生效（firewalld 加 --permanent 并 --reload），默认 false"},
				"confirm":   confirmProp(),
				"dry_run":   dryRunProp(),
			},
			"required": []any{"host", "action", "port"},
		}
	case name == "ssh_compose_create":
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
	if action, ok := containerOpsActionOf(name); ok {
		props := map[string]any{
			"host":    map[string]any{"type": "string", "description": "主机别名"},
			"backend": backendProp(),
			"confirm": confirmProp(),
			"dry_run": dryRunProp(),
		}
		required := []any{"host"}
		switch action {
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
	if action, ok := imageWriteActionOf(name); ok {
		props := map[string]any{
			"host":    map[string]any{"type": "string", "description": "主机别名"},
			"backend": backendProp(),
			"confirm": confirmProp(),
			"dry_run": dryRunProp(),
		}
		switch action {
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
	if object, action, ok := resourceWriteOf(name); ok {
		props := map[string]any{
			"host":    map[string]any{"type": "string", "description": "主机别名"},
			"backend": backendProp(),
			"confirm": confirmProp(),
			"dry_run": dryRunProp(),
		}
		required := []any{"host"}
		if action != "prune" {
			props["name"] = map[string]any{"type": "string", "description": object + " 名字（字母、数字、_ . -，不能以 - 开头）"}
			required = append(required, "name")
		}
		if action == "create" && object != "config" {
			props["driver"] = map[string]any{"type": "string", "description": "驱动（可选；不填用运行时默认），例如 bridge / local"}
		}
		if object == "network" && action == "create" {
			props["subnet"] = map[string]any{"type": "string", "description": "子网 CIDR（可选），例如 172.30.0.0/16"}
		}
		if object == "config" && action == "create" {
			props["path"] = map[string]any{"type": "string", "description": "主机上的配置文件路径（内容由主机上的 docker 读取）"}
			required = append(required, "path")
		}
		return map[string]any{"type": "object", "properties": props, "required": required}
	}
	return map[string]any{"type": "object", "properties": map[string]any{}}
}

// ── per-family naming helpers ──────────────────────────────────────────────

func serviceVerbOf(name string) (systemd.Verb, bool) {
	for _, v := range systemd.Verbs {
		if name == "ssh_service_"+string(v) {
			return v, true
		}
	}
	return "", false
}

func serviceWriteWhat(v systemd.Verb) string {
	switch v {
	case systemd.Start:
		return "启动一个 systemd 服务（systemctl start）"
	case systemd.Stop:
		return "停止一个 systemd 服务（systemctl stop）"
	case systemd.Restart:
		return "重启一个 systemd 服务（systemctl restart）"
	case systemd.Reload:
		return "重载一个 systemd 服务（systemctl reload，不中断进程）"
	case systemd.Enable:
		return "把服务设为开机自启（systemctl enable）"
	case systemd.Disable:
		return "取消服务的开机自启（systemctl disable）"
	}
	return string(v)
}

func timerWriteWhat(name string) string {
	switch name {
	case "ssh_timer_start":
		return "启动一个 systemd timer（systemctl start <timer>）"
	case "ssh_timer_stop":
		return "停止一个 systemd timer（systemctl stop <timer>）"
	case "ssh_timer_enable":
		return "启用一个 systemd timer 的开机自启（systemctl enable <timer>）"
	case "ssh_timer_disable":
		return "禁用一个 systemd timer 的开机自启（systemctl disable <timer>）"
	case "ssh_timer_trigger":
		return "立即触发一个 timer：现在启动它对应的 service（systemctl start <service>，即 ssh_timers 的 ACTIVATES 列）"
	}
	return name
}

func containerOpsActionOf(name string) (string, bool) {
	switch name {
	case "ssh_container_create", "ssh_container_import", "ssh_container_upgrade",
		"ssh_container_edit", "ssh_container_commit", "ssh_container_export":
		return strings.TrimPrefix(name, "ssh_container_"), true
	}
	return "", false
}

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

func imageWriteActionOf(name string) (string, bool) {
	switch name {
	case "ssh_image_pull", "ssh_image_build", "ssh_image_prune", "ssh_image_builder_prune",
		"ssh_image_push", "ssh_image_tag", "ssh_image_save", "ssh_image_rm":
		return strings.TrimPrefix(name, "ssh_image_"), true
	}
	return "", false
}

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

func resourceWriteOf(name string) (object, action string, ok bool) {
	for _, t := range []struct{ object, action string }{
		{"network", "create"}, {"network", "rm"},
		{"volume", "create"}, {"volume", "rm"}, {"volume", "prune"},
		{"config", "create"}, {"config", "rm"},
	} {
		if name == "ssh_container_"+t.object+"_"+t.action {
			return t.object, t.action, true
		}
	}
	return "", "", false
}

func resourceWriteWhat(object, action string) string {
	switch {
	case object == "network" && action == "create":
		return "创建一个容器网络（network create，可带 --driver / --subnet）"
	case object == "network" && action == "rm":
		return "删除一个容器网络（network rm，不带 -f：还挂着容器会被运行时拒绝）"
	case object == "volume" && action == "create":
		return "创建一个存储卷（volume create，可带 --driver）"
	case object == "volume" && action == "rm":
		return "删除一个存储卷（volume rm，不带 -f）"
	case object == "volume" && action == "prune":
		return "清理所有没被容器使用的存储卷（volume prune -f，删除后不可恢复）"
	case object == "config" && action == "create":
		return "创建一个 docker swarm 配置（config create <名字> <主机上的文件>；内容由主机上的运行时读取，hufu-ssh 不读）"
	case object == "config" && action == "rm":
		return "删除一个 docker swarm 配置（config rm）"
	}
	return object + " " + action
}

// ── the single entry point ─────────────────────────────────────────────────

// WriteOp runs one changing operation by name. args is the raw JSON object
// the caller supplied (empty or null is treated as {}). Both faces call this:
// the MCP catalog handler (hufu_op) and the AI callable of the same name.
func WriteOp(ctx context.Context, d Deps, name string, args json.RawMessage) Result {
	raw := strings.TrimSpace(string(args))
	if raw == "" || raw == "null" {
		raw = "{}"
	}
	if !json.Valid([]byte(raw)) {
		return Usage("invalid arguments: not a JSON object")
	}
	switch {
	case strings.HasPrefix(name, "script_"):
		return scriptOp(ctx, d, name, []byte(raw))
	case name == "host_save", name == "host_delete", name == "group_save", name == "group_delete",
		name == "host_move_group", name == "forward_save", name == "forward_delete",
		name == "cluster_save", name == "cluster_delete":
		return hostOp(ctx, d, name, []byte(raw))
	case name == "completer_abbr_add", name == "completer_abbr_delete", name == "completer_prefs",
		name == "completer_clear_host", name == "settings_get", name == "settings_set",
		name == "ai_session_list", name == "ai_session_delete":
		return prefsOp(ctx, d, name, []byte(raw))
	case strings.HasPrefix(name, "cluster_"):
		return clusterOp(ctx, d, name, []byte(raw))
	case name == "monitor_purge", name == "file_mkdir", name == "file_rename", name == "batch_upload":
		return miscOp(ctx, d, name, []byte(raw))
	case name == "host_save", name == "host_delete", name == "group_save", name == "group_delete",
		name == "host_move_group", name == "forward_save", name == "forward_delete",
		name == "cluster_save", name == "cluster_delete":
		return hostOp(ctx, d, name, []byte(raw))
	case name == "ssh_firewall_write":
		return firewallWrite(ctx, d, name, []byte(raw))
	case name == "ssh_crontab_write":
		return crontabWrite(ctx, d, name, []byte(raw))
	case strings.HasPrefix(name, "ssh_service_"):
		if _, ok := serviceVerbOf(name); ok {
			return serviceWrite(ctx, d, name, []byte(raw))
		}
	case strings.HasPrefix(name, "ssh_timer_"):
		return timerWrite(ctx, d, name, []byte(raw))
	case name == "ssh_compose_create":
		return composeCreate(ctx, d, name, []byte(raw))
	}
	if action, ok := containerOpsActionOf(name); ok {
		return containerOpsWrite(ctx, d, name, action, []byte(raw))
	}
	if action, ok := imageWriteActionOf(name); ok {
		return imageWrite(ctx, d, name, action, []byte(raw))
	}
	if object, action, ok := resourceWriteOf(name); ok {
		return resourceWrite(ctx, d, name, object, action, []byte(raw))
	}
	return Usage(fmt.Sprintf("unknown operation %q", name))
}

// decodeWriteArgs decodes one operation's arguments, answering with a usage
// refusal on malformed JSON.
func decodeWriteArgs(name string, data []byte, into any) (Result, bool) {
	if err := json.Unmarshal(data, into); err != nil {
		return errorResult(proto.ErrUsage, "invalid arguments: "+err.Error()), false
	}
	return Result{}, true
}

// timerActions maps the timer tool names to the cronjobs.TimerCommand action.
var timerActions = map[string]string{
	"ssh_timer_start":   "start",
	"ssh_timer_stop":    "stop",
	"ssh_timer_enable":  "enable",
	"ssh_timer_disable": "disable",
	"ssh_timer_trigger": "start",
}
