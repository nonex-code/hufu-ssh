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

// The read-only half of the 镜像 / 资源 / 概览 surfaces for the in-app AI. This
// batch is reads only: pulling, building, removing or creating anything stays
// out until the next batch. Every command comes from an exported builder of
// internal/container and is sent through runContainerCommand (the same
// read-only OpExec path ssh_container_list / ssh_container_images use), so
// policy, audit and approval rules are the daemon's as before. The provider is
// separate from containerToolProvider so the existing registration test keeps
// its exact tool count.
func init() { RegisterToolProvider(containerReadToolProvider) }

func containerReadToolProvider(ep ipc.Endpoint) []extension.Callable {
	return []extension.Callable{
		&sshContainerImageSearchCallable{ep: ep},
		&sshContainerNetworksCallable{ep: ep},
		&sshContainerVolumesCallable{ep: ep},
		&sshContainerConfigsCallable{ep: ep},
		&sshContainerInfoCallable{ep: ep},
		&sshK8sClusterCallable{ep: ep},
	}
}

// containerBackendArg is the shared "host + backend" argument block of the
// read-only container resource tools.
type containerReadSchemaArgs struct {
	Host    string `json:"host"`
	Backend string `json:"backend"`
}

func backendProp() map[string]any {
	return map[string]any{"type": "string", "enum": []any{"docker", "podman", "auto"}, "description": "容器后端；默认 auto（docker 优先，其次 podman）"}
}

// ── ssh_container_image_search ─────────────────────────────────────────────

type sshContainerImageSearchCallable struct{ ep ipc.Endpoint }

