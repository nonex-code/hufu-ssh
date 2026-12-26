package main

import (
	"context"
	"strings"

	"github.com/nonex-code/hufu-ssh/internal/container"
	"github.com/nonex-code/hufu-ssh/internal/ipc"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// cmdContainer serves the read-only container commands (issue #12, M1):
//
//	hufu-ssh container ps <host> [--all] [--backend docker|podman]
//	hufu-ssh container logs <host> <name> [--tail 200] [--backend ...]
//	hufu-ssh container images <host> [--backend ...]
//
// Each one is an ordinary proto.OpExec, so policy, approval and the audit
// trail apply exactly as they do to `hufu-ssh exec`. The reply is the same one
// JSON object on stdout; stdout carries the remote command's raw text (the
// tab separated --format output), not a list this side re-encoded: turning it
// into a JSON array would mean changing the wire format, which is out of
// scope for M1.
func cmdContainer(args []string) int {
	if len(args) == 0 {
		return failResp(proto.OpExec, proto.ErrUsage,
			"usage: hufu-ssh container ps|logs|images <host> [--endpoint ADDR]")
	}
	action := args[0]
	spec := map[string]bool{"tail": true, "all": false, "endpoint": true, "backend": true}
	f, err := parseFlags(args[1:], spec)
	if err != nil {
		return failResp(proto.OpExec, proto.ErrUsage, err.Error())
	}
	switch action {
	case "ps", "images":
		if len(f.pos) != 1 {
			return failResp(proto.OpExec, proto.ErrUsage,
				"usage: hufu-ssh container "+action+" <host> [--backend docker|podman] [--endpoint ADDR]")
		}
	case "logs":
		if len(f.pos) != 2 {
			return failResp(proto.OpExec, proto.ErrUsage,
				"usage: hufu-ssh container logs <host> <name> [--tail 200] [--backend docker|podman] [--endpoint ADDR]")
		}
	default:
		return failResp(proto.OpExec, proto.ErrUsage,
			"unknown container action "+action+"; want ps, logs or images")
	}
	ep, err := endpointFor(f)
	if err != nil {
		return failResp(proto.OpExec, proto.ErrConfig, err.Error())
	}
	host := f.pos[0]
	ctx := context.Background()

	backend, probe, errResp, ok := containerResolveBackend(ctx, ep, host, f.str("backend", ""))
	if !ok {
		return emit(errResp)
	}
	if backend == "" {
		// No docker/podman on the host: nothing is sent, and the answer is a
		// plain ok with the hint on stderr, so the exit code is still 0.
		return emit(containerNoBackendResponse(host, probe))
	}

	var cmd string
	switch action {
	case "ps":
		cmd, err = container.ListCommand(backend, f.bool("all"))
	case "logs":
		cmd, err = container.LogsCommand(backend, f.pos[1], f.int("tail", 0))
	default:
		cmd, err = container.ImagesCommand(backend)
	}
	if err != nil {
		return failResp(proto.OpExec, proto.ErrUnsupported, err.Error())
	}
	req := proto.Request{
		Op:      proto.OpExec,
		Host:    host,
		Source:  proto.SourceCLI,
		Command: []string{cmd},
	}
	if action == "logs" {
		// Keep the end of the log when the byte cap is hit.
		req.Tail = true
	}
	return emit(callAgent(ctx, ep, req))
}

// containerResolveBackend returns the backend to use: --backend when given,
// else the first of docker then podman found by one probe. A backend of ""
// with ok true means the probe found none to list with.
func containerResolveBackend(ctx context.Context, ep ipc.Endpoint, host, want string) (container.Backend, container.ProbeResult, proto.Response, bool) {
	if w := strings.TrimSpace(want); w != "" && !strings.EqualFold(w, "auto") {
		b, err := container.ParseBackend(w)
		if err != nil {
			return "", container.ProbeResult{}, proto.Response{
				OK: false, Action: proto.OpExec, Host: host,
				Error: &proto.Error{Code: proto.ErrUsage, Message: err.Error()},
			}, false
		}
		return b, container.ProbeResult{}, proto.Response{}, true
	}
	resp := callAgent(ctx, ep, proto.Request{
		Op:      proto.OpExec,
		Host:    host,
		Source:  proto.SourceCLI,
		Command: []string{container.ProbeCommand()},
	})
	if resp.Error != nil {
		return "", container.ProbeResult{}, resp, false
	}
	if resp.ExitCode != nil && *resp.ExitCode != 0 {
		return "", container.ProbeResult{}, resp, false
	}
	probe := container.ParseProbe(resp.Stdout)
	if b, ok := probe.Pick(); ok {
		return b, probe, proto.Response{}, true
	}
	return "", probe, proto.Response{}, true
}

// containerNoBackendResponse is the "nothing to list with" answer: ok true,
// empty stdout, the hint on stderr (proto.Response keeps them apart), exit 0.
func containerNoBackendResponse(host string, probe container.ProbeResult) proto.Response {
	zero := 0
	hint := "no docker / podman / kubectl found on " + host +
		"; install one on the host or pass --backend with a supported runtime"
	if probe.Available[container.BackendKubectl] {
		hint = "kubectl was found on " + host +
			", but M1 container commands only read docker and podman"
	}
	return proto.Response{
		OK:       true,
		Action:   proto.OpExec,
		Host:     host,
		ExitCode: &zero,
		Stderr:   hint + "\n",
	}
}
