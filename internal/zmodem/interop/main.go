// Command interop drives this package against the real lrzsz sz and rz, so
// the protocol is checked against the peer it has to speak to and not only
// against itself. It is a development tool: run it in a Linux (WSL) shell
// where sz and rz are installed.
//
//	go run ./internal/zmodem/interop recv   # a real sz sends us a file
//	go run ./internal/zmodem/interop send   # we send a file to a real rz
package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/zmodem"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: interop recv|send")
		os.Exit(2)
	}
	dir, err := os.MkdirTemp("", "zminterop")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(dir)

	switch os.Args[1] {
	case "recv":
		runRecv(dir)
	case "send":
		runSend(dir)
	default:
		fmt.Fprintln(os.Stderr, "unknown mode", os.Args[1])
		os.Exit(2)
	}
}

// runRecv: a real `sz` sends us payload.bin, we store it and compare.
func runRecv(dir string) {
	want := bytes.Repeat([]byte("The quick brown fox jumps over the lazy dog.\n"), 900) // ~40 KiB
	src := filepath.Join(dir, "payload.bin")
	if err := os.WriteFile(src, want, 0o644); err != nil {
		panic(err)
	}
	outDir := filepath.Join(dir, "out")
	if err := os.Mkdir(outDir, 0o755); err != nil {
		panic(err)
	}

	cmd := exec.Command("sz", src)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		panic(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		panic(err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		panic(err)
	}

	var sess *zmodem.Session
	sess = zmodem.NewReceiver(zmodem.Params{
		Write:   func(b []byte) error { _, err := stdin.Write(b); return err },
		Timeout: 10 * time.Second,
	}, func(name string, size int64, mod time.Time) (io.WriteCloser, error) {
		fmt.Printf("  save %q (%d bytes)\n", name, size)
		return os.Create(filepath.Join(outDir, filepath.Base(name)))
	})
	go func() {
		buf := make([]byte, 4096)
		for {
			n, rerr := stdout.Read(buf)
			if n > 0 {
				sess.Feed(buf[:n])
			}
			if rerr != nil {
				sess.Close(rerr)
				return
			}
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	res, err := sess.Run(ctx)
	if err != nil {
		fmt.Println("receiving failed:", err, "sz stderr:", stderr.String())
		os.Exit(1)
	}
	_ = cmd.Wait()
	got, err := os.ReadFile(filepath.Join(outDir, "payload.bin"))
	if err != nil {
		fmt.Println("the file did not arrive:", err)
		os.Exit(1)
	}
	if !bytes.Equal(got, want) {
		fmt.Printf("content mismatch: got %d bytes, want %d\n", len(got), len(want))
		os.Exit(1)
	}
	fmt.Printf("OK recv: %d bytes in %d file(s), sz said %q\n", res.Bytes, len(res.Files), stderr.String())
}

// runSend: we send payload.bin to a real `rz` running in another directory.
func runSend(dir string) {
	want := bytes.Repeat([]byte("The quick brown fox jumps over the lazy dog.\n"), 900)
	outDir := filepath.Join(dir, "out")
	if err := os.Mkdir(outDir, 0o755); err != nil {
		panic(err)
	}

	cmd := exec.Command("rz")
	cmd.Dir = outDir
	stdin, err := cmd.StdinPipe()
	if err != nil {
		panic(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		panic(err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		panic(err)
	}

	sess := zmodem.NewSender(zmodem.Params{
		Write:   func(b []byte) error { _, err := stdin.Write(b); return err },
		Timeout: 10 * time.Second,
	}, []zmodem.File{{
		Name:    "payload.bin",
		Size:    int64(len(want)),
		ModTime: time.Unix(1700000000, 0),
		Mode:    0o644,
		Open: func() (io.ReadCloser, error) {
			return io.NopCloser(bytes.NewReader(want)), nil
		},
	}})
	go func() {
		buf := make([]byte, 4096)
		for {
			n, rerr := stdout.Read(buf)
			if n > 0 {
				sess.Feed(buf[:n])
			}
			if rerr != nil {
				sess.Close(rerr)
				return
			}
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	res, err := sess.Run(ctx)
	if err != nil {
		fmt.Println("sending failed:", err, "rz stderr:", stderr.String())
		os.Exit(1)
	}
	_ = cmd.Wait()
	got, err := os.ReadFile(filepath.Join(outDir, "payload.bin"))
	if err != nil {
		fmt.Println("the file did not arrive:", err, "rz stderr:", stderr.String())
		os.Exit(1)
	}
	if !bytes.Equal(got, want) {
		fmt.Printf("content mismatch: got %d bytes, want %d\n", len(got), len(want))
		os.Exit(1)
	}
	fmt.Printf("OK send: %d bytes in %d file(s), rz said %q\n", res.Bytes, len(res.Files), stderr.String())
}
