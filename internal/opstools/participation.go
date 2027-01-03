package opstools

import (
	"fmt"
	"strings"
	"sync"

	"github.com/nonex-code/hufu-ssh/internal/checks"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// The global AI participation (issue #44 phase 2): how far the AI may go with a
// changing action when the scene or tool declares no `ai` of its own. The three
// values are the same vocabulary a scene's `ai` field uses (checks.AIMode*):
//
//   - ask (default): the AI plans and dry-runs; a human executes in the window.
//   - allow: the AI may execute; every changing step still carries
//     RequireApproval on the daemon's single OpExec path.
//   - deny: the AI does not touch changing actions at all.
//
// The value is process-wide and has one reader (AIParticipation) so the AI
// tools, the shared runbook executor and the window's scene badges cannot
// disagree. It is installed from the configuration (ai.policy.participation)
// by the AI engine and by the window when the catalogue is loaded; a process
// that never installed it (the thin MCP proxy, a test) gets the default ask.
const DefaultAIParticipation = checks.AIModeAsk

var aiParticipation struct {
	mu   sync.RWMutex
	mode string
}

// SetAIParticipation installs the global AI participation from configuration.
// An empty mode resets it to the default (ask); anything outside
// allow/ask/deny is refused, so a typo can never silently widen the AI's reach.
func SetAIParticipation(mode string) error {
	m := strings.ToLower(strings.TrimSpace(mode))
	if m == "" {
		m = DefaultAIParticipation
	}
	if !checks.ValidAIMode(m) {
		return fmt.Errorf("ai participation must be allow, ask or deny (got %q)", mode)
	}
	aiParticipation.mu.Lock()
	aiParticipation.mode = m
	aiParticipation.mu.Unlock()
	return nil
}

// ParticipationFromEnv parses one HUFU_AI_PARTICIPATION value — the channel by
// which the MCP host hands the configured global participation to the
// credential-free MCP process (internal/mcp cannot open the vault). It is
// case-insensitive and trimmed: a valid allow/ask/deny is returned with ok=true;
// empty or unknown returns ok=false, so the caller keeps whatever is installed
// (the default ask) and a typo can never widen the AI's reach.
func ParticipationFromEnv(v string) (string, bool) {
	m := strings.ToLower(strings.TrimSpace(v))
	if !checks.ValidAIMode(m) {
		return "", false
	}
	return m, true
}

// AIParticipation returns the effective global AI participation. The zero
// value (nothing installed) is ask.
func AIParticipation() string {
	aiParticipation.mu.RLock()
	m := aiParticipation.mode
	aiParticipation.mu.RUnlock()
	if m == "" {
		return DefaultAIParticipation
	}
	return m
}

// WriteDecision is the verdict of the participation gate for one changing
// action: whether it may proceed, and when not, the error code and the
// sentence the caller reports.
type WriteDecision struct {
	Mode    string
	Execute bool
	Allowed bool
	Code    string
	Message string
}

// DecideWrite applies the three-state rule to one changing action. execute
// means "this call really changes something" (confirm=true and dry_run=false):
//
//   - deny: refused, whether it is a dry run or a real run;
//   - ask: a dry run (execute=false) is allowed; a real run is refused with the
//     note that a human executes it in the window;
//   - allow: allowed; the caller still sends it as OpExec + RequireApproval.
//
// what names the action for the refusal sentence ("runbook openssh-upgrade",
// "ssh_service_stop", …).
func DecideWrite(mode string, execute bool, what string) WriteDecision {
	if !checks.ValidAIMode(mode) {
		mode = DefaultAIParticipation
	}
	d := WriteDecision{Mode: mode, Execute: execute, Allowed: true}
	switch mode {
	case checks.AIModeDeny:
		d.Allowed = false
		d.Code = proto.ErrBlocked
		d.Message = fmt.Sprintf("AI 参与程度为 deny：AI 不改动主机（%s）；请由人在界面中执行。", what)
	case checks.AIModeAsk:
		if execute {
			d.Allowed = false
			d.Code = proto.ErrBlocked
			d.Message = fmt.Sprintf("AI 参与程度为 ask：AI 只能 dry-run（%s）；真正执行（confirm=true 且 dry_run=false）请由人在界面中执行。", what)
		}
	}
	return d
}

// participationFor is the AI participation gate that applies to one call:
// the installed global (ai.policy.participation) when a model is driving —
// source ai or mcp, or a caller that named no source — and "allow" for a
// human front end (gui, cli). The participation is the AI's limit, never the
// human's: a window talking to the daemon over the mux path (source gui) or a
// script (source cli) saves its own settings and scripts with
// confirm=true/dry_run=false exactly as it always did in-process.
func participationFor(d Deps) string {
	switch d.Source {
	case proto.SourceAI, proto.SourceMCP, "":
		return AIParticipation()
	default:
		return checks.AIModeAllow
	}
}
