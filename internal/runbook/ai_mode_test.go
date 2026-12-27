package runbook

import (
	"strings"
	"testing"

	"github.com/nonex-code/hufu-ssh/internal/checks"
)

// factsStep is the smallest valid step a runbook can carry.
func factsStep(ai string) Step { return Step{Facts: []string{"os"}, AI: ai} }

// The optional ai declaration on a runbook and on a step (issue #44 phase 2):
// step level overrides runbook level, and the steps combine so the strictest
// declaration wins — any deny is deny, else any ask is ask, else allow, else
// the global setting.
func TestRunbookAIModeSynthesis(t *testing.T) {
	cases := []struct {
		name    string
		runbook string
		steps   []string
		global  string
		want    string
	}{
		{"undeclared follows global ask", "", []string{"", ""}, "ask", "ask"},
		{"undeclared follows global allow", "", []string{"", ""}, "allow", "allow"},
		{"undeclared follows global deny", "", []string{"", ""}, "deny", "deny"},
		{"undeclared with empty global is ask", "", []string{""}, "", "ask"},
		{"runbook allow", "allow", []string{""}, "ask", "allow"},
		{"runbook ask", "ask", []string{""}, "allow", "ask"},
		{"runbook deny", "deny", []string{""}, "allow", "deny"},
		{"step ask beats runbook allow", "allow", []string{"", "ask"}, "allow", "ask"},
		{"step deny beats runbook allow", "allow", []string{"ask", "deny"}, "allow", "deny"},
		{"step allow overrides runbook ask", "ask", []string{"allow"}, "ask", "allow"},
		{"step allow overrides runbook deny", "deny", []string{"allow"}, "allow", "allow"},
		{"runbook deny inherited by an undeclared step", "deny", []string{"allow", ""}, "allow", "deny"},
		{"step ask beats step allow", "", []string{"allow", "ask"}, "allow", "ask"},
		{"global deny applies when nothing is declared", "", []string{""}, "deny", "deny"},
		{"a step declaration beats global deny", "", []string{"allow"}, "deny", "allow"},
	}
	for _, c := range cases {
		r := Runbook{Schema: Schema, ID: "t", Steps: nil}
		r.AI = c.runbook
		for _, s := range c.steps {
			r.Steps = append(r.Steps, factsStep(s))
		}
		if got := AIMode(r, c.global); got != c.want {
			t.Errorf("%s: AIMode(%q, steps=%v, global=%q) = %q, want %q", c.name, c.runbook, c.steps, c.global, got, c.want)
		}
	}
}

// A runbook with no steps is never valid, but AIMode stays total: the runbook
// level and the global setting decide.
func TestRunbookAIModeWithoutSteps(t *testing.T) {
	if got := AIMode(Runbook{AI: "allow"}, "deny"); got != checks.AIModeAllow {
		t.Fatalf("AIMode = %q, want allow", got)
	}
	if got := AIMode(Runbook{}, "allow"); got != checks.AIModeAllow {
		t.Fatalf("AIMode = %q, want allow", got)
	}
}

// Validate refuses an unknown ai on the runbook and on a step, and accepts the
// three declared values plus the empty one.
func TestRunbookAIValidation(t *testing.T) {
	base := func() Runbook {
		return Runbook{Schema: Schema, ID: "t", Steps: []Step{{Facts: []string{"os"}}}}
	}
	for _, mode := range []string{"", checks.AIModeAllow, checks.AIModeAsk, checks.AIModeDeny} {
		r := base()
		r.AI = mode
		if err := Validate(r); err != nil {
			t.Errorf("runbook ai=%q refused: %v", mode, err)
		}
		r = base()
		r.Steps[0].AI = mode
		if err := Validate(r); err != nil {
			t.Errorf("step ai=%q refused: %v", mode, err)
		}
	}
	r := base()
	r.AI = "sometimes"
	if err := Validate(r); err == nil {
		t.Error("runbook with an invalid ai validated")
	}
	r = base()
	r.Steps[0].AI = "always"
	err := Validate(r)
	if err == nil {
		t.Fatal("step with an invalid ai validated")
	}
	if !strings.Contains(err.Error(), "step 1") || !strings.Contains(err.Error(), "ai") {
		t.Fatalf("error does not name the step and the field: %v", err)
	}
}
