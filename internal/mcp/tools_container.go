package mcp

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/nonex-code/hufu-ssh/internal/client"
	"github.com/nonex-code/hufu-ssh/internal/container"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// containerToolDefs is the MCP side of the container tools (issue #12): the
// M1 read-only trio here, the M2 write tools and ssh_k8s_get from
// containerWriteToolDefs. Every call is an ordinary OpExec with Source=mcp and
// the tool name in the audit trail, built by internal/container, so the
// daemon's policy, approval gate and audit trail see exactly what the CLI and
// the AI panel produce.
func containerToolDefs() []tool {
	return append([]tool{
		{
			Name: "ssh_container_list",
			Description: "List the containers on a configured server (the equivalent of docker ps -a, read-only). " +
				"Stopped containers are included unless all=false. backend defaults to auto: one probe runs " +
				"first and docker wins over podman. Returns JSON with ok, host, backend, count and containers[] " +
				"(id, name, image, state, status, ports, created). A host with no docker or podman answers ok:true " +
				"with an empty list and a note saying so. Nothing is started, stopped or removed.",
			InputSchema: object(map[string]any{
				"host":    str("Server alias from ssh_hosts."),
				"backend": str("Container backend: docker | podman | auto (default auto)."),
				"all":     map[string]any{"type": "boolean", "description": "Include stopped containers (default true)."},
			}, "host"),
		},
		{
			Name: "ssh_container_logs",
			Description: "Read the last N lines of one container's log (read-only, not logs -f). name is the " +
				"container name or id; it is single-quoted and escaped before it reaches the remote shell, so it " +
				"cannot inject a second command. Returns the log text.",
			InputSchema: object(map[string]any{
				"host":    str("Server alias from ssh_hosts."),
				"name":    str("Container name or id."),
				"tail":    map[string]any{"type": "integer", "description": "How many lines to read (default 200, at most 5000)."},
				"backend": str("Container backend: docker | podman | auto (default auto)."),
			}, "host", "name"),
		},
		{
			Name: "ssh_container_images",
			Description: "List the local container images on a configured server (read-only). Returns JSON with ok, " +
				"host, backend, count and images[] (id, repo_tag, size). backend defaults to auto: one probe runs " +
				"first and docker wins over podman.",
			InputSchema: object(map[string]any{
				"host":    str("Server alias from ssh_hosts."),
				"backend": str("Container backend: docker | podman | auto (default auto)."),
			}, "host"),
		},
	}, append(append(containerWriteToolDefs(), k8sToolDefs()...), composeToolDefs()...)...)
}

// callContainerTool handles the container tools. handled is false for every
// other name, so the server's dispatch can delegate.
func (s *Server) callContainerTool(ctx context.Context, name string, raw json.RawMessage) (any, *rpcError, bool) {
	var action, composeAction string
	switch name {
	case "ssh_container_list", "ssh_container_logs", "ssh_container_images", "ssh_k8s_get",
		"ssh_k8s_logs", "ssh_k8s_describe", "ssh_k8s_scale", "ssh_k8s_rollout_restart", "ssh_k8s_delete":
	case "ssh_compose_ls":
		composeAction = "ls"
	case "ssh_compose_ps":
		composeAction = "ps"
	case "ssh_compose_logs":
		composeAction = "logs"
	case "ssh_compose_up":
		composeAction = "up"
	case "ssh_compose_down":
		composeAction = "down"
	case "ssh_compose_restart":
		composeAction = "restart"
	case "ssh_container_start":
		action = "start"
	case "ssh_container_stop":
		action = "stop"
	case "ssh_container_restart":
		action = "restart"
	case "ssh_container_rm":
		action = "rm"
	default:
		return nil, nil, false
	}
	if err := s.ensure(ctx); err != nil {
		return ensureError(err), nil, true
	}
	switch {
	case action != "":
		return s.containerWrite(ctx, name, action, raw), nil, true
	case composeAction != "":
		return s.composeTool(ctx, name, composeAction, raw), nil, true
	case name == "ssh_k8s_get":
		return s.k8sGet(ctx, raw), nil, true
	case strings.HasPrefix(name, "ssh_k8s_"):
		return s.k8sTool(ctx, name, raw), nil, true
	case name == "ssh_container_list":
		return s.containerList(ctx, raw), nil, true
	case name == "ssh_container_logs":
		return s.containerLogs(ctx, raw), nil, true
	default:
		return s.containerImages(ctx, raw), nil, true
	}
}

// containerExec sends one command and renders the daemon's own response when
// the request or the remote command failed, so the caller keeps the protocol
// error code and the exit code instead of a blank result.
func (s *Server) containerExec(ctx context.Context, tool, host, command string, tail bool) (proto.Response, any, bool) {
	resp := client.Call(ctx, s.cfg.Endpoint, proto.Request{
		Op:        proto.OpExec,
		Host:      host,
		Source:    proto.SourceMCP,
		Tool:      tool,
		SessionID: s.sid,
		Command:   []string{command},
		Tail:      tail,
		MaxBytes:  1 << 20,
	})
	if resp.Error != nil {
		return resp, s.render(resp), false
	}
	if resp.ExitCode != nil && *resp.ExitCode != 0 {
		return resp, s.render(resp), false
	}
	return resp, nil, true
}

