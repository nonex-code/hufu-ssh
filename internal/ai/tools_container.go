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
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// The container tools are read-only (issue #12, M1): list, last N log lines
// and the image list. Every one of them is an ordinary proto.OpExec built by
// internal/container and sent through runSSHCommandMeta, so the daemon's
// policy, approval gate, audit trail and byte cap apply exactly as they do to
// ssh_exec. Nothing here starts, stops or removes a container.
func init() { RegisterToolProvider(containerToolProvider) }

func containerToolProvider(ep ipc.Endpoint) []extension.Callable {
	return []extension.Callable{
		&sshContainerListCallable{ep: ep},
		&sshContainerLogsCallable{ep: ep},
		&sshContainerImagesCallable{ep: ep},
		// M2: the four changing actions, plan-first, and the one read-only
		// cluster command.
		&containerWriteCallable{ep: ep, name: "ssh_container_start", action: "start"},
		&containerWriteCallable{ep: ep, name: "ssh_container_stop", action: "stop"},
		&containerWriteCallable{ep: ep, name: "ssh_container_restart", action: "restart"},
		&containerWriteCallable{ep: ep, name: "ssh_container_rm", action: "rm"},
		&sshK8sGetCallable{ep: ep},
		&sshK8sLogsCallable{ep: ep},
		&sshK8sDescribeCallable{ep: ep},
		&k8sWriteCallable{ep: ep, name: "ssh_k8s_scale", action: "scale"},
		&k8sWriteCallable{ep: ep, name: "ssh_k8s_rollout_restart", action: "rollout_restart"},
		&k8sWriteCallable{ep: ep, name: "ssh_k8s_delete", action: "delete"},
		&composeCallable{ep: ep, name: "ssh_compose_ls", action: "ls"},
		&composeCallable{ep: ep, name: "ssh_compose_ps", action: "ps"},
		&composeCallable{ep: ep, name: "ssh_compose_logs", action: "logs"},
		&composeCallable{ep: ep, name: "ssh_compose_up", action: "up"},
		&composeCallable{ep: ep, name: "ssh_compose_down", action: "down"},
		&composeCallable{ep: ep, name: "ssh_compose_restart", action: "restart"},
	}
}

// errNoContainerBackend means the probe found no docker and no podman, which
// is a normal answer (the host simply does not run containers), not a failure.
var errNoContainerBackend = errors.New("no container backend on this host")

// containerListOut is the JSON the list tool answers with.
type containerListOut struct {
	OK         bool                  `json:"ok"`
	Host       string                `json:"host"`
	Backend    string                `json:"backend,omitempty"`
	Count      int                   `json:"count"`
	Containers []container.Container `json:"containers"`
	Note       string                `json:"note,omitempty"`
}

// containerImagesOut is the JSON the images tool answers with.
type containerImagesOut struct {
	OK      bool              `json:"ok"`
	Host    string            `json:"host"`
	Backend string            `json:"backend,omitempty"`
	Count   int               `json:"count"`
	Images  []container.Image `json:"images"`
	Note    string            `json:"note,omitempty"`
}

