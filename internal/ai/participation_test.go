package ai

import (
	"testing"

	"github.com/nonex-code/hufu-ssh/internal/opstools"
)

// participation sets the global AI participation for the rest of the test and
// resets it to the default when the test ends.
func participation(t *testing.T, mode string) {
	t.Helper()
	if err := opstools.SetAIParticipation(mode); err != nil {
		t.Fatalf("SetAIParticipation(%q): %v", mode, err)
	}
	t.Cleanup(func() { _ = opstools.SetAIParticipation("") })
}
