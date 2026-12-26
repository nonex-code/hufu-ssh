package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// Acceptance: `run <host> <runbook> --dry-run` prints a complete plan for every
// built-in runbook and changes nothing.
func TestRunEveryBuiltInRunbookDryRuns(t *testing.T) {
	ep, _ := safeCLIDaemon(t, func(req proto.Request) proto.Response {
		if strings.HasPrefix(req.Command[0], "printf '## hufu-facts:os") {
			return okHandler(factsGolden)(req)
		}
		return okHandler("guard verdict\n")(req)
	})
	for _, name := range []string{"openssh-upgrade", "ssh-hardening", "cve-remediate", "account-rotate"} {
		code, out := captureStdout(t, func() int {
			return run([]string{"run", "web1", name, "--dry-run", "--endpoint", ep.Addr})
		})
		if code != 0 {
			t.Fatalf("%s: exit = %d, out = %s", name, code, out)
		}
		var rep runReport
		if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &rep); err != nil {
			t.Fatalf("%s: stdout is not JSON: %v (%q)", name, err, out)
		}
		if rep.Result != "ok" || rep.Rollback != "none" {
			t.Fatalf("%s: report = %+v", name, rep)
		}
		for i, s := range rep.Steps {
			if s.Kind == "safe" && s.Backup == "" && s.Safe != "ssh_safe_package" && s.Safe != "ssh_safe_service" {
				t.Fatalf("%s step %d (%s) has no backup: %+v", name, i, s.Safe, s)
			}
			if s.Kind == "check" && s.State != "ok" {
				t.Fatalf("%s step %d check did not pass against the fixture: %+v", name, i, s)
			}
		}
	}
}
