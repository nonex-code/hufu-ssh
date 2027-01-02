package shellast

import (
	"path"
	"strings"
)

// Policy for all hosts. Nil or empty lists mean the layer is disabled.
type Policy struct {
	Block  []Rule `json:"block"`
	Review []Rule `json:"review"`
}

// Rule matches a command. Non-empty fields are ANDed.
//
// Each field understands three forms:
//
//   - a value starting with "=" matches exactly (Cmd: the command name equals
//     it; Arg: an argument equals it; Path: a path-like argument equals it, so
//     path:"=/" matches only the root directory);
//   - a value containing "*" is a glob (path.Match syntax) that must match the
//     whole field value (e.g. cmd:"mkfs*");
//   - anything else keeps the original fuzzy semantics: Cmd matches the
//     command name exactly, Arg is a substring match on any argument, Path is
//     a prefix match on any path-like argument.
type Rule struct {
	Cmd  string `json:"cmd"`
	Arg  string `json:"arg,omitempty"`
	Path string `json:"path,omitempty"`
}

// Verdict is the result for one execution path.
type Verdict int

const (
	VerdictAllow Verdict = iota
	VerdictReview
	VerdictBlock
)

func (v Verdict) String() string {
	switch v {
	case VerdictAllow:
		return "allow"
	case VerdictReview:
		return "review"
	case VerdictBlock:
		return "block"
	}
	return "unknown"
}

// Run represents one concrete executable call extracted from the AST.
type Run struct {
	Cmd     string   // command name
	Args    []string // all literal arguments
	Path    string   // first path-like arg (for display)
	Raw     string   // full command line for display
	Dynamic bool     // contains unresolvable vars/subshells
}

func (p *Policy) decide(run Run) Verdict {
	for _, r := range p.Block {
		if r.match(run) {
			return VerdictBlock
		}
	}
	for _, r := range p.Review {
		if r.match(run) {
			return VerdictReview
		}
	}
	// A command with unresolvable parts (variables, dynamic subshells)
	// cannot be fully analyzed: force review so a human sees it.
	if run.Dynamic {
		return VerdictReview
	}
	return VerdictAllow
}

func (r *Rule) match(run Run) bool {
	if r.Cmd != "" && !matchCmd(run.Cmd, r.Cmd) {
		return false
	}
	if r.Arg != "" {
		found := false
		for _, a := range run.Args {
			if matchArg(a, r.Arg) {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	if r.Path != "" {
		found := false
		for _, a := range run.Args {
			if matchPath(a, r.Path) {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

// matchCmd applies the Cmd field's three forms to the command name.
func matchCmd(cmd, pattern string) bool {
	if rest, ok := strings.CutPrefix(pattern, "="); ok {
		return cmd == rest
	}
	if strings.Contains(pattern, "*") {
		ok, err := path.Match(pattern, cmd)
		return err == nil && ok
	}
	return cmd == pattern
}

// matchArg applies the Arg field's three forms to one argument: exact when
// prefixed with "=", whole-value glob when it contains "*", substring
// otherwise.
func matchArg(arg, pattern string) bool {
	if rest, ok := strings.CutPrefix(pattern, "="); ok {
		return arg == rest
	}
	if strings.Contains(pattern, "*") {
		ok, err := path.Match(pattern, arg)
		return err == nil && ok
	}
	return arg == pattern || strings.Contains(arg, pattern)
}

// matchPath applies the Path field's three forms to one argument: exact when
// prefixed with "=", whole-value glob when it contains "*", prefix otherwise.
func matchPath(arg, pattern string) bool {
	if rest, ok := strings.CutPrefix(pattern, "="); ok {
		return arg == rest
	}
	if strings.Contains(pattern, "*") {
		ok, err := path.Match(pattern, arg)
		return err == nil && ok
	}
	return matchPathStr(arg, pattern)
}

func matchPathStr(path, prefix string) bool {
	if path == prefix {
		return true
	}
	if len(path) > len(prefix) && path[:len(prefix)] == prefix {
		return true
	}
	return false
}

// Aggregate returns the strictest verdict across all runs.
func Aggregate(runs []Run, p *Policy) (Verdict, []Run, []Run) {
	if p == nil || (len(p.Block) == 0 && len(p.Review) == 0) {
		return VerdictAllow, nil, nil
	}
	var blocks, reviews []Run
	for _, r := range runs {
		v := p.decide(r)
		switch v {
		case VerdictBlock:
			blocks = append(blocks, r)
		case VerdictReview:
			reviews = append(reviews, r)
		}
	}
	if len(blocks) > 0 {
		return VerdictBlock, blocks, reviews
	}
	if len(reviews) > 0 {
		return VerdictReview, blocks, reviews
	}
	return VerdictAllow, nil, nil
}
