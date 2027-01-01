package ai

import (
	"context"
	"encoding/json"

	"github.com/go-gocel/gocel/admission"
	"github.com/go-gocel/gocel/extension"

	"github.com/nonex-code/hufu-ssh/internal/ipc"
	"github.com/nonex-code/hufu-ssh/internal/opstools"
)

// The changing tools of the 服务 / 定时任务 / 防火墙 / 容器 / 镜像 / 资源 / compose
// surfaces (issue #44 phase 2). The behaviour lives in internal/opstools — the
// same code the MCP catalog (hufu_op) runs — so the two faces share one
// implementation: one set of commands (all from the exported builders of
// internal/systemd, internal/cronjobs, internal/firewall and
// internal/container), one plan shape, one participation gate and one wording.
// This file is only the callable adapter: name, description, schema and Run
// come straight from the shared spec.
//
// The provider is separate from the read-only providers so the read-only
// registration tests keep their exact tool counts.
func init() { RegisterToolProvider(writeOpsToolProvider) }

func writeOpsToolProvider(ep ipc.Endpoint) []extension.Callable {
	names := opstools.WriteNames()
	cs := make([]extension.Callable, 0, len(names))
	for _, n := range names {
		cs = append(cs, &writeOpCallable{ep: ep, name: n})
	}
	return cs
}

// crontabWriteMaxBytes is the size limit the shared ssh_crontab_write enforces,
// kept here so the AI tests can refer to it.
const crontabWriteMaxBytes = opstools.CrontabWriteMaxBytes

type writeOpCallable struct {
	ep   ipc.Endpoint
	name string
}

func (c *writeOpCallable) Name() string { return c.name }

func (c *writeOpCallable) Description() string {
	desc, _, _ := opstools.WriteSpec(c.name)
	return desc
}

func (c *writeOpCallable) Meta() extension.ToolMeta {
	// A read-only shared operation (script_list, …) is a read; a local-config
	// write never runs a command, so it carries the write effect only; the
	// remote ones run a command and change the host.
	if !opstools.WriteChanges(c.name) {
		return extension.ToolMeta{Kind: extension.ToolKindFunction, Source: extension.HostGo,
			Effects: []admission.Effect{admission.EffectRead}}
	}
	effects := []admission.Effect{admission.EffectWrite}
	if opstools.WriteExec(c.name) {
		effects = append([]admission.Effect{admission.EffectExec}, effects...)
	}
	return extension.ToolMeta{Kind: extension.ToolKindFunction, Source: extension.HostGo, Effects: effects}
}

func (c *writeOpCallable) Schema() map[string]any {
	_, schema, _ := opstools.WriteSpec(c.name)
	return schema
}

func (c *writeOpCallable) Run(ctx context.Context, env extension.Run, argsJSON string) (string, error) {
	r := opstools.WriteOp(ctx, aiOpsDeps(c.ep, runSessionID(env)), c.name, json.RawMessage(argsJSON))
	return aiOpsReply(c.name, r)
}
