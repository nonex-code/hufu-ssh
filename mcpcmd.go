package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/nonex-code/hufu-ssh/internal/mcp"
	"github.com/nonex-code/hufu-ssh/internal/opstools"
	"github.com/nonex-code/hufu-ssh/internal/version"
)

// applyParticipationEnv installs one HUFU_AI_PARTICIPATION value into the
// shared ops gate (opstools.AIParticipation) and returns the mode in force
// afterwards. The value is allow / ask / deny, case-insensitive and trimmed.
//
//   - empty (the variable is not set): nothing is installed here, so the
//     process keeps its default — ask, the same mode a fresh opstools
//     process reads;
//   - invalid: refused with one line on the log (stderr; stdout is the MCP
//     protocol channel); the installed mode is kept (the default ask, unless
//     an earlier call installed one) — a typo never widens the AI reach;
//   - valid: installed and reported.
//
// The MCP process cannot read ai.policy.participation itself: it is the thin
// credential-free proxy and never opens the vault. That is why the value
// travels as an environment variable the host (or the snippet the window
// copies) sets.
func applyParticipationEnv(raw string, logf func(string, ...any)) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return opstools.AIParticipation()
	}
	mode, ok := opstools.ParticipationFromEnv(raw)
	if !ok {
		if logf != nil {
			logf("ignoring HUFU_AI_PARTICIPATION=%q (want allow, ask or deny); keeping %s", raw, opstools.AIParticipation())
		}
		return opstools.AIParticipation()
	}
	if err := opstools.SetAIParticipation(mode); err != nil {
		// ParticipationFromEnv already validated it; keep the guard for the day
		// the two drift apart.
		if logf != nil {
			logf("ignoring HUFU_AI_PARTICIPATION=%q: %v", raw, err)
		}
		return opstools.AIParticipation()
	}
	if logf != nil {
		logf("AI participation %s (from HUFU_AI_PARTICIPATION)", mode)
	}
	return mode
}

// cmdMCP is the AI-facing entry point. It is spawned by the AI host and must
// stay credential free: it only forwards tool calls to the running agent.
func cmdMCP(args []string) int {
	spec := map[string]bool{"endpoint": true, "expose-addr": false, "flat-tools": false}
	f, err := parseFlags(args, spec)
	if err != nil {
		fatalf("%v", err)
	}
	if len(f.pos) > 0 {
		fatalf("unexpected argument %q", f.pos[0])
	}
	ep, err := endpointFor(f)
	if err != nil {
		fatalf("%v", err)
	}

	// stdout is the protocol channel; every diagnostic goes to stderr.
	lg := log.New(os.Stderr, "hufu-ssh mcp: ", log.LstdFlags)

	// The configured global AI participation (ai.policy.participation) lives in
	// the vault this process must never open, so the host hands the effective
	// value over in HUFU_AI_PARTICIPATION (the window's copied MCP config
	// carries it). Unset leaves the default ask; an unknown value is reported
	// on stderr and ignored — ask never lets a dry_run=false call through, so a
	// typo cannot widen the AI's reach.
	applyParticipationEnv(os.Getenv("HUFU_AI_PARTICIPATION"), lg.Printf)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	srv := mcp.New(mcp.Config{
		Endpoint:   ep,
		ExposeAddr: f.bool("expose-addr"),
		// --flat-tools restores the old flat tool list (48 tools, ssh_upload
		// and ssh_download separate) for a host or prompt built against it.
		FlatTools: f.bool("flat-tools"),
		Version:   version.Value,
		Log:       lg,
		Ensure: func(ctx context.Context) error {
			if err := ensureAgent(ctx, ep); err != nil {
				return fmt.Errorf("%s", unlockMessage(err))
			}
			return nil
		},
	})
	if err := srv.Serve(ctx, os.Stdin, os.Stdout); err != nil {
		lg.Printf("stopped: %v", err)
		return 1
	}
	return 0
}
