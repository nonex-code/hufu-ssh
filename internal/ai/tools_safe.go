package ai

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/go-gocel/gocel/admission"
	"github.com/go-gocel/gocel/extension"

	"github.com/nonex-code/hufu-ssh/internal/ipc"
	"github.com/nonex-code/hufu-ssh/internal/safeops"
)

// Safe wrappers are a plan-first layer over ssh_exec. The action definitions
// (schema, guard, real script, backup, rollback) live in internal/safeops;
// this file is only the gocel-facing shell: it declares the callables and
// forwards a Run to the daemon over the ordinary exec path, so policy,
// approval and audit keep their single path. A tool never changes the remote
// host unless the caller sets confirm=true and dry_run=false.
func init() {
	RegisterToolProvider(safeToolProvider)
}

func safeToolProvider(ep ipc.Endpoint) []extension.Callable {
	names := safeops.Names()
	out := make([]extension.Callable, 0, len(names))
	for _, n := range names {
		out = append(out, &safeToolCallable{ep: ep, name: n.Name})
	}
	return out
}

type safeToolCallable struct {
	ep   ipc.Endpoint
	name string
}

func (c *safeToolCallable) Name() string { return c.name }
func (c *safeToolCallable) Description() string {
	if desc, ok := safeops.Describe(c.name); ok {
		return desc + " 默认 dry-run；真正执行必须 confirm=true 且 dry_run=false，并走审批与审计。"
	}
	return c.name
}
func (c *safeToolCallable) Meta() extension.ToolMeta {
	return extension.ToolMeta{Kind: extension.ToolKindFunction, Source: extension.HostGo,
		Effects: []admission.Effect{admission.EffectExec, admission.EffectWrite}}
}
func (c *safeToolCallable) Schema() map[string]any {
	if schema, err := safeops.Schema(c.name); err == nil {
		return schema
	}
	return map[string]any{"type": "object", "properties": map[string]any{}}
}
func (c *safeToolCallable) Run(ctx context.Context, env extension.Run, argsJSON string) (string, error) {
	spec, err := safeops.Plan(c.name, json.RawMessage(argsJSON))
	if err != nil {
		return "", fmt.Errorf("%s: %w", c.name, err)
	}
	if spec.Host == "" {
		return "", fmt.Errorf("%s: host is required", c.name)
	}
	execute := spec.Confirm && !spec.DryRun
	script := spec.Dry
	if execute {
		script = safeops.LinuxGuard + spec.Real
	} else if spec.Guard != "" {
		// Dry-run executes the read-only guard so the caller sees the guards'
		// actual verdicts (symlink resolution, device checks, availability)
		// instead of a bare plan echo. The builders put every destructive
		// step in Real, never in Guard, so this cannot change the host.
		script = safeops.LinuxGuard + spec.Guard
	}
	run, err := runSSHCommandMeta(ctx, c.ep, c.name, spec.Host, script, execute, runSessionID(env))
	if err != nil {
		return "", err
	}
	res := map[string]any{
		"tool":              c.name,
		"dry_run":           !execute,
		"plan":              spec.Plan,
		"output":            run.Out,
		"backup":            spec.Backup,
		"rollback":          spec.Rollback,
		"exit_code":         run.ExitCode,
		"truncated":         run.Truncated,
		"duration_ms":       run.DurationMs,
		"approval_required": execute,
	}
	b, _ := json.MarshalIndent(res, "", "  ")
	return string(b), nil
}
