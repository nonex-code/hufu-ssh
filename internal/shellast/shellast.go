package shellast

import (
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// Decide parses a command, extracts all execution paths, expands
// pipelines where possible, and returns the aggregate verdict.
func Decide(raw string, p *Policy) (Verdict, []Run, []Run) {
	if p == nil || (len(p.Block) == 0 && len(p.Review) == 0) {
		return VerdictAllow, nil, nil
	}
	runs, ok := extractRunsWithDepth(raw, 0)
	if !ok {
		// Nesting too deep: cannot analyze safely, force review.
		return VerdictReview, nil, []Run{{Cmd: firstWord(raw), Raw: raw, Dynamic: true}}
	}
	return Aggregate(runs, p)
}

// maxDepth caps recursive extraction (sh -c, eval, $(...), heredocs)
// to prevent stack exhaustion or CPU burn on adversarial input.
const maxDepth = 32

func extractRuns(raw string) []Run {
	runs, _ := extractRunsWithDepth(raw, 0)
	return runs
}

func extractRunsWithDepth(raw string, depth int) ([]Run, bool) {
	if depth > maxDepth {
		return nil, false
	}
	parser := syntax.NewParser()
	file, err := parser.Parse(strings.NewReader(raw), "")
	if err != nil {
		return []Run{{Cmd: firstWord(raw), Args: nil, Raw: raw}}, true
	}
	var out []Run
	for _, stmt := range file.Stmts {
		runs, ok := extractStmtWithDepth(stmt, depth)
		if !ok {
			return nil, false
		}
		out = append(out, runs...)
	}
	return out, true
}

func extractStmt(stmt *syntax.Stmt) []Run {
	runs, _ := extractStmtWithDepth(stmt, 0)
	return runs
}

func extractStmtWithDepth(stmt *syntax.Stmt, depth int) ([]Run, bool) {
	if stmt == nil {
		return nil, true
	}
	return extractCmdWithDepth(stmt.Cmd, stmt, depth)
}

func extractCmd(cmd syntax.Command, stmt *syntax.Stmt) []Run {
	runs, _ := extractCmdWithDepth(cmd, stmt, 0)
	return runs
}

func extractCmdWithDepth(cmd syntax.Command, stmt *syntax.Stmt, depth int) ([]Run, bool) {
	if cmd == nil {
		return nil, true
	}
	if depth > maxDepth {
		return nil, false
	}
	switch c := cmd.(type) {
	case *syntax.CallExpr:
		return extractCall(c, stmt, depth)
	case *syntax.BinaryCmd:
		return extractBinary(c, depth)
	case *syntax.Subshell:
		var out []Run
		for _, s := range c.Stmts {
			runs, ok := extractStmtWithDepth(s, depth+1)
			if !ok {
				return nil, false
			}
			out = append(out, runs...)
		}
		return out, true
	case *syntax.Block:
		var out []Run
		for _, s := range c.Stmts {
			runs, ok := extractStmtWithDepth(s, depth+1)
			if !ok {
				return nil, false
			}
			out = append(out, runs...)
		}
		return out, true
	case *syntax.IfClause:
		var out []Run
		for _, s := range c.Cond {
			runs, ok := extractStmtWithDepth(s, depth+1)
			if !ok {
				return nil, false
			}
			out = append(out, runs...)
		}
		for _, s := range c.Then {
			runs, ok := extractStmtWithDepth(s, depth+1)
			if !ok {
				return nil, false
			}
			out = append(out, runs...)
		}
		if c.Else != nil {
			runs, ok := extractCmdWithDepth(c.Else, nil, depth+1)
			if !ok {
				return nil, false
			}
			out = append(out, runs...)
		}
		return out, true
	case *syntax.WhileClause:
		var out []Run
		for _, s := range c.Cond {
			runs, ok := extractStmtWithDepth(s, depth+1)
			if !ok {
				return nil, false
			}
			out = append(out, runs...)
		}
		for _, s := range c.Do {
			runs, ok := extractStmtWithDepth(s, depth+1)
			if !ok {
				return nil, false
			}
			out = append(out, runs...)
		}
		return out, true
	case *syntax.ForClause:
		var out []Run
		for _, s := range c.Do {
			runs, ok := extractStmtWithDepth(s, depth+1)
			if !ok {
				return nil, false
			}
			out = append(out, runs...)
		}
		return out, true
	}
	return nil, true
}

func extractBinary(bin *syntax.BinaryCmd, depth int) ([]Run, bool) {
	op := bin.Op.String()
	switch op {
	case "&&", "||":
		// Independent branches: extract both sides separately.
		var all []Run
		runs, ok := extractCmdWithDepth(bin.X.Cmd, bin.X, depth+1)
		if !ok {
			return nil, false
		}
		all = append(all, runs...)
		runs, ok = extractCmdWithDepth(bin.Y.Cmd, bin.Y, depth+1)
		if !ok {
			return nil, false
		}
		all = append(all, runs...)
		return all, true
	case "|", "|&":
		// Pipeline: try static expansion first.
		return extractPipeline(bin, depth)
	}
	return nil, true
}

func extractPipeline(bin *syntax.BinaryCmd, depth int) ([]Run, bool) {
	segments := collectPipelineStmts(bin)

	// Try static expansion across the whole pipeline.
	if expanded, ok := expandPipelineFull(segments); ok {
		last := segments[len(segments)-1]
		if last.Cmd != nil {
			if call, ok := last.Cmd.(*syntax.CallExpr); ok {
				name := litVal(call.Args[0])
				switch name {
				case "sh", "bash", "python", "perl", "ruby", "lua", "node":
					return extractRunsWithDepth(expanded, depth+1)
				}
			}
		}
	}

	// Fallback: extract each segment as an independent run.
	var runs []Run
	for _, seg := range segments {
		r, ok := extractCmdWithDepth(seg.Cmd, seg, depth+1)
		if !ok {
			return nil, false
		}
		runs = append(runs, r...)
	}
	return runs, true
}

// collectPipelineStmts flattens a pipe tree into left-to-right Stmt segments.
func collectPipelineStmts(bin *syntax.BinaryCmd) []*syntax.Stmt {
	if bin == nil {
		return nil
	}
	var out []*syntax.Stmt
	if bin.X != nil {
		if xBin, ok := bin.X.Cmd.(*syntax.BinaryCmd); ok && (xBin.Op.String() == "|" || xBin.Op.String() == "|&") {
			out = append(out, collectPipelineStmts(xBin)...)
		} else {
			out = append(out, bin.X)
		}
	}
	if bin.Y != nil {
		if yBin, ok := bin.Y.Cmd.(*syntax.BinaryCmd); ok && (yBin.Op.String() == "|" || yBin.Op.String() == "|&") {
			out = append(out, collectPipelineStmts(yBin)...)
		} else {
			out = append(out, bin.Y)
		}
	}
	return out
}

// expandPipelineFull tries to statically expand an entire pipeline.
func expandPipelineFull(segments []*syntax.Stmt) (string, bool) {
	if len(segments) < 2 {
		return "", false
	}
	var acc string
	for i, seg := range segments {
		call, ok := seg.Cmd.(*syntax.CallExpr)
		if !ok {
			return "", false
		}
		if i == 0 {
			out := expandCallExpr(call)
			if out == nil {
				return "", false
			}
			acc = *out
			continue
		}
		name := litVal(call.Args[0])
		switch name {
		case "base64":
			out := expandBase64(acc)
			if out == nil {
				return "", false
			}
			acc = *out
		case "xxd":
			out := expandXXD(acc)
			if out == nil {
				return "", false
			}
			acc = *out
		case "tr":
			if len(call.Args) >= 3 {
				set1 := litVal(call.Args[1])
				set2 := litVal(call.Args[2])
				out := expandTR(acc, set1, set2)
				if out == nil {
					return "", false
				}
				acc = *out
			} else {
				return "", false
			}
		default:
			// Not a decoder — but we've accumulated value up to here.
			// Return the accumulated expansion for the caller to use.
			return acc, true
		}
	}
	return acc, true
}

func extractCall(call *syntax.CallExpr, stmt *syntax.Stmt, depth int) ([]Run, bool) {
	if call == nil || len(call.Args) == 0 {
		return nil, true
	}

	var runs []Run
	name := litVal(call.Args[0])
	rawLine := reconstruct(call)

	// Arguments.
	var args []string
	dynamic := false
	for _, a := range call.Args[1:] {
		v := litVal(a)
		if v == "" {
			dynamic = true // contains var/subshell that litVal can't resolve
		}
		if v != "" {
			args = append(args, v)
		}
	}

	// Interpreter -c/-e: recursively parse inline script.
	switch name {
	case "sh", "bash":
		for i := 0; i < len(args); i++ {
			if args[i] == "-c" && i+1 < len(args) {
				sub, ok := extractRunsWithDepth(args[i+1], depth+1)
				if !ok {
					return nil, false
				}
				return append(runs, sub...), true
			}
		}
	case "python", "node":
		for i := 0; i < len(args); i++ {
			if args[i] == "-c" && i+1 < len(args) {
				sub, ok := extractRunsWithDepth(args[i+1], depth+1)
				if !ok {
					return nil, false
				}
				return append(runs, sub...), true
			}
		}
	case "perl", "ruby", "lua":
		for i := 0; i < len(args); i++ {
			if args[i] == "-e" && i+1 < len(args) {
				sub, ok := extractRunsWithDepth(args[i+1], depth+1)
				if !ok {
					return nil, false
				}
				return append(runs, sub...), true
			}
		}
	}

	// Prefix wrappers: the real command follows. Strip them and recurse.
	switch name {
	case "sudo", "env", "nohup", "nice", "time", "command", "exec":
		// Find the first non-flag arg: that is the wrapped command.
		// Everything after it belongs to the wrapped command, not the wrapper.
		start := -1
		for i, a := range args {
			if !strings.HasPrefix(a, "-") {
				start = i
				break
			}
		}
		if start >= 0 {
			sub, ok := extractRunsWithDepth(strings.Join(args[start:], " "), depth+1)
			if !ok {
				return nil, false
			}
			runs = append(runs, sub...)
		} else {
			dynamic = true // sudo with only flags/dynamic target user
		}
		if dynamic || start < 0 {
			runs = append(runs, Run{Cmd: name, Args: args, Path: firstPath(args), Raw: rawLine, Dynamic: true})
		}
		if start >= 0 || dynamic {
			return runs, true
		}
	case "eval":
		// eval re-parses its arguments, so recursively extract them.
		sub, ok := extractRunsWithDepth(strings.Join(args, " "), depth+1)
		if !ok {
			return nil, false
		}
		runs = append(runs, sub...)
		if dynamic {
			runs = append(runs, Run{Cmd: name, Args: args, Raw: rawLine, Dynamic: true})
		}
		return runs, true
	case "xargs":
		// xargs executes stdin-fed command lines; conservative review.
		runs = append(runs, Run{Cmd: name, Args: args, Raw: rawLine, Dynamic: true})
		return runs, true
	}

	// Command substitution inside args.
	for _, a := range call.Args {
		for _, part := range a.Parts {
			if cs, ok := part.(*syntax.CmdSubst); ok {
				for _, s := range cs.Stmts {
					r, ok := extractStmtWithDepth(s, depth+1)
					if !ok {
						return nil, false
					}
					runs = append(runs, r...)
				}
			}
		}
	}

	// Same-tree write-exec: redirect > file and heredocs (redirs are on Stmt).
	if stmt != nil {
		// Standard redirects.
		for _, r := range stmt.Redirs {
			if r.Op == syntax.RdrOut || r.Op == syntax.AppOut {
				filePath := litVal(r.Word)
				if filePath != "" {
					content := extractCallContent(call)
					if content != "" {
						runs = append(runs, Run{
							Cmd:  name,
							Args: []string{">" + filePath},
							Path: filePath,
							Raw:  rawLine + " [writes: " + truncate(content, 80) + "]",
						})
					}
				}
			}
		}
		// Heredocs: track written files and scan content for dangerous patterns.
		for _, r := range stmt.Redirs {
			if (r.Op == syntax.Hdoc || r.Op == syntax.DashHdoc) && r.Hdoc != nil {
				content := litVal(r.Hdoc)
				if content != "" {
					filePath := heredocOutput(stmt)
					if filePath != "" {
						runs = append(runs, Run{
							Cmd:  name,
							Args: []string{">" + filePath},
							Path: filePath,
							Raw:  rawLine + " [heredoc: " + truncate(content, 80) + "]",
						})
					}
					// Scan heredoc content for inline dangerous commands.
					sub, ok := scanContent(content, depth)
					if !ok {
						return nil, false
					}
					runs = append(runs, sub...)
				}
			}
		}
	}

	run := Run{
		Cmd:     name,
		Args:    args,
		Path:    firstPath(args),
		Raw:     rawLine,
		Dynamic: dynamic,
	}
	runs = append(runs, run)
	return runs, true
}

func extractCallContent(call *syntax.CallExpr) string {
	if out := expandCallExpr(call); out != nil {
		return *out
	}
	return ""
}

// heredocOutput finds the first output redirect path in the stmt,
// which is the file a heredoc usually writes to (cat <<EOF > file).
func heredocOutput(stmt *syntax.Stmt) string {
	for _, r := range stmt.Redirs {
		if r.Op == syntax.RdrOut || r.Op == syntax.AppOut {
			return litVal(r.Word)
		}
	}
	return ""
}

// scanContent extracts dangerous-looking commands from arbitrary text
// (e.g. heredoc body). Uses the same AST parser.
func scanContent(s string, depth int) ([]Run, bool) {
	return extractRunsWithDepth(s, depth+1)
}

func reconstruct(call *syntax.CallExpr) string {
	var parts []string
	for _, arg := range call.Args {
		v := litVal(arg)
		if v == "" {
			v = "[...]"
		}
		parts = append(parts, v)
	}
	return strings.Join(parts, " ")
}

func firstWord(s string) string {
	s = strings.TrimSpace(s)
	if idx := strings.IndexAny(s, " \t"); idx >= 0 {
		return s[:idx]
	}
	return s
}

func firstPath(args []string) string {
	for _, a := range args {
		if strings.HasPrefix(a, "/") || strings.HasPrefix(a, "./") ||
			strings.HasPrefix(a, "../") || strings.HasPrefix(a, "~/") {
			return a
		}
	}
	if len(args) > 0 {
		last := args[len(args)-1]
		if !strings.HasPrefix(last, "-") && strings.Contains(last, "/") {
			return last
		}
	}
	return ""
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}