func containerJSON(v any) (string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// noBackendNote explains an empty probe without pretending the host has no
// containers: kubectl counts as found, it is just not picked for the
// container list (the cluster has its own read tool now).
func noBackendNote(res container.ProbeResult) string {
	if res.Available[container.BackendKubectl] {
		return "这台主机上有 kubectl，但容器列表只支持 docker / podman；集群读取请用 ssh_k8s_get"
	}
	return "这台主机上没有发现 docker / podman / kubectl"
}

// pickContainerBackend resolves the backend for one call: the explicit
// argument when the caller gave one, else one probe (a single OpExec with the
// same audit trail as any other command) and the first available of docker
// then podman. "auto" is accepted and means the same as leaving it empty.
func pickContainerBackend(ctx context.Context, ep ipc.Endpoint, tool, host, want, sid string) (container.Backend, container.ProbeResult, error) {
	if w := strings.TrimSpace(want); w != "" && !strings.EqualFold(w, "auto") {
		b, err := container.ParseBackend(w)
		return b, container.ProbeResult{}, err
	}
	run, err := runSSHCommandMeta(ctx, ep, tool, host, container.ProbeCommand(), false, sid)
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

// Byte caps of the container tools. A log read also sets Tail, so hitting the
// cap keeps the newest lines: the daemon's default (no Tail) keeps the head,
// which for a log is the opposite of what was asked for.
const (
	containerLogMaxBytes    = 512 << 10
	containerOutputMaxBytes = 1 << 20
)

// containerRun is what one container command came back with, including the
// approval label the daemon attached (empty when no approval was asked).
type containerRun struct {
	sshRun
	Approval string
}

// containerRunOpts are the per-call knobs of one container command. A struct
// keeps the two switches (Tail, RequireApproval) and the byte cap from being
// passed positionally: two bare falses in one call read as the wrong one.
type containerRunOpts struct {
	Tail            bool
	MaxBytes        int64
	RequireApproval bool
	// AllowNonZero returns a non-zero exit as a result instead of an error: a
	// read-only guard asking "does this object exist" treats exit 1 as the
	// answer "no", not as a tool failure.
	AllowNonZero bool
}

// runContainerCommand sends one built command as an ordinary OpExec with the
// same Source, Tool and SessionID runSSHCommandMeta sets, and turns a
// non-zero exit into an error that carries what the tool said (a stopped
// docker daemon explains itself on stderr, which is appended to Out). The
// request is built here rather than through runSSHCommandMeta because the
// container tools need MaxBytes, Tail and RequireApproval: a log read must
// keep its tail, and a changing command must force a human approval.
func runContainerCommand(ctx context.Context, ep ipc.Endpoint, tool, host, command, sid string, opts containerRunOpts) (containerRun, error) {
	resp := callAI(ctx, ep, proto.Request{
		Op:              proto.OpExec,
		Source:          proto.SourceAI,
		Tool:            tool,
		SessionID:       sid,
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
			return run, fmt.Errorf("%s: %s: %s", tool, resp.Error.Message, strings.TrimSpace(resp.Stderr))
		}
		return run, fmt.Errorf("%s: %s", tool, resp.Error.Message)
	}
	if resp.Stderr != "" {
		run.Out = strings.TrimRight(run.Out, "\n") + "\n" + resp.Stderr
	}
	if run.ExitCode != 0 && !opts.AllowNonZero {
		return run, fmt.Errorf("%s: %s exited %d: %s", tool, firstWord(command), run.ExitCode, strings.TrimSpace(run.Out))
	}
	return run, nil
}

func firstWord(s string) string {
	if i := strings.IndexByte(s, ' '); i > 0 {
		return s[:i]
	}
	return s
}

// ── ssh_container_list ─────────────────────────────────────────────────────

type sshContainerListCallable struct{ ep ipc.Endpoint }

func (c *sshContainerListCallable) Name() string { return "ssh_container_list" }
func (c *sshContainerListCallable) Description() string {
	return "列出一台主机上的容器（docker ps -a 等价，只读）。默认包含已退出的容器；" +
		"backend 留空时先探测 docker，再 podman。返回 JSON：" +
		"containers[]（id/name/image/state/status/ports/created）。不启停、不删除任何容器。"
}
func (c *sshContainerListCallable) Meta() extension.ToolMeta {
	return extension.ToolMeta{Kind: extension.ToolKindFunction, Source: extension.HostGo,
		Effects: []admission.Effect{admission.EffectRead}}
}
func (c *sshContainerListCallable) Schema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"host":    map[string]any{"type": "string", "description": "主机别名"},
			"backend": map[string]any{"type": "string", "enum": []any{"docker", "podman", "auto"}, "description": "容器后端；默认 auto（docker 优先，其次 podman）"},
			"all":     map[string]any{"type": "boolean", "description": "是否包含已退出的容器，默认 true"},
		},
		"required": []any{"host"},
	}
}
func (c *sshContainerListCallable) Run(ctx context.Context, env extension.Run, argsJSON string) (string, error) {
	var a struct {
		Host    string `json:"host"`
		Backend string `json:"backend"`
		All     *bool  `json:"all"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &a); err != nil {
		return "", fmt.Errorf("ssh_container_list: %w", err)
	}
	if strings.TrimSpace(a.Host) == "" {
		return "", fmt.Errorf("ssh_container_list: host is required")
	}
	all := true
	if a.All != nil {
		all = *a.All
	}
	sid := runSessionID(env)
	b, probe, err := pickContainerBackend(ctx, c.ep, "ssh_container_list", a.Host, a.Backend, sid)
	if errors.Is(err, errNoContainerBackend) {
		return containerJSON(containerListOut{
			OK: true, Host: a.Host, Containers: []container.Container{}, Note: noBackendNote(probe),
		})
	}
	if err != nil {
		return "", err
	}
	cmd, err := container.ListCommand(b, all)
	if err != nil {
		return "", fmt.Errorf("ssh_container_list: %w", err)
	}
	run, err := runContainerCommand(ctx, c.ep, "ssh_container_list", a.Host, cmd, sid, containerRunOpts{MaxBytes: containerOutputMaxBytes})
	if err != nil {
		return "", err
	}
	list, err := container.ParseList(b, run.Out)
	if err != nil {
		return "", fmt.Errorf("ssh_container_list: %w", err)
	}
	if list == nil {
		list = []container.Container{}
	}
	return containerJSON(containerListOut{
		OK: true, Host: a.Host, Backend: string(b), Count: len(list), Containers: list,
	})
}

// ── ssh_container_logs ─────────────────────────────────────────────────────

type sshContainerLogsCallable struct{ ep ipc.Endpoint }

func (c *sshContainerLogsCallable) Name() string { return "ssh_container_logs" }
func (c *sshContainerLogsCallable) Description() string {
	return "读取一个容器最近 N 行日志（只读，不跟随，不是 logs -f）。" +
		"name 是容器名或 ID，会被单引号转义后传给远端，不能注入第二条命令。"
}
func (c *sshContainerLogsCallable) Meta() extension.ToolMeta {
	return extension.ToolMeta{Kind: extension.ToolKindFunction, Source: extension.HostGo,
		Effects: []admission.Effect{admission.EffectRead}}
}
func (c *sshContainerLogsCallable) Schema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"host":    map[string]any{"type": "string", "description": "主机别名"},
			"name":    map[string]any{"type": "string", "description": "容器名或 ID"},
			"tail":    map[string]any{"type": "integer", "description": "最近多少行，默认 200，最多 5000"},
			"backend": map[string]any{"type": "string", "enum": []any{"docker", "podman", "auto"}, "description": "容器后端；默认 auto"},
		},
		"required": []any{"host", "name"},
	}
}
func (c *sshContainerLogsCallable) Run(ctx context.Context, env extension.Run, argsJSON string) (string, error) {
	var a struct {
		Host    string `json:"host"`
		Name    string `json:"name"`
		Tail    int    `json:"tail"`
		Backend string `json:"backend"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &a); err != nil {
		return "", fmt.Errorf("ssh_container_logs: %w", err)
	}
	if strings.TrimSpace(a.Host) == "" || strings.TrimSpace(a.Name) == "" {
		return "", fmt.Errorf("ssh_container_logs: host and name are required")
	}
	sid := runSessionID(env)
	b, _, err := pickContainerBackend(ctx, c.ep, "ssh_container_logs", a.Host, a.Backend, sid)
	if errors.Is(err, errNoContainerBackend) {
		return "", fmt.Errorf("ssh_container_logs: no docker or podman on %s", a.Host)
	}
	if err != nil {
		return "", err
	}
	cmd, err := container.LogsCommand(b, a.Name, a.Tail)
	if err != nil {
		return "", fmt.Errorf("ssh_container_logs: %w", err)
	}
	run, err := runContainerCommand(ctx, c.ep, "ssh_container_logs", a.Host, cmd, sid, containerRunOpts{Tail: true, MaxBytes: containerLogMaxBytes})
	if err != nil {
		return "", err
	}
	out := run.Out
	if run.Truncated {
		out = strings.TrimRight(out, "\n") + "\n…（输出已达上限并被截断）"
	}
	return out, nil
}

