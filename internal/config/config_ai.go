package config

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/appdir"
)

// AIConfig holds the settings for the embedded AI Copilot.
type AIConfig struct {
	Endpoint string   `json:"endpoint"`
	APIKey   string   `json:"api_key"` // env:NAME | file:PATH | literal
	Timeout  Duration `json:"timeout"`

	Models      []AIModel `json:"models"`
	ActiveModel string    `json:"active_model"`

	Policy  AIPolicy  `json:"policy"`
	Context AIContext `json:"context"`
	Memory  AIMemory  `json:"memory"`

	Enabled bool `json:"enabled"`

	// Auditing is not something the AI gets to switch off: the daemon records
	// every request that reaches it. A vault written by an older build may still
	// carry "ai.audit"; it is deliberately not a field here, so the next save
	// drops it (F4.4.6: no settings without a runtime effect).
	rawAPIKey string
}

// AIModel is one configured LLM model with its own parameters.
type AIModel struct {
	ID          string  `json:"id"`
	Temperature float64 `json:"temperature"`
	MaxTokens   int     `json:"max_tokens"`
}

// ActiveModelConfig returns the config for the currently active model.
func (c *AIConfig) ActiveModelConfig() AIModel {
	for _, m := range c.Models {
		if m.ID == c.ActiveModel {
			return m
		}
	}
	if len(c.Models) > 0 {
		return c.Models[0]
	}
	return AIModel{Temperature: 0.3, MaxTokens: 4096}
}

// APIKeyRef returns the form the user wrote.
func (c *AIConfig) APIKeyRef() string {
	if c.rawAPIKey != "" {
		return c.rawAPIKey
	}
	return c.APIKey
}

// MarshalJSON restores the indirection when the key was written that way.
func (c *AIConfig) MarshalJSON() ([]byte, error) {
	type plain AIConfig
	out := plain(*c)
	if c.rawAPIKey != "" {
		out.APIKey = c.rawAPIKey
	}
	return json.Marshal(out)
}

// AIPolicy controls how the AI may execute commands.
type AIPolicy struct {
	Approval      string `json:"approval"` // auto | elevate | always
	MaxConcurrent int    `json:"max_concurrent"`
	// Terminal is what the AI may do with the terminal the human is looking
	// at: fill the input line (default), fill and execute after one
	// confirmation, or nothing at all. Bytes written into a live shell bypass
	// the daemon's policy and approval gate, so the only way in is this
	// setting, and its default never presses Enter.
	Terminal string `json:"terminal"` // fill | execute | off
	// Participation is the global "AI 参与程度" (issue #44 phase 2): how far
	// the AI may go with a changing ops scene or write tool when the scene
	// declares no `ai` of its own. ask (default) lets it plan and dry-run and
	// leaves the real run to a human; allow lets it execute (still through
	// RequireApproval); deny keeps it out entirely.
	Participation string `json:"participation"` // allow | ask | deny
	// ConfirmWindow is how long a human's yes to a host's「AI 连接时需要确认」
	// lasts. Hosts may override it with ai_confirm_window; default 15m.
	ConfirmWindow Duration `json:"confirm_window"`
}

// AI participation modes (ai.policy.participation). They are the same three
// values a scene's `ai` field accepts (checks.AIModeAllow / Ask / Deny).
const (
	AIParticipationAllow = "allow"
	AIParticipationAsk   = "ask"
	AIParticipationDeny  = "deny"
)

// AI cockpit terminal modes (ai.policy.terminal).
const (
	// TerminalFill puts the text on the terminal's input line and leaves the
	// Enter key to the human.
	TerminalFill = "fill"
	// TerminalExecute may send the Enter as well, after one confirmation.
	TerminalExecute = "execute"
	// TerminalOff keeps the AI out of the terminal entirely.
	TerminalOff = "off"
)

// AIContext controls what information the AI can see.
//
// There is no block of the screen's recent lines any more: a turn asks for
// what it needs through terminal_exec, which answers with the command's
// output, instead of reading a block of screen lines every time. An old config
// file that still writes the retired recent-output keys loads fine
// (encoding/json ignores unknown keys) and they are dropped on the next save.
type AIContext struct {
	IncludeServerInfo bool `json:"include_server_info"`
	IncludeHealth     bool `json:"include_health"`
}

