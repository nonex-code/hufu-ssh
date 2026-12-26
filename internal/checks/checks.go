// Package checks evaluates a pack of declarative compliance checks against a
// facts.Facts snapshot. A check is a path, an operator and an expected value,
// optionally combined with all/any; there is no scripting, no arithmetic and
// no side effect. Adding a new check is a JSON file, never a Go change.
package checks

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/nonex-code/hufu-ssh/internal/facts"
)

// Result is the four-state outcome of one check.
const (
	Pass Result = "PASS"
	Fail Result = "FAIL"
	Warn Result = "WARN"
	Skip Result = "SKIP"
)

// Result is one check's outcome.
type Result string

// Severity "warn" means "report a deviation but do not call it a failure", so
// a failed check with that severity is a WARN instead of a FAIL.
const SeverityWarn = "warn"

// Check is one declarative rule. Exactly one of (Path, All, Any) is used:
// a leaf compares Path under Op with Value; All/Any combine child checks.
type Check struct {
	ID       string  `json:"id"`
	Title    string  `json:"title,omitempty"`
	Severity string  `json:"severity,omitempty"`
	Control  string  `json:"control,omitempty"`
	Path     string  `json:"path,omitempty"`
	Op       string  `json:"op,omitempty"`
	Value    any     `json:"value,omitempty"`
	All      []Check `json:"all,omitempty"`
	Any      []Check `json:"any,omitempty"`
}

// Finding is one evaluated check with the evidence that produced the verdict.
type Finding struct {
	ID       string `json:"id"`
	Title    string `json:"title,omitempty"`
	Severity string `json:"severity,omitempty"`
	Control  string `json:"control,omitempty"`
	Result   Result `json:"result"`
	Evidence string `json:"evidence,omitempty"`
}

// Counts is the pass/fail/warn/skip summary of a pack run.
type Counts struct {
	Pass int `json:"pass"`
	Fail int `json:"fail"`
	Warn int `json:"warn"`
	Skip int `json:"skip"`
}

// Operators a leaf check may use.
var operators = map[string]bool{
	"eq": true, "ne": true, "gt": true, "lt": true,
	"matches": true, "not_matches": true,
}

// Evaluate runs one check against a snapshot. A path that is missing from the
// snapshot is SKIP, never PASS: an unreadable host must not look compliant.
func Evaluate(f facts.Facts, c Check) Finding {
	res, evidence := eval(f, c)
	out := Finding{
		ID: c.ID, Title: c.Title, Severity: c.Severity, Control: c.Control,
		Result: res, Evidence: evidence,
	}
	if res == Fail && strings.EqualFold(c.Severity, SeverityWarn) {
		out.Result = Warn
	}
	return out
}

// RunPack evaluates every check of a pack in file order.
func RunPack(p Pack, f facts.Facts) []Finding {
	out := make([]Finding, 0, len(p.Checks))
	for _, c := range p.Checks {
		out = append(out, Evaluate(f, c))
	}
	return out
}

// Count sums findings into the four states.
func Count(findings []Finding) Counts {
	var n Counts
	for _, f := range findings {
		switch f.Result {
		case Pass:
			n.Pass++
		case Fail:
			n.Fail++
		case Warn:
			n.Warn++
		case Skip:
			n.Skip++
		}
	}
	return n
}

func eval(f facts.Facts, c Check) (Result, string) {
	switch {
	case len(c.All) > 0:
		skipped := ""
		for _, child := range c.All {
			res, ev := eval(f, child)
			if res == Fail {
				return Fail, label(child) + ": " + ev
			}
			if res == Skip && skipped == "" {
				skipped = label(child) + ": " + ev
			}
		}
		if skipped != "" {
			return Skip, skipped
		}
		return Pass, fmt.Sprintf("all %d conditions hold", len(c.All))
	case len(c.Any) > 0:
		skipped := ""
		for _, child := range c.Any {
			res, ev := eval(f, child)
			if res == Pass {
				return Pass, label(child) + ": " + ev
			}
			if res == Skip && skipped == "" {
				skipped = label(child) + ": " + ev
			}
		}
		if skipped != "" {
			return Skip, skipped
		}
		return Fail, fmt.Sprintf("none of %d conditions hold", len(c.Any))
	}
	return evalLeaf(f, c)
}

func evalLeaf(f facts.Facts, c Check) (Result, string) {
	if strings.TrimSpace(c.Path) == "" {
		return Skip, "check has no path, all or any expression"
	}
	got, ok := facts.Resolve(f, c.Path)
	if !ok {
		return Skip, c.Path + " is not present in the snapshot"
	}
	op := strings.ToLower(strings.TrimSpace(c.Op))
	if op == "" {
		op = "eq"
	}
	desc := describe(c.Path, got, op, c.Value)
	switch op {
	case "eq":
		if facts.Equal(got, c.Value) {
			return Pass, desc
		}
		return Fail, desc
	case "ne":
		if !facts.Equal(got, c.Value) {
			return Pass, desc
		}
		return Fail, desc
	case "gt", "lt":
		g, gok := number(got)
		w, wok := number(c.Value)
		if !gok || !wok {
			return Fail, desc + " (gt/lt need numbers)"
		}
		if (op == "gt" && g > w) || (op == "lt" && g < w) {
			return Pass, desc
		}
		return Fail, desc
	case "matches", "not_matches":
		pat, pok := c.Value.(string)
		if !pok {
			return Fail, desc + " (matches needs a string pattern)"
		}
		re, err := regexp.Compile(pat)
		if err != nil {
			return Fail, desc + " (bad pattern: " + err.Error() + ")"
		}
		hit := re.MatchString(Stringify(got))
		if (op == "matches" && hit) || (op == "not_matches" && !hit) {
			return Pass, desc
		}
		return Fail, desc
	default:
		return Fail, desc + " (unknown operator " + op + ")"
	}
}

func label(c Check) string {
	if c.ID != "" {
		return c.ID
	}
	if c.Path != "" {
		return c.Path
	}
	return "check"
}

func describe(path string, got any, op string, want any) string {
	return fmt.Sprintf("%s = %s, want %s %s", path, quoteAny(got), op, quoteAny(want))
}

func quoteAny(v any) string {
	if s, ok := v.(string); ok {
		return strconv.Quote(s)
	}
	return Stringify(v)
}

// Stringify renders a resolved value the way the evidence and the pattern
// operators read it: plain text, no JSON quotes around strings.
func Stringify(v any) string {
	switch t := v.(type) {
	case nil:
		return ""
	case string:
		return t
	case bool:
		if t {
			return "true"
		}
		return "false"
	case float64:
		if t == float64(int64(t)) {
			return strconv.FormatInt(int64(t), 10)
		}
		return strconv.FormatFloat(t, 'f', -1, 64)
	case int:
		return strconv.Itoa(t)
	case int64:
		return strconv.FormatInt(t, 10)
	default:
		return fmt.Sprint(v)
	}
}

func number(v any) (float64, bool) {
	switch t := v.(type) {
	case float64:
		return t, true
	case int:
		return float64(t), true
	case int64:
		return float64(t), true
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(t), 64)
		return f, err == nil
	default:
		return 0, false
	}
}
