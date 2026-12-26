package container_test

import (
	"strings"
	"testing"

	"github.com/nonex-code/hufu-ssh/internal/container"
)

// Real docker 18.09.0 output captured on the WSL host (issue #17, §A): the
// reported 7 column probe had a literal "-" where {{.State}} used to be; with
// the D-1 template the same three rows are these 6 columns. The 64 character
// ids are what --no-trunc gives; t-debian shows the empty Ports field (two
// tabs in a row) that is a valid row.
const docker1809Fixture = "b5cc00a073d06136dff510cd2a8aa69aa3634ba692f85b8d5fdbd1794a2b475f\tmochi-forge\tghcr.io/magland/mochi:latest\tUp 21 hours\t0.0.0.0:3000->3000/tcp\t2026-12-10 17:09:32 +0800 CST\n" +
	"7c7d34981f41d6a335018ab6d263ef67587283b5da32a9f9213726cc8b48fcdb\tt-debian\tdocker.1panel.live/library/debian:12\tUp About a minute\t\t2026-12-06 11:10:52 +0800 CST\n" +
	"21535809898d96bb60fe7073652f36a16951aa5044d26cb1d84b8117af81f336\toe\tdocker.1panel.live/openeuler/openeuler:24.03\tExited (255) 2 weeks ago\t\t2026-12-06 09:37:33 +0800 CST\n" +
	"2160b6dbab1241c54d88b3b0fcb4b53f6c1d5b765b29120ffd3ccd43b6a619f2\tupbeat_albattani\tsha256:14e4367d7e24ff365f7788e0d0b779923afcceacd6381546d63052f6b5a647ae\tExited (1) 2 weeks ago\t\t2026-11-07 17:00:00 +0800 CST\n"

// docker 24.x `docker ps -a --no-trunc --format '...'`: same six columns.
const dockerListFixture = "3f8a1b2c9d0e4f5a6b7c8d9e0f1a2b3c4d5e6f7a8b9c0d1e2f3a4b5c6d7e8f9a\tweb-app\tnginx:1.25\tUp 2 hours\t0.0.0.0:80->80/tcp, :::80->80/tcp\t2024-05-01 10:11:12 +0000 UTC\n" +
	"9a8b7c6d5e4f3a2b1c0d9e8f7a6b5c4d3e2f1a0b9c8d7e6f5a4b3c2d1e0f9a8b\tdb\tpostgres:16\tExited (0) 3 hours ago\t\t2024-04-30 08:00:00 +0000 UTC\n"

// podman 4.x `podman ps -a --no-trunc --format '...'`: same field order.
const podmanListFixture = "a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0c1d2e3f4a5b6c7d8e9f0a1b2\tredis\tredis:7\tUp 5 minutes\t0.0.0.0:6379->6379/tcp\t2024-05-02 09:00:00 +0800 CST\n"

const imagesFixture = "sha256:3f8a1b2c9d0e4f5a6b7c8d9e0f1a2b3c4d5e6f7a8b9c0d1e2f3a4b5c6d7e8f9a\tnginx:1.25\t187MB\n" +
	"sha256:9a8b7c6d5e4f3a2b1c0d9e8f7a6b5c4d3e2f1a0b9c8d7e6f5a4b3c2d1e0f9a8b\tpostgres:16\t432MB\n"

