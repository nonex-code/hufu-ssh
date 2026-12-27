//go:build windows

package localshell

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
)

// isWindows reports whether this process runs on Windows.
func isWindows() bool { return true }

// LocalPath maps a path as the shell writes it to a path of this machine's
// filesystem. The window is a Windows process while a local tab may run a
// shell whose filesystem is elsewhere: WSL's is the distro's (reached through
// \\wsl.localhost\<distro>), Git Bash's is this one under /c/... names. A
// path that already names a Windows file is left alone; one that cannot name
// any file of this machine is an error, never a silent miss.
func (sh Shell) LocalPath(p string) (string, error) {
	if isWindowsAbs(p) {
		return p, nil
	}
	if distro, ok := wslOf(sh); ok {
		if !strings.HasPrefix(p, "/") {
			return "", fmt.Errorf("本地 WSL 终端路径必须是绝对路径：%s", p)
		}
		root, err := wslRoot(distro)
		if err != nil {
			return "", err
		}
		return root + strings.ReplaceAll(strings.TrimPrefix(p, "/"), "/", `\`), nil
	}
	if msysLike(sh) {
		return msysPath(p)
	}
	if strings.HasPrefix(p, "/") {
		return "", fmt.Errorf("本地 %s 终端无法读取路径 %s：请用 Windows 绝对路径（如 C:\\...）", sh.Label, p)
	}
	return p, nil // a native Windows shell's relative path is this machine's
}

// isWindowsAbs reports whether p is a Windows absolute path: a drive letter
// or a UNC share.
func isWindowsAbs(p string) bool {
	if strings.HasPrefix(p, `\\`) {
		return true
	}
	return len(p) >= 3 && isAlphaByte(p[0]) && p[1] == ':' && (p[2] == '\\' || p[2] == '/')
}

func isAlphaByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

// wslOf reports whether sh runs a WSL distribution, returning the
// distribution's name (the default distribution when the shell was started
// without -d).
func wslOf(sh Shell) (distro string, ok bool) {
	if len(sh.Command) == 0 {
		return "", false
	}
	if strings.ToLower(strings.TrimSuffix(filepath.Base(sh.Command[0]), ".exe")) != "wsl" {
		return "", false
	}
	args := sh.Command[1:]
	for i, a := range args {
		switch {
		case (a == "-d" || a == "--distribution") && i+1 < len(args):
			return args[i+1], true
		case strings.HasPrefix(a, "--distribution="):
			return strings.TrimPrefix(a, "--distribution="), true
		}
	}
	return defaultWSLDistro(), true
}

// defaultWSLDistro asks WSL for its default distribution: the first one
// `wsl -l -q` lists. Empty when WSL answers nothing, and LocalPath then says
// it cannot map instead of guessing a share.
var defaultWSLDistro = sync.OnceValue(func() string {
	wsl, err := exec.LookPath("wsl.exe")
	if err != nil {
		return ""
	}
	ds := wslDistros(wsl)
	if len(ds) == 0 {
		return ""
	}
	return ds[0]
})

// wslRoot is the Windows root that names the distro's root filesystem:
// \\wsl.localhost\<distro>\ where Windows has it, \\wsl$\<distro>\ on older
// builds. The answer is cached per distro, the first one that answers wins.
var wslRoots sync.Map // distro → string

// wslShareVisible reports whether a WSL file share answers; a variable so a
// test can stand in for a machine with WSL installed.
var wslShareVisible = func(root string) bool {
	_, err := os.Stat(root)
	return err == nil
}

func wslRoot(distro string) (string, error) {
	if distro == "" {
		return "", fmt.Errorf("无法确定 WSL 发行版，本地终端不能读取该路径")
	}
	if v, ok := wslRoots.Load(distro); ok {
		return v.(string), nil
	}
	for _, share := range []string{`\\wsl.localhost\`, `\\wsl$\`} {
		root := share + distro + `\`
		if wslShareVisible(root) {
			wslRoots.Store(distro, root)
			return root, nil
		}
	}
	return "", fmt.Errorf("WSL 发行版 %s 的文件系统不可见（\\\\wsl.localhost\\%s）", distro, distro)
}

// msysLike reports whether sh is a MSYS/Cygwin bash: its paths name this
// machine's drives as /c/... .
func msysLike(sh Shell) bool {
	if sh.Key == "gitbash" {
		return true
	}
	if len(sh.Command) == 0 {
		return false
	}
	base := strings.ToLower(strings.TrimSuffix(filepath.Base(sh.Command[0]), ".exe"))
	if base == "bash" || base == "sh" || base == "zsh" || base == "dash" {
		// Git Bash and MSYS2 call themselves bash; the path of the
		// executable is what tells them from a native build.
		p := strings.ToLower(filepath.ToSlash(sh.Command[0]))
		return strings.Contains(p, "/git/") || strings.Contains(p, "msys") || strings.Contains(p, "cygwin")
	}
	return false
}

// msysPath maps a MSYS path (/c/Users/..., /tmp/x) to the Windows path it
// names.
func msysPath(p string) (string, error) {
	if p == "/tmp" || strings.HasPrefix(p, "/tmp/") {
		rest := strings.TrimPrefix(strings.TrimPrefix(p, "/tmp"), "/")
		if rest == "" {
			return os.TempDir(), nil
		}
		return filepath.Join(os.TempDir(), filepath.FromSlash(rest)), nil
	}
	if len(p) >= 2 && p[0] == '/' && isAlphaByte(p[1]) && (len(p) == 2 || p[2] == '/') {
		drive := strings.ToUpper(string(p[1]))
		rest := strings.TrimPrefix(strings.TrimPrefix(p, "/"+string(p[1])), "/")
		if rest == "" {
			return drive + `:\`, nil
		}
		return drive + `:\` + strings.ReplaceAll(rest, "/", `\`), nil
	}
	return "", fmt.Errorf("无法把 %s 映射为本机路径", p)
}