// containerPick resolves the backend: an explicit one is used as is, "auto"
// or empty runs one probe and takes docker then podman. A backend of "" with
// ok true means the probe found nothing to list with.
func (s *Server) containerPick(ctx context.Context, tool, host, want string) (container.Backend, container.ProbeResult, any, bool) {
	if w := strings.TrimSpace(want); w != "" && !strings.EqualFold(w, "auto") {
		b, err := container.ParseBackend(w)
		if err != nil {
			return "", container.ProbeResult{}, usageResult(err.Error()), false
		}
		return b, container.ProbeResult{}, nil, true
	}
	resp, errResult, ok := s.containerExec(ctx, tool, host, container.ProbeCommand(), false)
	if !ok {
		return "", container.ProbeResult{}, errResult, false
	}
	probe := container.ParseProbe(resp.Stdout)
	b, found := probe.Pick()
	if !found {
		return "", probe, nil, true
	}
	return b, probe, nil, true
}

func containerNoBackendNote(probe container.ProbeResult) string {
	if probe.Available[container.BackendKubectl] {
		return "this host has kubectl; the container list reads docker and podman only (use ssh_k8s_get for the cluster)"
	}
	return "no docker / podman / kubectl found on this host"
}

func containerInternalError(msg string) any {
	return textResult(marshal(map[string]any{
		"ok":    false,
		"error": map[string]any{"code": proto.ErrInternal, "message": msg},
	}), true)
}

func (s *Server) containerList(ctx context.Context, raw json.RawMessage) any {
	var a struct {
		Host    string `json:"host"`
		Backend string `json:"backend"`
		All     *bool  `json:"all"`
	}
	if rerr := decodeArgs(raw, &a); rerr != nil {
		return usageResult(rerr.Message)
	}
	if strings.TrimSpace(a.Host) == "" {
		return usageResult("host is required")
	}
	all := true
	if a.All != nil {
		all = *a.All
	}
	b, probe, errResult, ok := s.containerPick(ctx, "ssh_container_list", a.Host, a.Backend)
	if !ok {
		return errResult
	}
	if b == "" {
		return textResult(marshal(map[string]any{
			"ok":         true,
			"host":       a.Host,
			"count":      0,
			"containers": []container.Container{},
			"note":       containerNoBackendNote(probe),
		}), false)
	}
	cmd, err := container.ListCommand(b, all)
	if err != nil {
		return usageResult(err.Error())
	}
	resp, errResult, ok := s.containerExec(ctx, "ssh_container_list", a.Host, cmd, false)
	if !ok {
		return errResult
	}
	list, err := container.ParseList(b, resp.Stdout)
	if err != nil {
		return containerInternalError(err.Error())
	}
	if list == nil {
		list = []container.Container{}
	}
	return textResult(marshal(map[string]any{
		"ok":         true,
		"host":       a.Host,
		"backend":    string(b),
		"count":      len(list),
		"containers": list,
	}), false)
}

func (s *Server) containerLogs(ctx context.Context, raw json.RawMessage) any {
	var a struct {
		Host    string `json:"host"`
		Name    string `json:"name"`
		Tail    int    `json:"tail"`
		Backend string `json:"backend"`
	}
	if rerr := decodeArgs(raw, &a); rerr != nil {
		return usageResult(rerr.Message)
	}
	if strings.TrimSpace(a.Host) == "" || strings.TrimSpace(a.Name) == "" {
		return usageResult("host and name are required")
	}
	b, probe, errResult, ok := s.containerPick(ctx, "ssh_container_logs", a.Host, a.Backend)
	if !ok {
		return errResult
	}
	if b == "" {
		return textResult(marshal(map[string]any{
			"ok":    false,
			"error": map[string]any{"code": proto.ErrUnsupported, "message": containerNoBackendNote(probe)},
		}), true)
	}
	cmd, err := container.LogsCommand(b, a.Name, a.Tail)
	if err != nil {
		return usageResult(err.Error())
	}
	// Tail keeps the end of the log when the byte cap is hit: the newest lines
	// are the ones a caller asked for.
	resp, errResult, ok := s.containerExec(ctx, "ssh_container_logs", a.Host, cmd, true)
	if !ok {
		return errResult
	}
	return textResult(resp.Stdout, false)
}

func (s *Server) containerImages(ctx context.Context, raw json.RawMessage) any {
	var a struct {
		Host    string `json:"host"`
		Backend string `json:"backend"`
	}
	if rerr := decodeArgs(raw, &a); rerr != nil {
		return usageResult(rerr.Message)
	}
	if strings.TrimSpace(a.Host) == "" {
		return usageResult("host is required")
	}
	b, probe, errResult, ok := s.containerPick(ctx, "ssh_container_images", a.Host, a.Backend)
	if !ok {
		return errResult
	}
	if b == "" {
		return textResult(marshal(map[string]any{
			"ok":     true,
			"host":   a.Host,
			"count":  0,
			"images": []container.Image{},
			"note":   containerNoBackendNote(probe),
		}), false)
	}
	cmd, err := container.ImagesCommand(b)
	if err != nil {
		return usageResult(err.Error())
	}
	resp, errResult, ok := s.containerExec(ctx, "ssh_container_images", a.Host, cmd, false)
	if !ok {
		return errResult
	}
	images, err := container.ParseImages(resp.Stdout)
	if err != nil {
		return containerInternalError(err.Error())
	}
	if images == nil {
		images = []container.Image{}
	}
	return textResult(marshal(map[string]any{
		"ok":      true,
		"host":    a.Host,
		"backend": string(b),
		"count":   len(images),
		"images":  images,
	}), false)
}