func TestParseList(t *testing.T) {
	cases := []struct {
		name    string
		backend container.Backend
		out     string
		want    []container.Container
	}{
		{
			name:    "docker 18.09 real output",
			backend: container.BackendDocker,
			out:     docker1809Fixture,
			want: []container.Container{
				{
					ID: "b5cc00a073d06136dff510cd2a8aa69aa3634ba692f85b8d5fdbd1794a2b475f", Name: "mochi-forge", Image: "ghcr.io/magland/mochi:latest",
					State: "running", Status: "Up 21 hours", Ports: "0.0.0.0:3000->3000/tcp", Created: "2026-12-10 17:09:32 +0800 CST",
				},
				{
					ID: "7c7d34981f41d6a335018ab6d263ef67587283b5da32a9f9213726cc8b48fcdb", Name: "t-debian", Image: "docker.1panel.live/library/debian:12",
					State: "running", Status: "Up About a minute", Ports: "", Created: "2026-12-06 11:10:52 +0800 CST",
				},
				{
					ID: "21535809898d96bb60fe7073652f36a16951aa5044d26cb1d84b8117af81f336", Name: "oe", Image: "docker.1panel.live/openeuler/openeuler:24.03",
					State: "exited", Status: "Exited (255) 2 weeks ago", Ports: "", Created: "2026-12-06 09:37:33 +0800 CST",
				},
				{
					ID: "2160b6dbab1241c54d88b3b0fcb4b53f6c1d5b765b29120ffd3ccd43b6a619f2", Name: "upbeat_albattani", Image: "sha256:14e4367d7e24ff365f7788e0d0b779923afcceacd6381546d63052f6b5a647ae",
					State: "exited", Status: "Exited (1) 2 weeks ago", Ports: "", Created: "2026-11-07 17:00:00 +0800 CST",
				},
			},
		},
		{
			name:    "docker 24",
			backend: container.BackendDocker,
			out:     dockerListFixture,
			want: []container.Container{
				{
					ID: "3f8a1b2c9d0e4f5a6b7c8d9e0f1a2b3c4d5e6f7a8b9c0d1e2f3a4b5c6d7e8f9a", Name: "web-app", Image: "nginx:1.25",
					State: "running", Status: "Up 2 hours", Ports: "0.0.0.0:80->80/tcp, :::80->80/tcp", Created: "2024-05-01 10:11:12 +0000 UTC",
				},
				{
					ID: "9a8b7c6d5e4f3a2b1c0d9e8f7a6b5c4d3e2f1a0b9c8d7e6f5a4b3c2d1e0f9a8b", Name: "db", Image: "postgres:16",
					State: "exited", Status: "Exited (0) 3 hours ago", Ports: "", Created: "2024-04-30 08:00:00 +0000 UTC",
				},
			},
		},
		{
			name:    "podman 4",
			backend: container.BackendPodman,
			out:     podmanListFixture,
			want: []container.Container{
				{
					ID: "a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0c1d2e3f4a5b6c7d8e9f0a1b2", Name: "redis", Image: "redis:7",
					State: "running", Status: "Up 5 minutes", Ports: "0.0.0.0:6379->6379/tcp", Created: "2024-05-02 09:00:00 +0800 CST",
				},
			},
		},
		{
			name:    "empty output is an empty list",
			backend: container.BackendDocker,
			out:     "\n\n  \n",
			want:    nil,
		},
		{
			name:    "crlf line ending",
			backend: container.BackendDocker,
			out:     strings.ReplaceAll(dockerListFixture, "\n", "\r\n"),
			want: []container.Container{
				{
					ID: "3f8a1b2c9d0e4f5a6b7c8d9e0f1a2b3c4d5e6f7a8b9c0d1e2f3a4b5c6d7e8f9a", Name: "web-app", Image: "nginx:1.25",
					State: "running", Status: "Up 2 hours", Ports: "0.0.0.0:80->80/tcp, :::80->80/tcp", Created: "2024-05-01 10:11:12 +0000 UTC",
				},
				{
					ID: "9a8b7c6d5e4f3a2b1c0d9e8f7a6b5c4d3e2f1a0b9c8d7e6f5a4b3c2d1e0f9a8b", Name: "db", Image: "postgres:16",
					State: "exited", Status: "Exited (0) 3 hours ago", Ports: "", Created: "2024-04-30 08:00:00 +0000 UTC",
				},
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := container.ParseList(tc.backend, tc.out)
			if err != nil {
				t.Fatalf("ParseList: %v", err)
			}
			if len(got) != len(tc.want) {
				t.Fatalf("got %d containers, want %d: %+v", len(got), len(tc.want), got)
			}
			for i := range tc.want {
				if got[i] != tc.want[i] {
					t.Errorf("row %d = %+v, want %+v", i, got[i], tc.want[i])
				}
			}
		})
	}
}

// D-1: the state is derived from the Status column, reading only its first
// word; anything else is "unknown", never a guess.
func TestStateFromStatus(t *testing.T) {
	cases := map[string]string{
		"Up 2 hours":                   "running",
		"Up 21 hours":                  "running",
		"Up About a minute":            "running",
		"Up 2 hours (healthy)":         "running",
		"Exited (0) 3 hours ago":       "exited",
		"Exited (255) 2 weeks ago":     "exited",
		"Restarting (1) 5 seconds ago": "restarting",
		"Created":                      "created",
		"Paused":                       "paused",
		"Dead":                         "dead",
		"Removal In Progress":          "removing",
		"":                             "",
		"something else entirely":      "unknown",
	}
	for in, want := range cases {
		if got := container.StateFromStatus(in); got != want {
			t.Errorf("StateFromStatus(%q) = %q, want %q", in, got, want)
		}
	}
}

