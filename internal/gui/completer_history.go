package gui

import (
	"bytes"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/pkg/sftp"
)

// The remote shell keeps the user's real command record in its own history
// file (~/.bash_history, ~/.zsh_history, or wherever $HISTFILE points), and
// that record exists from the first command the user ever ran on the host —
// unlike this window's store, which starts empty and only knows what was
// typed through hufu-ssh. The tab's own SFTP channel reads those files once
// per host (no second login, nothing sent to the shell behind the terminal);
// a local shell tab reads this machine's files, $HISTFILE included.
//
// What comes back is suggestions only (completer.LoadShellHistory): parsed,
// scrubbed of secrets, never written to the user's records.

const (
	// completerHistoryMaxBytes caps how much of each history file is read:
	// the tail, where the newest commands are.
	completerHistoryMaxBytes = 512 << 10
	// completerHistoryMaxFiles caps how many history files one host adds.
	completerHistoryMaxFiles = 4
)

// completerHistoryFiles reads a shell's history files as name -> raw bytes.
// It is the seam the tests replace, because a real read needs a live SFTP
// server or the user's own home directory.
var completerHistoryFiles = func(sh io.Writer, local bool) map[string][]byte {
	if local {
		return readLocalShellHistory()
	}
	return readRemoteShellHistory(sh)
}

// shellHistoryNames are looked for first. Any other file in the home
// directory whose name says "history" is read after them, which is how a
// $HISTFILE moved inside the home directory (and named something else) is
// picked up without asking the shell for its environment.
var shellHistoryNames = []string{".bash_history", ".zsh_history", ".zhistory", ".history"}

// readRemoteShellHistory reads the history files of the host behind sh over
// the tab's own SFTP channel. A shell without SFTP (a test double, an sshd
// with the subsystem disabled) or a host with no history file is not an
// error: the completer simply keeps the user's own records.
func readRemoteShellHistory(sh io.Writer) map[string][]byte {
	op, ok := sh.(interface {
		SFTP() (*sftp.Client, error)
	})
	if !ok {
		return nil
	}
	sc, err := op.SFTP()
	if err != nil {
		return nil
	}
	defer sc.Close()
	home, err := sc.RealPath(".")
	if err != nil || home == "" {
		return nil
	}
	names := append([]string(nil), shellHistoryNames...)
	if entries, err := sc.ReadDir(home); err == nil {
		for _, e := range entries {
			base := e.Name()
			if e.IsDir() || containsName(shellHistoryNames, base) {
				continue
			}
			if strings.Contains(strings.ToLower(base), "history") {
				names = append(names, base)
			}
		}
	}
	files := map[string][]byte{}
	for _, name := range names {
		if len(files) >= completerHistoryMaxFiles {
			break
		}
		if data := readSFTPTail(sc, path.Join(home, name)); len(data) > 0 {
			files[name] = data
		}
	}
	return files
}

// readLocalShellHistory reads this machine's history files for a local shell
// tab: $HISTFILE when set, then the default names of bash and zsh.
func readLocalShellHistory() map[string][]byte {
	home, _ := os.UserHomeDir()
	return readLocalShellHistoryFrom(home, os.Getenv("HISTFILE"))
}

// readLocalShellHistoryFrom is the part of a local read that names its files,
// split out so a test can point it at a temp directory instead of the user's
// own home.
func readLocalShellHistoryFrom(home, histfile string) map[string][]byte {
	var paths []string
	if histfile != "" {
		paths = append(paths, histfile)
	}
	if home != "" {
		paths = append(paths, filepath.Join(home, ".bash_history"), filepath.Join(home, ".zsh_history"))
	}
	files := map[string][]byte{}
	for _, p := range paths {
		if len(files) >= completerHistoryMaxFiles {
			break
		}
		if data := readLocalTail(p); len(data) > 0 {
			files[filepath.Base(p)] = data
		}
	}
	return files
}

// readSFTPTail reads one remote file's tail.
func readSFTPTail(sc *sftp.Client, p string) []byte {
	f, err := sc.Open(p)
	if err != nil {
		return nil
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.IsDir() {
		return nil
	}
	data, err := readTail(f, st.Size())
	if err != nil {
		return nil
	}
	return data
}

// readLocalTail reads one local file's tail.
func readLocalTail(p string) []byte {
	f, err := os.Open(p)
	if err != nil {
		return nil
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.IsDir() {
		return nil
	}
	data, err := readTail(f, st.Size())
	if err != nil {
		return nil
	}
	return data
}

// readTail reads at most completerHistoryMaxBytes of a file from its end.
// When the file was longer, the bytes up to the first newline are dropped: a
// half line is not a command, and offering it would suggest something the user
// never typed.
func readTail(r io.ReadSeeker, size int64) ([]byte, error) {
	cut := false
	if size > completerHistoryMaxBytes {
		if _, err := r.Seek(size-completerHistoryMaxBytes, io.SeekStart); err != nil {
			return nil, err
		}
		cut = true
	}
	data, err := io.ReadAll(io.LimitReader(r, completerHistoryMaxBytes))
	if err != nil {
		return nil, err
	}
	if cut {
		i := bytes.IndexByte(data, '\n')
		if i < 0 {
			return nil, nil
		}
		data = data[i+1:]
	}
	return data, nil
}

func containsName(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}