func (c *sshContainerImageSearchCallable) Name() string { return "ssh_container_image_search" }
func (c *sshContainerImageSearchCallable) Description() string {
	return "在一个镜像仓库里搜索镜像（docker/podman search，只读，不拉取）。term 按内部校验规则过滤后加引号传给远端。" +
		"返回 JSON：ok/host/backend/term/count/results[]（name/description/stars/official）。"
}
func (c *sshContainerImageSearchCallable) Meta() extension.ToolMeta {
	return extension.ToolMeta{Kind: extension.ToolKindFunction, Source: extension.HostGo,
		Effects: []admission.Effect{admission.EffectRead}}
}
func (c *sshContainerImageSearchCallable) Schema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"host":    map[string]any{"type": "string", "description": "主机别名"},
			"term":    map[string]any{"type": "string", "description": "搜索词，例如 nginx"},
			"backend": backendProp(),
		},
		"required": []any{"host", "term"},
	}
}
func (c *sshContainerImageSearchCallable) Run(ctx context.Context, env extension.Run, argsJSON string) (string, error) {
	var a struct {
		containerReadSchemaArgs
		Term string `json:"term"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &a); err != nil {
		return "", fmt.Errorf("ssh_container_image_search: %w", err)
	}
	if strings.TrimSpace(a.Host) == "" || strings.TrimSpace(a.Term) == "" {
		return "", fmt.Errorf("ssh_container_image_search: host and term are required")
	}
	sid := runSessionID(env)
	b, _, err := pickContainerBackend(ctx, c.ep, "ssh_container_image_search", a.Host, a.Backend, sid)
	if errors.Is(err, errNoContainerBackend) {
		return "", fmt.Errorf("ssh_container_image_search: no docker or podman on %s", a.Host)
	}
	if err != nil {
		return "", err
	}
	cmd, err := container.SearchImageCommand(b, a.Term)
	if err != nil {
		return "", fmt.Errorf("ssh_container_image_search: %w", err)
	}
	run, err := runContainerCommand(ctx, c.ep, "ssh_container_image_search", a.Host, cmd, sid,
		containerRunOpts{MaxBytes: containerOutputMaxBytes})
	if err != nil {
		return "", err
	}
	results := container.ParseImageSearch(run.Out)
	if results == nil {
		results = []container.ImageSearchResult{}
	}
	return containerJSON(map[string]any{
		"ok":      true,
		"host":    a.Host,
		"backend": string(b),
		"term":    strings.TrimSpace(a.Term),
		"count":   len(results),
		"results": results,
	})
}

// ── ssh_container_networks ─────────────────────────────────────────────────

type sshContainerNetworksCallable struct{ ep ipc.Endpoint }

func (c *sshContainerNetworksCallable) Name() string { return "ssh_container_networks" }
func (c *sshContainerNetworksCallable) Description() string {
	return "列出一台主机上的容器网络（network ls，只读）。返回 JSON：ok/host/backend/count/networks[]（id/name/driver）。" +
		"backend 留空时先探测 docker，再 podman。不创建、不删除网络。"
}
func (c *sshContainerNetworksCallable) Meta() extension.ToolMeta {
	return extension.ToolMeta{Kind: extension.ToolKindFunction, Source: extension.HostGo,
		Effects: []admission.Effect{admission.EffectRead}}
}
func (c *sshContainerNetworksCallable) Schema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"host":    map[string]any{"type": "string", "description": "主机别名"},
			"backend": backendProp(),
		},
		"required": []any{"host"},
	}
}
func (c *sshContainerNetworksCallable) Run(ctx context.Context, env extension.Run, argsJSON string) (string, error) {
	var a containerReadSchemaArgs
	if err := json.Unmarshal([]byte(argsJSON), &a); err != nil {
		return "", fmt.Errorf("ssh_container_networks: %w", err)
	}
	if strings.TrimSpace(a.Host) == "" {
		return "", fmt.Errorf("ssh_container_networks: host is required")
	}
	sid := runSessionID(env)
	b, _, err := pickContainerBackend(ctx, c.ep, "ssh_container_networks", a.Host, a.Backend, sid)
	if errors.Is(err, errNoContainerBackend) {
		return "", fmt.Errorf("ssh_container_networks: no docker or podman on %s", a.Host)
	}
	if err != nil {
		return "", err
	}
	cmd, err := container.NetworksCommand(b)
	if err != nil {
		return "", fmt.Errorf("ssh_container_networks: %w", err)
	}
	run, err := runContainerCommand(ctx, c.ep, "ssh_container_networks", a.Host, cmd, sid,
		containerRunOpts{MaxBytes: containerOutputMaxBytes})
	if err != nil {
		return "", err
	}
	networks, err := container.ParseNetworks(run.Out)
	if err != nil {
		return "", fmt.Errorf("ssh_container_networks: %w", err)
	}
	if networks == nil {
		networks = []container.Network{}
	}
	return containerJSON(map[string]any{
		"ok":       true,
		"host":     a.Host,
		"backend":  string(b),
		"count":    len(networks),
		"networks": networks,
	})
}

// ── ssh_container_volumes ──────────────────────────────────────────────────

type sshContainerVolumesCallable struct{ ep ipc.Endpoint }

func (c *sshContainerVolumesCallable) Name() string { return "ssh_container_volumes" }
func (c *sshContainerVolumesCallable) Description() string {
	return "列出一台主机上的容器存储卷（volume ls，只读）。返回 JSON：ok/host/backend/count/volumes[]（name/driver）。" +
		"不创建、不删除、不清理卷（不跑 prune）。"
}
func (c *sshContainerVolumesCallable) Meta() extension.ToolMeta {
	return extension.ToolMeta{Kind: extension.ToolKindFunction, Source: extension.HostGo,
		Effects: []admission.Effect{admission.EffectRead}}
}
func (c *sshContainerVolumesCallable) Schema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"host":    map[string]any{"type": "string", "description": "主机别名"},
			"backend": backendProp(),
		},
		"required": []any{"host"},
	}
}
func (c *sshContainerVolumesCallable) Run(ctx context.Context, env extension.Run, argsJSON string) (string, error) {
	var a containerReadSchemaArgs
	if err := json.Unmarshal([]byte(argsJSON), &a); err != nil {
		return "", fmt.Errorf("ssh_container_volumes: %w", err)
	}
	if strings.TrimSpace(a.Host) == "" {
		return "", fmt.Errorf("ssh_container_volumes: host is required")
	}
	sid := runSessionID(env)
	b, _, err := pickContainerBackend(ctx, c.ep, "ssh_container_volumes", a.Host, a.Backend, sid)
	if errors.Is(err, errNoContainerBackend) {
		return "", fmt.Errorf("ssh_container_volumes: no docker or podman on %s", a.Host)
	}
	if err != nil {
		return "", err
	}
	cmd, err := container.VolumesCommand(b)
	if err != nil {
		return "", fmt.Errorf("ssh_container_volumes: %w", err)
	}
	run, err := runContainerCommand(ctx, c.ep, "ssh_container_volumes", a.Host, cmd, sid,
		containerRunOpts{MaxBytes: containerOutputMaxBytes})
	if err != nil {
		return "", err
	}
	volumes, err := container.ParseVolumes(run.Out)
	if err != nil {
		return "", fmt.Errorf("ssh_container_volumes: %w", err)
	}
	if volumes == nil {
		volumes = []container.Volume{}
	}
	return containerJSON(map[string]any{
		"ok":      true,
		"host":    a.Host,
		"backend": string(b),
		"count":   len(volumes),
		"volumes": volumes,
	})
}

// ── ssh_container_configs ──────────────────────────────────────────────────

type sshContainerConfigsCallable struct{ ep ipc.Endpoint }

func (c *sshContainerConfigsCallable) Name() string { return "ssh_container_configs" }
func (c *sshContainerConfigsCallable) Description() string {
	return "列出一台 docker 主机上的 swarm config（docker config ls，只读）。config 是 docker swarm 资源：" +
		"非 docker 后端或未启用 swarm 的主机返回 count=0 并带 note，不当作失败。" +
		"返回 JSON：ok/host/backend/count/configs[]（id/name/created_at）/note。不创建、不删除配置。"
}
func (c *sshContainerConfigsCallable) Meta() extension.ToolMeta {
	return extension.ToolMeta{Kind: extension.ToolKindFunction, Source: extension.HostGo,
		Effects: []admission.Effect{admission.EffectRead}}
}
func (c *sshContainerConfigsCallable) Schema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"host":    map[string]any{"type": "string", "description": "主机别名"},
			"backend": backendProp(),
		},
		"required": []any{"host"},
	}
}
func (c *sshContainerConfigsCallable) Run(ctx context.Context, env extension.Run, argsJSON string) (string, error) {
	var a containerReadSchemaArgs
	if err := json.Unmarshal([]byte(argsJSON), &a); err != nil {
		return "", fmt.Errorf("ssh_container_configs: %w", err)
	}
	if strings.TrimSpace(a.Host) == "" {
		return "", fmt.Errorf("ssh_container_configs: host is required")
	}
	sid := runSessionID(env)
	b, _, err := pickContainerBackend(ctx, c.ep, "ssh_container_configs", a.Host, a.Backend, sid)
	if errors.Is(err, errNoContainerBackend) {
		return "", fmt.Errorf("ssh_container_configs: no docker or podman on %s", a.Host)
	}
	if err != nil {
		return "", err
	}
	if !container.ConfigSupported(b) {
		return containerJSON(map[string]any{
			"ok":      true,
			"host":    a.Host,
			"backend": string(b),
			"count":   0,
			"configs": []container.Config{},
			"note":    "config 是 docker swarm 资源，只有 docker 后端支持；当前后端 " + string(b) + " 没有该命令。",
		})
	}
	cmd, err := container.ConfigsCommand(b)
	if err != nil {
		return "", fmt.Errorf("ssh_container_configs: %w", err)
	}
	run, err := runContainerCommand(ctx, c.ep, "ssh_container_configs", a.Host, cmd, sid,
		containerRunOpts{MaxBytes: containerOutputMaxBytes, AllowNonZero: true})
	if err != nil {
		return "", err
	}
	if run.ExitCode != 0 {
		if container.IsSwarmUnavailable(run.Out) {
			return containerJSON(map[string]any{
				"ok":      true,
				"host":    a.Host,
				"backend": string(b),
				"count":   0,
				"configs": []container.Config{},
				"note":    "这台 docker 主机不是 swarm manager（swarm 未启用），config 列表不可用：" + strings.TrimSpace(run.Out),
			})
		}
		return "", fmt.Errorf("ssh_container_configs: %s exited %d: %s", firstWord(cmd), run.ExitCode, strings.TrimSpace(run.Out))
	}
	configs, err := container.ParseConfigs(run.Out)
	if err != nil {
		return "", fmt.Errorf("ssh_container_configs: %w", err)
	}
	if configs == nil {
		configs = []container.Config{}
	}
	return containerJSON(map[string]any{
		"ok":      true,
		"host":    a.Host,
		"backend": string(b),
		"count":   len(configs),
		"configs": configs,
	})
}

// ── ssh_container_info ─────────────────────────────────────────────────────

type sshContainerInfoCallable struct{ ep ipc.Endpoint }

func (c *sshContainerInfoCallable) Name() string { return "ssh_container_info" }
func (c *sshContainerInfoCallable) Description() string {
	return "读取容器引擎的概览（只读）：docker/podman info 的要点，加 system df 的磁盘占用表。" +
		"返回 JSON：ok/host/backend/info/info_empty/disk_usage[]（type/total/active/size/reclaimable/percent）。" +
		"不清理任何东西（不跑 prune）。"
}
func (c *sshContainerInfoCallable) Meta() extension.ToolMeta {
	return extension.ToolMeta{Kind: extension.ToolKindFunction, Source: extension.HostGo,
		Effects: []admission.Effect{admission.EffectRead}}
}
func (c *sshContainerInfoCallable) Schema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"host":    map[string]any{"type": "string", "description": "主机别名"},
			"backend": backendProp(),
		},
		"required": []any{"host"},
	}
}
func (c *sshContainerInfoCallable) Run(ctx context.Context, env extension.Run, argsJSON string) (string, error) {
	var a containerReadSchemaArgs
	if err := json.Unmarshal([]byte(argsJSON), &a); err != nil {
		return "", fmt.Errorf("ssh_container_info: %w", err)
	}
	if strings.TrimSpace(a.Host) == "" {
		return "", fmt.Errorf("ssh_container_info: host is required")
	}
	sid := runSessionID(env)
	b, _, err := pickContainerBackend(ctx, c.ep, "ssh_container_info", a.Host, a.Backend, sid)
	if errors.Is(err, errNoContainerBackend) {
		return "", fmt.Errorf("ssh_container_info: no docker or podman on %s", a.Host)
	}
	if err != nil {
		return "", err
	}
	infoCmd, err := container.InfoCommand(b)
	if err != nil {
		return "", fmt.Errorf("ssh_container_info: %w", err)
	}
	infoRun, err := runContainerCommand(ctx, c.ep, "ssh_container_info", a.Host, infoCmd, sid,
		containerRunOpts{MaxBytes: containerOutputMaxBytes})
	if err != nil {
		return "", err
	}
	info, err := container.ParseInfo(b, infoRun.Out)
	if err != nil {
		return "", fmt.Errorf("ssh_container_info: %w", err)
	}
	dfCmd, err := container.SystemDFCommand(b)
	if err != nil {
		return "", fmt.Errorf("ssh_container_info: %w", err)
	}
	dfRun, err := runContainerCommand(ctx, c.ep, "ssh_container_info", a.Host, dfCmd, sid,
		containerRunOpts{MaxBytes: containerOutputMaxBytes})
	if err != nil {
		return "", err
	}
	usage := container.ParseDiskUsage(dfRun.Out)
	if usage == nil {
		usage = []container.DiskUsage{}
	}
	return containerJSON(map[string]any{
		"ok":         true,
		"host":       a.Host,
		"backend":    string(b),
		"info":       info,
		"info_empty": info.Empty(),
		"disk_usage": usage,
	})
}

// ── ssh_k8s_cluster ────────────────────────────────────────────────────────

type sshK8sClusterCallable struct{ ep ipc.Endpoint }

func (c *sshK8sClusterCallable) Name() string { return "ssh_k8s_cluster" }
func (c *sshK8sClusterCallable) Description() string {
	return "读取 kubectl 集群概览（只读）：先探测 kubectl 是否存在，再依次跑 kubectl cluster-info、kubectl get nodes、kubectl get pods -A。" +
		"返回 JSON：ok/host/kubectl/reachable/control_plane/nodes（total/ready/not_ready/versions）/pods（total/running/pending/failed/crash_loop/other/namespaces）" +
		"以及 nodes_error/pods_error（单个列表失败不影响其余）；没有 kubectl 时带 note。不修改集群。"
}
func (c *sshK8sClusterCallable) Meta() extension.ToolMeta {
	return extension.ToolMeta{Kind: extension.ToolKindFunction, Source: extension.HostGo,
		Effects: []admission.Effect{admission.EffectRead}}
}
func (c *sshK8sClusterCallable) Schema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"host": map[string]any{"type": "string", "description": "主机别名"},
		},
		"required": []any{"host"},
	}
}
func (c *sshK8sClusterCallable) Run(ctx context.Context, env extension.Run, argsJSON string) (string, error) {
	var a struct {
		Host string `json:"host"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &a); err != nil {
		return "", fmt.Errorf("ssh_k8s_cluster: %w", err)
	}
	if strings.TrimSpace(a.Host) == "" {
		return "", fmt.Errorf("ssh_k8s_cluster: host is required")
	}
	sid := runSessionID(env)
	probeRun, err := runContainerCommand(ctx, c.ep, "ssh_k8s_cluster", a.Host, container.ProbeCommand(), sid,
		containerRunOpts{MaxBytes: containerOutputMaxBytes})
	if err != nil {
		return "", err
	}
	probe := container.ParseProbe(probeRun.Out)
	if !probe.Available[container.BackendKubectl] {
		return containerJSON(map[string]any{
			"ok":      true,
			"host":    a.Host,
			"kubectl": false,
			"note":    "这台主机上没有发现 kubectl，无法读取集群。",
		})
	}
	infoRun, err := runContainerCommand(ctx, c.ep, "ssh_k8s_cluster", a.Host, container.ClusterInfoCommand, sid,
		containerRunOpts{MaxBytes: containerOutputMaxBytes})
	if err != nil {
		return "", err
	}
	cluster := container.ParseClusterInfo(infoRun.Out)

	nodes := container.NodeSummary{}
	nodesErr := ""
	if run, err := runContainerCommand(ctx, c.ep, "ssh_k8s_cluster", a.Host, container.NodesCommand, sid,
		containerRunOpts{MaxBytes: containerOutputMaxBytes}); err != nil {
		nodesErr = err.Error()
	} else {
		nodes = container.ParseNodes(run.Out)
	}
	pods := container.PodSummary{}
	podsErr := ""
	if run, err := runContainerCommand(ctx, c.ep, "ssh_k8s_cluster", a.Host, container.PodsAllCommand, sid,
		containerRunOpts{MaxBytes: containerOutputMaxBytes}); err != nil {
		podsErr = err.Error()
	} else {
		pods = container.ParsePods(run.Out)
	}
	out := map[string]any{
		"ok":            true,
		"host":          a.Host,
		"kubectl":       true,
		"reachable":     cluster.Reachable,
		"control_plane": cluster.ControlPlane,
		"nodes":         nodes,
		"pods":          pods,
	}
	if nodesErr != "" {
		out["nodes_error"] = nodesErr
	}
	if podsErr != "" {
		out["pods_error"] = podsErr
	}
	return containerJSON(out)
}
