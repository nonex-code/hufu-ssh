package gui

import (
	"strings"
	"testing"

	"github.com/nonex-code/hufu-ssh/internal/checks"
	"github.com/nonex-code/hufu-ssh/internal/runbook"
)

func sampleReport() runbook.Report {
	counts := checks.Counts{Pass: 2, Fail: 1, Warn: 0, Skip: 1}
	return runbook.Report{
		RunID:    "run-x-1",
		Host:     "web1",
		Runbook:  "ssh-hardening",
		Result:   runbook.ResultFailed,
		Rollback: runbook.RollbackPartial,
		Steps: []runbook.StepReport{
			{
				Index: 0, Kind: runbook.KindFacts, Name: "采集事实", State: runbook.StateOK,
				Output:     "facts collected: os=ubuntu 24.04",
				DurationMs: 120,
			},
			{
				Index: 1, Kind: runbook.KindSafe, Safe: "ssh_safe_config_set", Name: "禁止 root 登录",
				State: runbook.StateOK, Plan: []string{"修改 /etc/ssh/sshd_config 的 PermitRootLogin = no"},
				BackupPath: "/var/backups/hufu-ssh/sshd_config.20260101", Rollback: "cp -a <bak> /etc/ssh/sshd_config",
				RollbackState: runbook.RollbackStepDone, Output: "sshd -t ok",
			},
			{
				Index: 2, Kind: runbook.KindCheck, Check: "ssh-hardening-post", State: runbook.StateFailed,
				Counts: &counts, Err: "1 check(s) failed",
				Findings: []checks.Finding{
					{ID: "hardening.no-root-login", Result: checks.Fail, Evidence: `sshd.effective.permitrootlogin = "yes", want eq "no"`},
					{ID: "hardening.config-valid", Result: checks.Pass},
				},
				RollbackState: runbook.RollbackStepManual,
			},
		},
	}
}

func TestRunbookStepTitle(t *testing.T) {
	rep := sampleReport()
	if got := runbookStepTitle(rep.Steps[1]); !strings.Contains(got, "禁止 root 登录") || !strings.HasPrefix(got, "2 · ") {
		t.Fatalf("title = %q", got)
	}
	// With no name the kind and the target are shown.
	sr := runbook.StepReport{Index: 0, Kind: runbook.KindCheck, Check: "ssh-baseline"}
	if got := runbookStepTitle(sr); !strings.Contains(got, "ssh-baseline") {
		t.Fatalf("title = %q", got)
	}
}

func TestRunbookStepArgsMarksDryRun(t *testing.T) {
	sr := runbook.StepReport{Index: 0, Kind: runbook.KindSafe, Safe: "ssh_safe_service", DryRun: true, Plan: []string{"systemctl reload sshd"}}
	args := runbookStepArgs(sr)
	if !strings.Contains(args, "dry-run") || !strings.Contains(args, "systemctl reload sshd") {
		t.Fatalf("args = %q", args)
	}
	if got := runbookStepArgs(runbook.StepReport{Kind: runbook.KindCheck, Check: "ssh-baseline"}); !strings.Contains(got, "ssh-baseline") {
		t.Fatalf("check args = %q", got)
	}
}

func TestRunbookStepResultShowsFindingsBackupAndRollback(t *testing.T) {
	rep := sampleReport()
	backup := runbookStepResult(rep.Steps[1])
	if !strings.Contains(backup, "/var/backups/hufu-ssh/sshd_config.20260101") ||
		!strings.Contains(backup, "回滚") || !strings.Contains(backup, "已自动回滚") {
		t.Fatalf("safe result = %q", backup)
	}
	check := runbookStepResult(rep.Steps[2])
	if !strings.Contains(check, "FAIL hardening.no-root-login") || !strings.Contains(check, "sshd.effective.permitrootlogin") {
		t.Fatalf("check result = %q", check)
	}
	// A passing finding is not repeated as noise.
	if strings.Contains(check, "PASS hardening") {
		t.Fatalf("pass findings should not be listed: %q", check)
	}
	if !strings.Contains(check, "需要人工回滚") || !strings.Contains(check, "错误") {
		t.Fatalf("check result = %q", check)
	}
}

func TestRunbookFooterNamesTheRollbackState(t *testing.T) {
	f := runbookFooter(sampleReport())
	if !strings.Contains(f, "partial") || !strings.Contains(f, "run-x-1") || !strings.Contains(f, "failed") {
		t.Fatalf("footer = %q", f)
	}
}

func TestRunbookPanelState(t *testing.T) {
	p := newRunbookPanel()
	rep := sampleReport()
	p.setReport(rep)
	if len(p.cards) != 3 {
		t.Fatalf("cards = %d", len(p.cards))
	}
	// Only the failed step opens by default, so the reason a run stopped is
	// visible without clicking.
	if p.cards[0].open || p.cards[1].open || !p.cards[2].open {
		t.Fatalf("open states = %+v", p.cards)
	}
	p.setStepState(0, "running")
	if p.live[0] != "running" {
		t.Fatalf("live = %+v", p.live)
	}
	// A finished report clears the live states.
	p.setReport(rep)
	if len(p.live) != 0 {
		t.Fatalf("live after report = %+v", p.live)
	}
	// An empty panel is a valid state (nothing rendered yet).
	empty := newRunbookPanel()
	empty.setReport(runbook.Report{})
	if len(empty.cards) != 0 {
		t.Fatalf("empty cards = %d", len(empty.cards))
	}
}

func TestRunbookStepStatusIcons(t *testing.T) {
	cases := map[string]string{
		runbook.StateOK:     "check",
		runbook.StateFailed: "x",
		runbook.StateDryRun: "pencil",
		"running":           "refresh",
		"":                  "server",
	}
	for state, wantIcon := range cases {
		if _, ic := runbookStepStatus(state); ic != wantIcon {
			t.Fatalf("%q icon = %q, want %q", state, ic, wantIcon)
		}
		if _, ok := iconSet[wantIcon]; !ok {
			t.Fatalf("icon %q is not in the icon set", wantIcon)
		}
	}
}
