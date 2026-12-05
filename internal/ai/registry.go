package ai

import (
	"sync"

	"github.com/go-gocel/gocel/contract"

	"github.com/nonex-code/hufu-ssh/internal/ipc"
)

// ToolProvider contributes callables to the AI engine. Each domain package
// registers one from its init(), with the endpoint its callables need; the
// engine merges them with the built-in SSH and local extensions.
//
// This file is the A3 working copy of the shared hook (contract item 9.2,
// owned by A4). When A4's registry lands, its definition wins.
type ToolProvider func(ep ipc.Endpoint) []contract.Callable

var (
	toolMu        sync.Mutex
	toolProviders []ToolProvider
)

// RegisterToolProvider adds a domain's callables. Init-time registration keeps
// the engine free of imports from every domain.
func RegisterToolProvider(p ToolProvider) {
	if p == nil {
		return
	}
	toolMu.Lock()
	defer toolMu.Unlock()
	toolProviders = append(toolProviders, p)
}

// MergeTools concatenates base with every registered provider's callables,
// keeping the first callable for a name so a duplicate registration cannot
// shadow the built-in tools.
func MergeTools(base []contract.Callable, ep ipc.Endpoint) []contract.Callable {
	toolMu.Lock()
	providers := append([]ToolProvider{}, toolProviders...)
	toolMu.Unlock()

	seen := map[string]bool{}
	out := make([]contract.Callable, 0, len(base))
	add := func(c contract.Callable) {
		if c == nil || seen[c.Name()] {
			return
		}
		seen[c.Name()] = true
		out = append(out, c)
	}
	for _, c := range base {
		add(c)
	}
	for _, p := range providers {
		for _, c := range p(ep) {
			add(c)
		}
	}
	return out
}

// RegisteredToolNames lists the tool names providers contribute, for tests and
// diagnostics.
func RegisteredToolNames(ep ipc.Endpoint) []string {
	toolMu.Lock()
	providers := append([]ToolProvider{}, toolProviders...)
	toolMu.Unlock()
	var names []string
	for _, p := range providers {
		for _, c := range p(ep) {
			names = append(names, c.Name())
		}
	}
	return names
}
