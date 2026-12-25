// Package xfer implements the file transfer commands typed inside a remote
// shell: xdn (download) and xup (upload). Both are termcmd handlers; the
// window hands them a Deps for the parts that need the session's own SFTP
// channel or a dialog.
package xfer

import (
	"fmt"
	"strings"
)

// conflictMode is what happens when the target already exists.
type conflictMode int

const (
	modeAsk conflictMode = iota
	modeForce
	modeSkip
	modeRename
)

// Options are the parsed command line: the three conflict flags and the
// operands. -f/-n/-b are mutually exclusive and the last one wins; they are
// recognised only before the first operand, matched exactly, never bundled.
type Options struct {
	Mode     conflictMode
	Operands []string
	Help     bool
}

// parseOptions reads the line the way issue #2 §2 says: options only in the
// leading position, exact match, no bundling, everything after the first
// operand is a path even if it starts with a dash.
func parseOptions(args []string) (Options, error) {
	var o Options
	i := 0
	for ; i < len(args); i++ {
		a := args[i]
		if !strings.HasPrefix(a, "-") {
			break
		}
		switch a {
		case "-f":
			o.Mode = modeForce
		case "-n":
			o.Mode = modeSkip
		case "-b":
			o.Mode = modeRename
		case "-h":
			o.Help = true
		default:
			return o, fmt.Errorf("未知选项 %s", a)
		}
	}
	o.Operands = append(o.Operands, args[i:]...)
	return o, nil
}

const xdnUsage = `用法：xdn [-f|-n|-b] [远程路径...] [本地目录]
  -f  目标已存在则覆盖
  -n  目标已存在则跳过
  -b  目标已存在则自动改名
  -h  打印这段用法`

const xupUsage = `用法：xup [-f|-n|-b] [本地路径...] [远程目录]
  -f  目标已存在则覆盖
  -n  目标已存在则跳过
  -b  目标已存在则自动改名
  -h  打印这段用法`
