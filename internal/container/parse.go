package container

import (
	"fmt"
	"strings"
)

const (
	listFields  = 6
	imageFields = 3
)

// StateFromStatus derives a container state from docker's Status column. The
// ps formatter writes one of a few leading words there, and that column exists
// on every docker version (18.09 has no {{.State}}, #17 D-1). It reads only
// the first word: a status it does not recognise stays "unknown" rather than
// guessing, and a runtime that words the status differently still lands on a
// known state. podman and nerdctl print the docker wording ("Up 2 minutes",
// "Exited (0) 3 hours ago"), so one derivation covers all three runtimes.
func StateFromStatus(status string) string {
	fields := strings.Fields(strings.TrimSpace(status))
	if len(fields) == 0 {
		return ""
	}
	switch strings.ToLower(fields[0]) {
	case "up":
		return "running"
	case "exited":
		return "exited"
	case "restarting":
		return "restarting"
	case "created":
		return "created"
	case "paused":
		return "paused"
	case "dead":
		return "dead"
	case "removal":
		return "removing"
	}
	return "unknown"
}

// ParseList splits the tab separated output of ListCommand into containers.
// A line with the wrong number of fields is an error, not a container with
// empty columns: silently inventing Image="" would show data the host never
// sent. The offending line goes into the error so the raw answer is not lost.
// State comes from Status (see StateFromStatus), not from the host.
func ParseList(b Backend, out string) ([]Container, error) {
	if _, err := commandExe(b); err != nil {
		return nil, err
	}
	var list []Container
	for n, line := range splitLines(out) {
		f, err := fields(line, listFields, fmt.Sprintf("container list line %d", n+1))
		if err != nil {
			return nil, err
		}
		list = append(list, Container{
			ID:      f[0],
			Name:    f[1],
			Image:   f[2],
			State:   StateFromStatus(f[3]),
			Status:  f[3],
			Ports:   f[4],
			Created: f[5],
		})
	}
	return list, nil
}

// ParseImages splits the tab separated output of ImagesCommand. Same rule as
// ParseList: a short line is an error that carries the raw text.
func ParseImages(out string) ([]Image, error) {
	var list []Image
	for n, line := range splitLines(out) {
		f, err := fields(line, imageFields, fmt.Sprintf("image list line %d", n+1))
		if err != nil {
			return nil, err
		}
		list = append(list, Image{ID: f[0], RepoTag: f[1], Size: f[2]})
	}
	return list, nil
}

// splitLines drops blank lines (a trailing newline, a CR from a pty) but
// keeps everything else, so a malformed line is reported rather than skipped.
func splitLines(out string) []string {
	var lines []string
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimRight(line, "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		lines = append(lines, line)
	}
	return lines
}

// fields splits one line on tabs and requires exactly want columns.
func fields(line string, want int, what string) ([]string, error) {
	f := strings.Split(line, "\t")
	if len(f) != want {
		return nil, fmt.Errorf("container: %s has %d tab separated fields, want %d: %q", what, len(f), want, line)
	}
	return f, nil
}
