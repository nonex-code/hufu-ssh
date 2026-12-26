package runbook

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

// The GUI's ops pane shows a run while it is going. OnStep must name every step
// as it starts and as it ends, in order, and it must never fire for a step that
// did not run.
func TestOnStepReportsEachStepAsItHappens(t *testing.T) {
	m := &mockHost{}
	r := Runbook{Schema: Schema, ID: "onstep", OnFailure: OnFailureStop, Steps: []Step{
		{Name: "collect", Facts: []string{"os"}},
		writeStep("/etc/motd"),
	}}
	var seen []string
	rep := m.executor("web1", "run-onstep-1").Run(context.Background(), r, Options{
		DryRun: true,
		OnStep: func(index int, state string) {
			seen = append(seen, fmt.Sprintf("%d:%s", index, state))
		},
	})
	if rep.Result != ResultOK {
		t.Fatalf("result = %q (%s)", rep.Result, rep.Error)
	}
	want := []string{
		"0:running", "0:" + StateOK,
		"1:running", "1:" + StateDryRun,
	}
	if strings.Join(seen, " ") != strings.Join(want, " ") {
		t.Fatalf("steps seen = %v, want %v", seen, want)
	}
}

// A failing step stops the run: the steps after it must not be announced.
func TestOnStepStopsWithTheRun(t *testing.T) {
	m := &mockHost{answer: func(c execCall) StepOutput {
		if c.execute {
			return StepOutput{Stdout: "boom\n", ExitCode: 1}
		}
		return StepOutput{Stdout: "ok\n"}
	}}
	r := Runbook{Schema: Schema, ID: "onstep-fail", OnFailure: OnFailureStop, Steps: []Step{
		writeStep("/etc/motd"),
		writeStep("/etc/issue"),
	}}
	var seen []string
	rep := m.executor("web1", "run-onstep-2").Run(context.Background(), r, Options{
		OnStep: func(index int, state string) {
			seen = append(seen, fmt.Sprintf("%d:%s", index, state))
		},
	})
	if rep.Result != ResultFailed {
		t.Fatalf("result = %q, want failed", rep.Result)
	}
	want := []string{"0:running", "0:" + StateFailed}
	if strings.Join(seen, " ") != strings.Join(want, " ") {
		t.Fatalf("steps seen = %v, want %v", seen, want)
	}
	if len(rep.Steps) != 1 {
		t.Fatalf("report has %d steps, want 1", len(rep.Steps))
	}
}
