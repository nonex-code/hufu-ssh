package ai

import (
	"encoding/json"
	"fmt"
	"sort"
)

// SafeToolName is one safe wrapper exposed to a caller (the AI engine and the
// MCP server share the same list, so a client can never see a name one side
// cannot execute).
type SafeToolName struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

// SafeToolNames lists every safe wrapper with its description, in stable order.
func SafeToolNames() []SafeToolName {
	out := make([]SafeToolName, 0, len(safeBuilders))
	for name, b := range safeBuilders {
		out = append(out, SafeToolName{Name: name, Description: b.desc})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// SafeToolSchema returns the JSON schema of one safe tool.
func SafeToolSchema(name string) (map[string]any, error) {
	b, ok := safeBuilders[name]
	if !ok {
		return nil, fmt.Errorf("unknown safe tool %q", name)
	}
	return b.schema, nil
}

// SafeBuilder reports whether name is one of the safe tools.
func SafeBuilder(name string) bool {
	_, ok := safeBuilders[name]
	return ok
}

// SafePlan is the caller-visible result of planning one safe operation. The
// caller decides whether to send Dry (report only), Guard (read-only checks on
// the host) or Real (after its own approval flow) over an ordinary exec, which
// keeps policy, approval and audit on one path.
type SafePlan struct {
	Tool     string   `json:"tool"`
	Host     string   `json:"host"`
	Confirm  bool     `json:"confirm"`
	DryRun   bool     `json:"dry_run"`
	Plan     []string `json:"plan"`
	Dry      string   `json:"-"`
	Guard    string   `json:"-"`
	Real     string   `json:"-"`
	Backup   string   `json:"backup,omitempty"`
	Rollback string   `json:"rollback,omitempty"`
}

// PlanSafe builds the plan for one safe tool call. The JSON args shape is
// identical to the AI engine's tool arguments, so an MCP client can call the
// same operation with the same payload.
func PlanSafe(name string, argsJSON json.RawMessage) (*SafePlan, error) {
	b, ok := safeBuilders[name]
	if !ok {
		return nil, fmt.Errorf("unknown safe tool %q", name)
	}
	spec, err := b.build(argsJSON)
	if err != nil {
		return nil, err
	}
	spec.Tool = name
	return &SafePlan{
		Tool:     spec.Tool,
		Host:     spec.Host,
		Confirm:  spec.Confirm,
		DryRun:   spec.DryRun,
		Plan:     spec.Plan,
		Dry:      spec.Dry,
		Guard:    spec.Guard,
		Real:     spec.Real,
		Backup:   spec.Backup,
		Rollback: spec.Rollback,
	}, nil
}

// safeBuilder bundles one tool's description, schema and argument builder.
type safeBuilder struct {
	desc   string
	schema map[string]any
	build  safeBuild
}

// safeBuilders is filled by registerSafeTools (tools_safe.go) at init.
var safeBuilders = map[string]*safeBuilder{}

// registerSafeTool adds one tool to the shared registry.
func registerSafeTool(name, desc string, schema map[string]any, build safeBuild) {
	safeBuilders[name] = &safeBuilder{desc: desc, schema: schema, build: build}
}
