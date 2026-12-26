package ai

import (
	"encoding/json"

	"github.com/nonex-code/hufu-ssh/internal/safeops"
)

// The registry lives in internal/safeops (which does not import gocel). This
// file keeps the names the AI engine and the MCP server already called.
//
// The MCP server now calls safeops directly, so these adapters have no caller
// inside this repository any more; they stay as the documented compatibility
// surface of package ai (plan-3 §4.4) and are covered by tools_safe_test.go.
// Removing them is a separate, mechanical change.

// SafeToolName is one safe wrapper exposed to a caller (the AI engine and the
// MCP server share the same list, so a client can never see a name one side
// cannot execute).
type SafeToolName struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

// SafeToolNames lists every safe wrapper with its description, in stable order.
func SafeToolNames() []SafeToolName {
	names := safeops.Names()
	out := make([]SafeToolName, 0, len(names))
	for _, n := range names {
		out = append(out, SafeToolName{Name: n.Name, Description: n.Description})
	}
	return out
}

// SafeToolSchema returns the JSON schema of one safe tool.
func SafeToolSchema(name string) (map[string]any, error) {
	return safeops.Schema(name)
}

// SafeBuilder reports whether name is one of the safe tools.
func SafeBuilder(name string) bool {
	return safeops.Known(name)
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
	spec, err := safeops.Plan(name, argsJSON)
	if err != nil {
		return nil, err
	}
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
