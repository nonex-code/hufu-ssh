package facts

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/nonex-code/hufu-ssh/internal/appdir"
)

// Dir is ~/.hufu-ssh/facts, where one JSON snapshot per host is cached.
func Dir() (string, error) {
	d, err := appdir.Dir()
	if err != nil {
		return "", err
	}
	return filepath.Join(d, "facts"), nil
}

// Path is the cache file of one host. The host alias is a file name here, so
// anything that could escape the directory is refused rather than cleaned:
// a wrong alias must never overwrite another host's snapshot or a file
// outside ~/.hufu-ssh/facts.
func Path(host string) (string, error) {
	dir, err := Dir()
	if err != nil {
		return "", err
	}
	name := strings.TrimSpace(host)
	if name == "" {
		return "", fmt.Errorf("facts: host is required")
	}
	if strings.ContainsAny(name, `/\:`) || name == "." || name == ".." || strings.Contains(name, "..") {
		return "", fmt.Errorf("facts: invalid host alias %q", host)
	}
	return filepath.Join(dir, name+".json"), nil
}

// Save writes the snapshot to the host's cache file and returns its path.
func Save(host string, f Facts) (string, error) {
	p, err := Path(host)
	if err != nil {
		return "", err
	}
	if f.Host == "" {
		f.Host = host
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return "", err
	}
	b, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return "", err
	}
	b = append(b, '\n')
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return "", err
	}
	if err := os.Rename(tmp, p); err != nil {
		_ = os.Remove(tmp)
		return "", err
	}
	return p, nil
}

// Load reads the host's cached snapshot.
func Load(host string) (Facts, error) {
	p, err := Path(host)
	if err != nil {
		return Facts{}, err
	}
	return LoadFile(p)
}

// LoadFile reads a snapshot from an explicit path (used by `check --facts`).
func LoadFile(path string) (Facts, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return Facts{}, err
	}
	var f Facts
	if err := json.Unmarshal(b, &f); err != nil {
		return Facts{}, fmt.Errorf("facts: parse %s: %w", path, err)
	}
	return f, nil
}
