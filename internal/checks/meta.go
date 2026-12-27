package checks

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// Optional scene metadata (issue #43). A policy pack, a profile and a runbook
// are all "scenes" of the 运维 platform, and each may carry the same optional
// metadata. Every field is optional: a file written before issue #43 has none
// of them and still loads and validates unchanged.
//
// The category vocabulary is closed. An empty category means "no category
// given": the window falls back to its built-in table (built-in objects) or to
// 自定义 (anything else). A non-empty category outside the list is refused by
// validation rather than guessed, so a typo in a hand-written file is reported
// instead of silently filed under the wrong heading.

// Categories of a scene.
const (
	CategoryCheckup    = "体检"
	CategoryPatrol     = "巡检"
	CategoryCompliance = "合规"
	CategoryUpgrade    = "升级"
	CategoryVuln       = "漏洞"
	CategoryHardening  = "加固"
	CategoryAccount    = "账号"
	CategoryCustom     = "自定义"
)

// Categories is the closed category list, in the order the filter chips show.
var Categories = []string{
	CategoryCheckup, CategoryPatrol, CategoryCompliance, CategoryUpgrade,
	CategoryVuln, CategoryHardening, CategoryAccount, CategoryCustom,
}

// Metadata limits. They keep the scene catalogue readable in a 900 pixel
// window and reject a document that could not be shown at all (a NUL or a line
// break would break the card's one-line title and description).
const (
	MaxDescriptionRunes = 400
	MaxTagRunes         = 24
	MaxTags             = 12
	MaxApplyRunes       = 40
	MaxApplies          = 12
)

// ValidCategory reports whether s is one of Categories.
func ValidCategory(s string) bool {
	for _, c := range Categories {
		if s == c {
			return true
		}
	}
	return false
}

// AI participation declarations (issue #44 phase 2). A scene (a pack, a
// profile or a runbook) and a runbook step may carry an `ai` value saying how
// far the in-app AI may go with it:
//
//   - allow: the AI may run it like any other AI action (a changing runbook
//     step still asks a human through RequireApproval);
//   - ask: the AI may only plan or dry-run it; a human executes it in the
//     window;
//   - deny: the AI does not touch it at all.
//
// Empty means "not declared": the global setting (ai.policy.participation)
// decides. Anything else is refused by validation instead of guessed.
const (
	AIModeAllow = "allow"
	AIModeAsk   = "ask"
	AIModeDeny  = "deny"
)

// ValidAIMode reports whether s is one of the three declarations. The empty
// string is not a declaration — callers check for it separately.
func ValidAIMode(s string) bool {
	switch s {
	case AIModeAllow, AIModeAsk, AIModeDeny:
		return true
	}
	return false
}

// EffectiveAIMode resolves one declaration against the global setting: a
// declaration wins, otherwise the global answer, otherwise ask (the safest
// useful default: the AI plans and a human executes).
func EffectiveAIMode(declared, global string) string {
	if ValidAIMode(declared) {
		return declared
	}
	if ValidAIMode(global) {
		return global
	}
	return AIModeAsk
}

// Meta is the optional scene metadata a pack, a profile and a runbook share. It
// is embedded in each document, so the JSON keys (category, tags, applies_to,
// ai) sit at the top level of the file.
type Meta struct {
	Category  string     `json:"category,omitempty"`
	Tags      []string   `json:"tags,omitempty"`
	AppliesTo *AppliesTo `json:"applies_to,omitempty"`
	// AI is the optional AI participation declaration: allow, ask, deny or
	// empty (not declared — the global setting decides).
	AI string `json:"ai,omitempty"`
}

// AppliesTo says what a scene is meant for. It is stored and shown only: no
// run is refused because of it (issue #43 keeps the execution semantics as
// they were).
type AppliesTo struct {
	OS       []string `json:"os,omitempty"`
	Requires []string `json:"requires,omitempty"`
}

// ValidateMeta checks the optional metadata. An empty Meta is valid, so
// ValidateMeta never changes the outcome for a file without metadata.
func ValidateMeta(m Meta) error {
	if m.Category != "" && !ValidCategory(m.Category) {
		return fmt.Errorf("unknown category %q (want one of %s)", m.Category, strings.Join(Categories, ", "))
	}
	if m.AI != "" && !ValidAIMode(m.AI) {
		return fmt.Errorf("unknown ai %q (want allow, ask or deny)", m.AI)
	}
	if len(m.Tags) > MaxTags {
		return fmt.Errorf("too many tags (%d, max %d)", len(m.Tags), MaxTags)
	}
	for i, tag := range m.Tags {
		if strings.TrimSpace(tag) == "" {
			return fmt.Errorf("tag %d is empty", i+1)
		}
		if err := validateMetaText(tag, MaxTagRunes); err != nil {
			return fmt.Errorf("tag %d: %w", i+1, err)
		}
	}
	if m.AppliesTo != nil {
		for _, list := range []struct {
			name string
			vals []string
		}{
			{"applies_to.os", m.AppliesTo.OS},
			{"applies_to.requires", m.AppliesTo.Requires},
		} {
			if len(list.vals) > MaxApplies {
				return fmt.Errorf("too many %s entries (%d, max %d)", list.name, len(list.vals), MaxApplies)
			}
			for i, v := range list.vals {
				if strings.TrimSpace(v) == "" {
					return fmt.Errorf("%s %d is empty", list.name, i+1)
				}
				if err := validateMetaText(v, MaxApplyRunes); err != nil {
					return fmt.Errorf("%s %d: %w", list.name, i+1, err)
				}
			}
		}
	}
	return nil
}

// ValidateDescription checks one optional description (the pack/profile
// description field, and the runbook's own): at most MaxDescriptionRunes
// characters and no NUL or line break.
func ValidateDescription(desc string) error {
	if desc == "" {
		return nil
	}
	if err := validateMetaText(desc, MaxDescriptionRunes); err != nil {
		return fmt.Errorf("description: %w", err)
	}
	return nil
}

// validateMetaText is the shared shape rule of the metadata fields: no NUL and
// no line break, and at most max characters (counted as runes, so a Chinese
// sentence is measured by its characters and not its bytes).
func validateMetaText(s string, max int) error {
	if strings.ContainsAny(s, "\x00\n\r") {
		return fmt.Errorf("must not contain NUL or a line break")
	}
	if utf8.RuneCountInString(s) > max {
		return fmt.Errorf("is too long (max %d characters)", max)
	}
	return nil
}
