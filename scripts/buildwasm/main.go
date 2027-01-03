// Command buildwasm builds the browser front end of hufu-ssh: the program
// compiled for js/wasm and Go's own wasm_exec.js loader, gzipped into the
// directory internal/webui embeds (and from there into the binary that
// `hufu-ssh serve` runs).
//
// The artifacts are gzipped because this is a single binary: hufu-ssh.wasm is
// about 45 MiB raw and 11 MiB gzipped, and internal/webui answers the name a
// browser asks for (hufu-ssh.wasm) with the compressed bytes, telling the
// server to send Content-Encoding: gzip. The uncompressed copies are staged in
// build/web for looking at, and are not embedded.
//
// It is a Go program rather than a shell recipe in the Makefile because the
// paths it needs come from the toolchain (`go env GOROOT`) and may hold spaces
// ("C:\Program Files\Go"), and because the size report it prints is part of
// what a build has to say.
//
// Run it through `make wasm`.
package main

import (
	"compress/gzip"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

func main() {
	fl := flag.NewFlagSet("buildwasm", flag.ExitOnError)
	out := fl.String("out", "internal/webui/dist", "directory internal/webui embeds: the gzipped artifacts beside the shell")
	raw := fl.String("raw", "build/web", "where the uncompressed artifacts are staged (empty: do not keep them)")
	version := fl.String("version", "", "release version stamped into internal/version.Value")
	tags := fl.String("tags", "mygo_noinspector", "build tags for the wasm build")
	dir := fl.String("dir", ".", "directory of the main package to build")
	if err := fl.Parse(os.Args[1:]); err != nil {
		fatal(err)
	}

	root, err := repoRoot()
	if err != nil {
		fatal(err)
	}
	outDir := abs(root, *out)
	workDir := outDir
	if *raw != "" {
		workDir = abs(root, *raw)
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		fatal(err)
	}
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		fatal(err)
	}

	// The whole of dist/ is embedded, so a copy of the uncompressed artifacts
	// left there — as an earlier build of this script wrote them — would be
	// embedded too. Remove them before writing the compressed ones.
	for _, name := range []string{"hufu-ssh.wasm", "wasm_exec.js"} {
		if err := os.Remove(filepath.Join(outDir, name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			fatal(err)
		}
	}

	wasmPath := filepath.Join(workDir, "hufu-ssh.wasm")
	if err := goBuild(wasmPath, *dir, *version, *tags); err != nil {
		fatal(err)
	}
	execPath := filepath.Join(workDir, "wasm_exec.js")
	if err := copyWasmExec(execPath); err != nil {
		fatal(err)
	}

	// The names a browser asks for get gzip bytes (see internal/webui).
	gzWasm := filepath.Join(outDir, "hufu-ssh.wasm.gz")
	gzExec := filepath.Join(outDir, "wasm_exec.js.gz")
	if err := gzipTo(wasmPath, gzWasm); err != nil {
		fatal(err)
	}
	if err := gzipTo(execPath, gzExec); err != nil {
		fatal(err)
	}
	if *raw == "" {
		// The staging directory was the embedded one: the uncompressed copies
		// have done their job.
		_ = os.Remove(wasmPath)
		_ = os.Remove(execPath)
	}

	shell := filepath.Join(outDir, "index.html")
	if _, err := os.Stat(shell); err != nil {
		fmt.Fprintf(os.Stderr, "buildwasm: %s is missing: it is the shell the page loads (checked into the package)\n", shell)
	}

	fmt.Printf("web front end embedded from %s (gzipped; uncompressed in %s)\n", rel(root, outDir), rel(root, workDir))
	var embedded int64
	for _, a := range []struct{ name, raw, gz string }{
		{"hufu-ssh.wasm", wasmPath, gzWasm},
		{"wasm_exec.js", execPath, gzExec},
	} {
		rawSize := sizeOf(a.raw)
		gzSize := sizeOf(a.gz)
		embedded += gzSize
		fmt.Printf("  %-14s %10s raw  %10s gzip\n", a.name, human(rawSize), human(gzSize))
	}
	if fi, err := os.Stat(shell); err == nil {
		embedded += fi.Size()
		fmt.Printf("  %-14s %10s raw\n", "index.html", human(fi.Size()))
	}
	fmt.Printf("  %-14s %10s embedded in the binary\n", "total", human(embedded))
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
	return copyFile(filepath.Join(goroot, "lib", "wasm", "wasm_exec.js"), dst)
}

func copyFile(src, dst string) error {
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

// gzipTo writes src compressed to dst, streaming: the wasm does not fit in a
// buffer anyone wants to hold twice.
func gzipTo(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	zw, err := gzip.NewWriterLevel(out, gzip.BestCompression)
	if err != nil {
		out.Close()
		return err
	}
	// The name of what is inside, for a gunzip of the file by hand.
	zw.Name = filepath.Base(src)
	if _, err := io.Copy(zw, in); err != nil {
		zw.Close()
		out.Close()
		return err
	}
	if err := zw.Close(); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

func goEnv(name string) (string, error) {
	var buf, errBuf strings.Builder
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

func abs(root, path string) string {
	if filepath.IsAbs(path) {
		return path
	}
	return filepath.Join(root, path)
}

func sizeOf(path string) int64 {
	fi, err := os.Stat(path)
	if err != nil {
		return 0
	}
	return fi.Size()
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
