package gui

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// F5.2.1 regression: readAudit reads only the last 256 KiB. The seam can land
// exactly on a record boundary, and dropping that first line unconditionally
// used to hide a complete audit record from the activity page.
func TestReadAuditKeepsRecordAtTailSeam(t *testing.T) {
	const tailBytes = 256 << 10

	prefix := `{"ts":"2026-01-01T00:00:00Z","op":"exec","host":"h","command":"`
	suffix := `","ok":true}`
	padLen := 127 - len(prefix) - len(suffix)
	if padLen < 1 {
		t.Fatalf("record template is too long: %d", len(prefix)+len(suffix))
	}
	line := prefix + strings.Repeat("a", padLen) + suffix + "\n"
	if len(line) != 128 {
		t.Fatalf("line length = %d, want 128", len(line))
	}
	const records = tailBytes / 128 // exactly fills the read window

	cases := []struct {
		name     string
		firstPad int
		want     int
		comment  string
	}{
		{"seam_on_boundary", 0, records, "the whole window starts at a record"},
		{"seam_inside_record", 1, records - 1, "the first line in the window is a tail"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "audit.log")
			var b bytes.Buffer
			b.WriteString(strings.Repeat("x", 10)) // not JSON: filler before the window
			b.WriteString("\n")
			for i := 0; i < records; i++ {
				if i == 0 && tc.firstPad > 0 {
					// One byte longer moves the 256 KiB seam one byte into the
					// first record in the window.
					b.WriteString(prefix + strings.Repeat("a", padLen+tc.firstPad) + suffix + "\n")
					continue
				}
				b.WriteString(line)
			}
			if err := os.WriteFile(path, b.Bytes(), 0o600); err != nil {
				t.Fatal(err)
			}

			got := readAudit(path, records+10)
			if len(got) != tc.want {
				t.Fatalf("%s: entries = %d, want %d (%s)", tc.name, len(got), tc.want, tc.comment)
			}
			for _, e := range got {
				if e.Op != "exec" || !e.OK {
					t.Fatalf("%s: corrupt entry %+v", tc.name, e)
				}
			}
		})
	}
}

// F5.2.2: an export is the complete trail, so rotated archives must be part of
// it; they used to be invisible to readAuditAll and disappeared from exports.
func TestReadAuditAllIncludesRotatedFiles(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "audit.log")
	write := func(name, op string) {
		t.Helper()
		line := fmt.Sprintf(`{"ts":"2026-01-01T00:00:00Z","op":%q,"host":"h","ok":true}`+"\n", op)
		if err := os.WriteFile(filepath.Join(dir, name), []byte(line), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("audit.log.20240101T000000.000000000", "first")
	write("audit.log.20240102T000000.000000000", "second")
	write("audit.log", "third")

	got := readAuditAll(path)
	if len(got) != 3 {
		t.Fatalf("entries = %d, want 3: %+v", len(got), got)
	}
	var ops []string
	for _, e := range got {
		ops = append(ops, e.Op)
	}
	if strings.Join(ops, ",") != "first,second,third" {
		t.Fatalf("export order = %v, want oldest first", ops)
	}

	var out bytes.Buffer
	if err := exportAuditJSONL(&out, got); err != nil {
		t.Fatal(err)
	}
	for _, op := range []string{"first", "second", "third"} {
		if !strings.Contains(out.String(), `"op":"`+op+`"`) {
			t.Fatalf("export lost %q:\n%s", op, out.String())
		}
	}
}

// A pruned archive or missing trail is not an error: the export just contains
// what is still on disk.
func TestReadAuditAllToleratesMissingFiles(t *testing.T) {
	if got := readAuditAll(filepath.Join(t.TempDir(), "audit.log")); len(got) != 0 {
		t.Fatalf("missing trail returned %d entries", len(got))
	}
}