// ── ssh_container_images ───────────────────────────────────────────────────

type sshContainerImagesCallable struct{ ep ipc.Endpoint }

func (c *sshContainerImagesCallable) Name() string { return "ssh_container_images" }
func (c *sshContainerImagesCallable) Description() string {
	return "列出一台主机上的本地镜像（只读）。返回 JSON：images[]（id/repo_tag/size）。" +
		"backend 留空时先探测 docker，再 podman。"
}
func (c *sshContainerImagesCallable) Meta() extension.ToolMeta {
	return extension.ToolMeta{Kind: extension.ToolKindFunction, Source: extension.HostGo,
		Effects: []admission.Effect{admission.EffectRead}}
}
func (c *sshContainerImagesCallable) Schema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"host":    map[string]any{"type": "string", "description": "主机别名"},
			"backend": map[string]any{"type": "string", "enum": []any{"docker", "podman", "auto"}, "description": "容器后端；默认 auto"},
		},
		"required": []any{"host"},
	}
}
func (c *sshContainerImagesCallable) Run(ctx context.Context, env extension.Run, argsJSON string) (string, error) {
	var a struct {
		Host    string `json:"host"`
		Backend string `json:"backend"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &a); err != nil {
		return "", fmt.Errorf("ssh_container_images: %w", err)
	}
	if strings.TrimSpace(a.Host) == "" {
		return "", fmt.Errorf("ssh_container_images: host is required")
	}
	sid := runSessionID(env)
	b, probe, err := pickContainerBackend(ctx, c.ep, "ssh_container_images", a.Host, a.Backend, sid)
	if errors.Is(err, errNoContainerBackend) {
		return containerJSON(containerImagesOut{
			OK: true, Host: a.Host, Images: []container.Image{}, Note: noBackendNote(probe),
		})
	}
	if err != nil {
		return "", err
	}
	cmd, err := container.ImagesCommand(b)
	if err != nil {
		return "", fmt.Errorf("ssh_container_images: %w", err)
	}
	run, err := runContainerCommand(ctx, c.ep, "ssh_container_images", a.Host, cmd, sid, containerRunOpts{MaxBytes: containerOutputMaxBytes})
	if err != nil {
		return "", err
	}
	images, err := container.ParseImages(run.Out)
	if err != nil {
		return "", fmt.Errorf("ssh_container_images: %w", err)
	}
	if images == nil {
		images = []container.Image{}
	}
	return containerJSON(containerImagesOut{
		OK: true, Host: a.Host, Backend: string(b), Count: len(images), Images: images,
	})
}
