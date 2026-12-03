package shellast

import "strings"

// Policy for all hosts. Nil or empty lists mean the layer is disabled.
type Policy struct {
	Block  []Rule `json:"block"`
	Review []Rule `json:"review"`
}

// Rule matches a command. Non-empty fields are ANDed.
// Cmd matches the command name. Arg matches against all arguments
// (substring match on any arg). Path matches against arguments
// that look like file paths (prefix match).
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
	if r.Cmd != "" && r.Cmd != run.Cmd {
		return false
	}
	if r.Arg != "" {
		found := false
		for _, a := range run.Args {
			if a == r.Arg || strings.Contains(a, r.Arg) {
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
			if matchPathStr(a, r.Path) {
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
