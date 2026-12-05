package daemon_test

import (
	"bufio"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"

	"github.com/nonex-code/hufu-ssh/internal/daemon"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

type auditLine struct {
	Op     string `json:"op"`
	Actor  string `json:"actor"`
	Source string `json:"source"`
	Host   string `json:"host"`
	Detail string `json:"detail"`
}

func readAuditFile(t *testing.T, path string) []auditLine {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("open audit trail: %v", err)
	}
	defer f.Close()
	var out []auditLine
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var e auditLine
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			t.Fatalf("bad audit line %q: %v", line, err)
		}
		out = append(out, e)
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// F4.4.3 / F5.1.1 regression: an unpinned host is trusted on first use when no
// window is in the loop, and that acceptance used to be audited as a GUI
// action by a human. Whoever actually dialled (AI tool, MCP tool, CLI) owns the
// record, otherwise the trail cannot answer "who trusted this host?".
func TestTOFUAuditUsesRequestSource(t *testing.T) {
	cases := []struct {
		name   string
		source string
		actor  string
	}{
		{"ai", proto.SourceAI, "ai"},
		{"mcp", proto.SourceMCP, "ai"},
		{"cli", proto.SourceCLI, "human"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			_, priv, err := ed25519.GenerateKey(rand.Reader)
			if err != nil {
				t.Fatal(err)
			}
			signer, err := ssh.NewSignerFromKey(priv)
			if err != nil {
				t.Fatal(err)
			}
			keyPath := filepath.Join(dir, "id_ed25519")
			writeKey(t, keyPath, priv)
			srv := startSSHServer(t, signer.PublicKey(), nil)

			// An empty host_key is the documented TOFU default: nothing is
			// pinned yet, so the first connection is a first meeting.
			hosts := `"tofu": ` + hostJSON(srv.addr, keyPath, "", "")
			_, ep := startDaemonFor(t, defaultJSON(hosts), dir, daemon.Options{})

			resp := call(t, ep, proto.Request{
				Op:      proto.OpExec,
				Source:  tc.source,
				Host:    "tofu",
				Command: []string{"echo", "hi"},
			})
			if resp.Error != nil {
				t.Fatalf("exec failed: %+v", resp.Error)
			}

			entries := readAuditFile(t, filepath.Join(dir, "audit.log"))
			var trust *auditLine
			for i := range entries {
				if entries[i].Op == "host_key_trust" && entries[i].Host == "tofu" {
					trust = &entries[i]
					break
				}
			}
			if trust == nil {
				t.Fatalf("no host_key_trust entry for a first-use host: %+v", entries)
			}
			if trust.Actor != tc.actor || trust.Source != tc.source {
				t.Fatalf("TOFU entry actor/source = %q/%q, want %q/%q",
					trust.Actor, trust.Source, tc.actor, tc.source)
			}
			if !strings.HasPrefix(trust.Detail, "SHA256:") {
				t.Fatalf("TOFU entry lost the fingerprint: %q", trust.Detail)
			}
		})
	}
}
