package xfer

import "strings"

// IsAbsShellPath reports whether an operand names an absolute path in the
// shell's own notation: a POSIX absolute path (/...), a Windows drive path
// (C:\... or C:/...) or a UNC share (\\server\share\...).
//
// mdview/xdn/xup read an operand the same way whether the shell is remote or
// local; a local shell on Windows writes its paths the Windows way, and those
// name this machine's files directly (a local tab's Remote maps them).
func IsAbsShellPath(p string) bool {
	if strings.HasPrefix(p, "/") || strings.HasPrefix(p, `\\`) {
		return true
	}
	return len(p) >= 3 && isASCIIAlpha(p[0]) && p[1] == ':' && (p[2] == '\\' || p[2] == '/')
}

// HasTildePrefix reports whether an operand starts with ~ as a whole path
// component: "~", "~/..." or, on a Windows shell, "~\...".
func HasTildePrefix(p string) bool {
	return p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`)
}

func isASCIIAlpha(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}
