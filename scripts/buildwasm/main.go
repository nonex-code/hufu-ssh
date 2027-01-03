// Command buildwasm builds the browser front end of hufu-ssh: the program
// compiled for js/wasm, Go's own wasm_exec.js loader beside it, into the
// directory internal/webui embeds (and from there into the binary that
// `hufu-ssh serve` runs).
//
// It is a Go program rather than a shell recipe in the Makefile because the
// paths it needs come from the toolchain (`go env GOROOT`) and may hold spaces
// ("C:\Program Files\Go"), and because the size report it prints is part of
// what a build has to say.
//
// Run it through `make wasm`.
package main

import (
	"bytes"
	"compress/gzip"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

func main() {
	fs := flag.NewFlagSet("buildwasm", flag.ExitOnError)
	out := fs.String("out", "internal/webui/dist", "output directory, inside the package that embeds it")
	version := fs.String("version", "", "release version stamped into internal/version.Value")
	tags := fs.String("tags", "mygo_noinspector", "build tags for the wasm build")
	dir := fs.String("dir", ".", "directory of the main package to build")
	if err := fs.Parse(os.Args[1:]); err != nil {
		fatal(err)
	}

	root, err := repoRoot()
	if err != nil {
		fatal(err)
	}
	outDir := *out
	if !filepath.IsAbs(outDir) {
		outDir = filepath.Join(root, outDir)
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		fatal(err)
	}

	wasmPath := filepath.Join(outDir, "hufu-ssh.wasm")
	if err := goBuild(wasmPath, *dir, *version, *tags); err != nil {
		fatal(err)
	}
	execPath := filepath.Join(outDir, "wasm_exec.js")
	if err := copyWasmExec(execPath); err != nil {
		fatal(err)
	}

	shell := filepath.Join(outDir, "index.html")
	if _, err := os.Stat(shell); err != nil {
		fmt.Fprintf(os.Stderr, "buildwasm: %s is missing: it is the shell the page loads (checked into the package)\n", shell)
	}

	fmt.Printf("web front end in %s\n", rel(root, outDir))
	report("hufu-ssh.wasm", wasmPath)
	report("wasm_exec.js", execPath)
	if _, err := os.Stat(shell); err == nil {
		report("index.html", shell)
	}
}

// goBuild compiles the main package for the browser.
func goBuild(wasmPath, dir, version, tags string) error {
	ldflags := "-s -w"
	if version != "" {
		ldflags += " -X github.com/nonex-code/hufu-ssh/internal/version.Value=" + version
	}
	args := []string{"build", "-trimpath", "-ldflags", ldflags}
	if tags != "" {
		args = append(args, "-tags", tags)
	}
	args = append(args, "-o", wasmPath, dir)
	cmd := exec.Command("go", args...)
	cmd.Env = append(os.Environ(), "GOOS=js", "GOARCH=wasm", "CGO_ENABLED=0")
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("go %s: %w", strings.Join(args, " "), err)
	}
	return nil
}

// copyWasmExec puts Go's loader beside the binary. It ships with the toolchain
// and must match its version, so it is copied, never edited.
func copyWasmExec(dst string) error {
	goroot, err := goEnv("GOROOT")
	if err != nil {
		return err
	}
	src := filepath.Join(goroot, "lib", "wasm", "wasm_exec.js")
	in, err := os.Open(src)
	if err != nil {
		return fmt.Errorf("wasm_exec.js: %w (Go keeps it in GOROOT/lib/wasm)", err)
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

func goEnv(name string) (string, error) {
	var buf, errBuf bytes.Buffer
	cmd := exec.Command("go", "env", name)
	cmd.Stdout = &buf
	cmd.Stderr = &errBuf
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("go env %s: %w: %s", name, err, strings.TrimSpace(errBuf.String()))
	}
	v := strings.TrimSpace(buf.String())
	if v == "" {
		return "", fmt.Errorf("go env %s printed nothing", name)
	}
	return v, nil
}

// repoRoot is the module root: the directory holding go.mod.
func repoRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("no go.mod above %s", dir)
		}
		dir = parent
	}
}

// report prints one artifact's size raw and gzipped: what a browser downloads
// is the gzipped number, and what the binary carries is the raw one.
func report(name, path string) {
	data, err := os.ReadFile(path)
	if err != nil {
		fmt.Fprintf(os.Stderr, "buildwasm: %s: %v\n", name, err)
		return
	}
	var buf bytes.Buffer
	zw, _ := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	_, _ = zw.Write(data)
	_ = zw.Close()
	fmt.Printf("  %-14s %9s raw  %9s gzip\n", name, human(int64(len(data))), human(int64(buf.Len())))
}

func human(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for v := n / unit; v >= unit; v /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.2f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}

func rel(root, path string) string {
	if r, err := filepath.Rel(root, path); err == nil {
		return filepath.ToSlash(r)
	}
	return path
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "buildwasm:", err)
	os.Exit(1)
}