// A7 (real output) regression: docker 18.09 has no {{.State}}, so a line that
// still carries seven fields (an older binary talking to a newer template, or
// the other way round) must be refused with the field count in the message
// instead of being silently folded into the wrong columns.
func TestParseListRejectsShortLine(t *testing.T) {
	short := "id-only\tname-only\tnginx:1.25\n"
	got, err := container.ParseList(container.BackendDocker, short)
	if err == nil {
		t.Fatalf("a 3 field line must fail, got %+v", got)
	}
	if !strings.Contains(err.Error(), "nginx:1.25") {
		t.Fatalf("the error must carry the raw line: %v", err)
	}
	if !strings.Contains(err.Error(), "3") {
		t.Fatalf("the error must say how many fields it saw: %v", err)
	}
	if got != nil {
		t.Fatalf("no partial list on error: %+v", got)
	}

	// One malformed line among good ones fails the whole parse rather than
	// silently dropping a container.
	mixed := dockerListFixture + "oops\n"
	if _, err := container.ParseList(container.BackendDocker, mixed); err == nil {
		t.Fatal("a malformed line in the middle must fail the parse")
	}

	// A non-container line (a docker warning on stderr, a shell banner) is
	// also an error, not a skipped line.
	if _, err := container.ParseList(container.BackendDocker, "WARNING: something\n"); err == nil {
		t.Fatal("a plain text line must fail the parse")
	}

	// Too many fields is malformed too: seven columns is the old template
	// that asked for {{.State}}, and it is no longer what this code builds.
	old := "id\tname\tnginx:1.25\trunning\tUp 2 hours\t\t2024-05-01 10:11:12 +0000 UTC\n"
	if _, err := container.ParseList(container.BackendDocker, old); err == nil {
		t.Fatal("a 7 field line must fail the parse")
	}
}

func TestParseListRefusesKubectl(t *testing.T) {
	if _, err := container.ParseList(container.BackendKubectl, dockerListFixture); err == nil {
		t.Fatal("kubectl is not a list backend in M1")
	}
}

func TestParseImages(t *testing.T) {
	got, err := container.ParseImages(imagesFixture)
	if err != nil {
		t.Fatalf("ParseImages: %v", err)
	}
	want := []container.Image{
		{ID: "sha256:3f8a1b2c9d0e4f5a6b7c8d9e0f1a2b3c4d5e6f7a8b9c0d1e2f3a4b5c6d7e8f9a", RepoTag: "nginx:1.25", Size: "187MB"},
		{ID: "sha256:9a8b7c6d5e4f3a2b1c0d9e8f7a6b5c4d3e2f1a0b9c8d7e6f5a4b3c2d1e0f9a8b", RepoTag: "postgres:16", Size: "432MB"},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d images, want %d: %+v", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("image %d = %+v, want %+v", i, got[i], want[i])
		}
	}
	if empty, err := container.ParseImages(""); err != nil || len(empty) != 0 {
		t.Fatalf("empty output = %v, %v", empty, err)
	}
	if _, err := container.ParseImages("id\tnginx:1.25\n"); err == nil {
		t.Fatal("a 2 field image line must fail")
	}
	// A 12 character id (an older docker without --no-trunc) still parses:
	// the column is the id either way, only its length differs.
	short, err := container.ParseImages("3f8a1b2c9d0e\tnginx:1.25\t187MB\n")
	if err != nil || len(short) != 1 || short[0].ID != "3f8a1b2c9d0e" {
		t.Fatalf("short id = %+v, %v", short, err)
	}
}

// A <none>:<none> image (a dangling layer) is a legitimate row with a colon:
// the parser must not treat the colon as a separator.
func TestParseImagesKeepsDanglingTag(t *testing.T) {
	got, err := container.ParseImages("sha256:abc123\t<none>:<none>\t12MB\n")
	if err != nil {
		t.Fatalf("ParseImages: %v", err)
	}
	if len(got) != 1 || got[0].RepoTag != "<none>:<none>" {
		t.Fatalf("dangling image = %+v", got)
	}
}