// AIMemory controls the long-term memory file.
type AIMemory struct {
	Enabled bool   `json:"enabled"`
	Path    string `json:"path"`
}

const (
	memoryFileName = "ai-memory.md"
	// legacyAppDirName is the pre-rename data directory. It is only used to
	// move an existing vault's memory path to the new default.
	legacyAppDirName = ".ai-ssh"
)

// memoryPathPlaceholder is replaced by EmptyPayload with the real memory file.
const memoryPathPlaceholder = `"__HUFU_MEMORY_PATH__"`

// defaultMemoryPath is the AI memory file in the app's data directory. The
// folder comes from appdir, so its name is not repeated in config defaults.
// Forward slashes keep the stored path portable between platforms.
func defaultMemoryPath() string {
	return "~/" + appdir.Name + "/" + memoryFileName
}

// legacyMemoryPath reports the pre-rename default, so an existing vault does
// not keep writing the memory file into the old folder.
func legacyMemoryPath(p string) bool {
	p = strings.TrimSpace(p)
	return filepath.Base(p) == memoryFileName && filepath.Base(filepath.Dir(p)) == legacyAppDirName
}

// prepareAI fills in AI defaults and resolves references.
func (c *Config) prepareAI() error {
	ai := c.AI
	if ai.Endpoint == "" {
		ai.Endpoint = "https://api.openai.com/v1"
	}
	if ai.Timeout == 0 {
		ai.Timeout = Duration(120 * time.Second)
	}
	if len(ai.Models) == 0 {
		ai.Models = []AIModel{{ID: "gpt-4o", Temperature: 0.3, MaxTokens: 4096}}
	}
	if ai.ActiveModel == "" && len(ai.Models) > 0 {
		ai.ActiveModel = ai.Models[0].ID
	}
	// Fill defaults for each model.
	for i := range ai.Models {
		if ai.Models[i].Temperature == 0 {
			ai.Models[i].Temperature = 0.3
		}
		if ai.Models[i].MaxTokens <= 0 {
			ai.Models[i].MaxTokens = 4096
		}
	}
	if ai.Policy.Approval == "" {
		ai.Policy.Approval = ApprovalAuto
	}
	if ai.Policy.Terminal == "" {
		ai.Policy.Terminal = TerminalFill
	}
	if ai.Policy.Participation == "" {
		ai.Policy.Participation = AIParticipationAsk
	}
	if ai.Policy.MaxConcurrent <= 0 {
		ai.Policy.MaxConcurrent = 5
	}
	if ai.Policy.ConfirmWindow == 0 {
		ai.Policy.ConfirmWindow = Duration(DefaultAIConfirmWindow)
	}
	if ai.Memory.Path == "" || legacyMemoryPath(ai.Memory.Path) {
		ai.Memory.Path = defaultMemoryPath()
	}
	ai.Memory.Path = c.expand(ai.Memory.Path)

	// Resolve API key reference.
	if strings.HasPrefix(ai.APIKey, "env:") || strings.HasPrefix(ai.APIKey, "file:") {
		ai.rawAPIKey = ai.APIKey
		resolved, err := c.resolve(ai.APIKey)
		if err != nil {
			return fmt.Errorf("ai.api_key: %w", err)
		}
		ai.APIKey = resolved
		c.addSecret(resolved)
	}

	if err := validateApproval("ai.policy.approval", ai.Policy.Approval); err != nil {
		return err
	}
	if err := validateTerminal("ai.policy.terminal", ai.Policy.Terminal); err != nil {
		return err
	}
	if err := validateParticipation("ai.policy.participation", ai.Policy.Participation); err != nil {
		return err
	}
	return validateConfirmWindow("ai.policy.confirm_window", ai.Policy.ConfirmWindow)
}

// validateParticipation mirrors validateTerminal for the global AI
// participation (allow / ask / deny).
func validateParticipation(field, mode string) error {
	switch mode {
	case AIParticipationAllow, AIParticipationAsk, AIParticipationDeny:
		return nil
	}
	return fmt.Errorf("%s must be allow, ask or deny (got %q)", field, mode)
}

// validateTerminal mirrors validateApproval for the cockpit's terminal mode.
func validateTerminal(field, mode string) error {
	switch mode {
	case TerminalFill, TerminalExecute, TerminalOff:
		return nil
	}
	return fmt.Errorf("%s must be fill, execute or off (got %q)", field, mode)
}
