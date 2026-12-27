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

// The changing half of 网络 / 存储卷 / 配置 (resources) for the in-app AI
// (issue #44 phase 2): create / rm / prune, every command built by
// internal/container/resources.go — the same builders the pane's confirmation
// strip uses. Plan-first: without confirm=true and dry_run=false the tool
// returns the command and the plan and changes nothing; the real run is an
// ordinary OpExec carrying RequireApproval.
//
// There is no network prune and no config prune: internal/container exports no
// builder for them, and this file does not write commands of its own.
func init() { RegisterToolProvider(resourceWriteToolProvider) }

func resourceWriteToolProvider(ep ipc.Endpoint) []extension.Callable {
	var cs []extension.Callable
	for _, t := range []struct{ object, action string }{
		{"network", "create"}, {"network", "rm"},
		{"volume", "create"}, {"volume", "rm"}, {"volume", "prune"},
		{"config", "create"}, {"config", "rm"},
	} {
		cs = append(cs, &resourceWriteCallable{ep: ep, object: t.object, action: t.action})
	}
	return cs
}

type resourceWriteCallable struct {
	ep     ipc.Endpoint
	object string // network | volume | config
	action string // create | rm | prune
}

func (c *resourceWriteCallable) Name() string {
	return "ssh_container_" + c.object + "_" + c.action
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

func (c *resourceWriteCallable) Description() string {
	return resourceWriteWhat(c.object, c.action) + "（会修改主机状态）。只支持 docker / podman 的资源名；" +
		"config 是 docker swarm 资源，只有 docker 后端支持。" +
		"默认 dry-run：不带 confirm 只返回将执行的命令与计划，不改动主机；" +
		"真正执行必须 confirm=true 且 dry_run=false，届时走 OpExec + RequireApproval，会先弹出人工审批并写入审计。" + writeParticipationNote
}
func (c *resourceWriteCallable) Meta() extension.ToolMeta {
	return extension.ToolMeta{Kind: extension.ToolKindFunction, Source: extension.HostGo,
		Effects: []admission.Effect{admission.EffectExec, admission.EffectWrite}}
}
func (c *resourceWriteCallable) Schema() map[string]any {
	props := map[string]any{
		"host":    map[string]any{"type": "string", "description": "主机别名"},
		"backend": backendProp(),
		"confirm": confirmProp(),
		"dry_run": dryRunProp(),
	}
	required := []any{"host"}
	if c.action != "prune" {
		props["name"] = map[string]any{"type": "string", "description": c.object + " 名字（字母、数字、_ . -，不能以 - 开头）"}
		required = append(required, "name")
	}
	if c.action == "create" {
		if c.object != "config" {
			props["driver"] = map[string]any{"type": "string", "description": "驱动（可选；不填用运行时默认），例如 bridge / local"}
		}
	}
	if c.object == "network" && c.action == "create" {
		props["subnet"] = map[string]any{"type": "string", "description": "子网 CIDR（可选），例如 172.30.0.0/16"}
	}
	if c.object == "config" && c.action == "create" {
		props["path"] = map[string]any{"type": "string", "description": "主机上的配置文件路径（内容由主机上的 docker 读取）"}
		required = append(required, "path")
	}
	return map[string]any{"type": "object", "properties": props, "required": required}
}

func (c *resourceWriteCallable) Run(ctx context.Context, env extension.Run, argsJSON string) (string, error) {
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
	if err := json.Unmarshal([]byte(argsJSON), &a); err != nil {
		return "", fmt.Errorf("%s: %w", c.Name(), err)
	}
	if strings.TrimSpace(a.Host) == "" {
		return "", fmt.Errorf("%s: host is required", c.Name())
	}
	if c.action != "prune" && strings.TrimSpace(a.Name) == "" {
		return "", fmt.Errorf("%s: name is required", c.Name())
	}
	if c.object == "config" && c.action == "create" && strings.TrimSpace(a.Path) == "" {
		return "", fmt.Errorf("%s: path is required", c.Name())
	}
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
	var cmd string
	switch {
	case c.object == "network" && c.action == "create":
		cmd, err = container.NetworkCreateCommand(b, a.Name, a.Driver, a.Subnet)
	case c.object == "network" && c.action == "rm":
		cmd, err = container.NetworkRemoveCommand(b, a.Name)
	case c.object == "volume" && c.action == "create":
		cmd, err = container.VolumeCreateCommand(b, a.Name, a.Driver)
	case c.object == "volume" && c.action == "rm":
		cmd, err = container.VolumeRemoveCommand(b, a.Name)
	case c.object == "volume" && c.action == "prune":
		cmd, err = container.VolumePruneCommand(b)
	case c.object == "config" && c.action == "create":
		cmd, err = container.ConfigCreateCommand(b, a.Name, a.Path)
	case c.object == "config" && c.action == "rm":
		cmd, err = container.ConfigRemoveCommand(b, a.Name)
	default:
		err = fmt.Errorf("unsupported %s %s", c.object, c.action)
	}
	if err != nil {
		return "", fmt.Errorf("%s: %w", c.Name(), err)
	}
	plan := []string{cmd, resourceWriteWhat(c.object, c.action)}
	if c.object == "volume" && c.action == "prune" {
		plan = append(plan, "prune -f 会直接删掉所有未被使用的卷，不可恢复")
	}
	extra := map[string]any{"backend": string(b), "object": c.object, "action": c.action}
	if c.action != "prune" {
		extra["name"] = strings.TrimSpace(a.Name)
	}
	return writeFinish(ctx, c.ep, c.Name(), a.Host, cmd, sid, plan, extra, execute)
}
