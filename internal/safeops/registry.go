package safeops

import (
	"encoding/json"
	"fmt"
	"sort"
)

// Build turns one tool's JSON arguments into a plan. A builder never touches
// a host: it validates locally and produces the scripts to run.
type Build func(raw json.RawMessage) (Spec, error)

// Name is one registry entry: the tool name and the description a model or an
// operator reads. The AI tool suffix and the MCP prompt suffix are added by
// those layers, never stored here (plan-3 §2.7-2).
type Name struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

type builder struct {
	desc   string
	schema map[string]any
	build  Build
}

// registry is filled by registerSafeTools (init.go) at init.
var registry = map[string]*builder{}

// Register adds one tool to the shared registry.
func Register(name, desc string, schema map[string]any, build Build) {
	registry[name] = &builder{desc: desc, schema: schema, build: build}
}

// Names lists every safe wrapper with its description, in stable order.
func Names() []Name {
	out := make([]Name, 0, len(registry))
	for name, b := range registry {
		out = append(out, Name{Name: name, Description: b.desc})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Schema returns the JSON schema of one safe tool.
func Schema(name string) (map[string]any, error) {
	b, ok := registry[name]
	if !ok {
		return nil, fmt.Errorf("unknown safe tool %q", name)
	}
	return b.schema, nil
}

// Describe returns the registered description of one safe tool.
func Describe(name string) (string, bool) {
	b, ok := registry[name]
	if !ok {
		return "", false
	}
	return b.desc, true
}

// Known reports whether name is one of the safe tools.
func Known(name string) bool {
	_, ok := registry[name]
	return ok
}

// Plan builds the plan for one safe tool call. The JSON args shape is the
// same for the AI engine, the MCP server, `hufu-ssh safe` and a runbook step,
// so every caller describes the action with the same builder.
func Plan(name string, args json.RawMessage) (*Spec, error) {
	b, ok := registry[name]
	if !ok {
		return nil, fmt.Errorf("unknown safe tool %q", name)
	}
	spec, err := b.build(args)
	if err != nil {
		return nil, err
	}
	spec.Tool = name
	return &spec, nil
}
