package container_test

import (
	"strings"
	"testing"

	"github.com/nonex-code/hufu-ssh/internal/container"
)

// docker 24.x `docker ps -a --no-trunc --format '...'`: an exited container
// prints an empty Ports field (two tabs in a row), which is a valid row.
const dockerListFixture = "3f8a1b2c9d0e4f5a6b7c8d9e0f1a2b3c4d5e6f7a8b9c0d1e2f3a4b5c6d7e8f9a\tweb-app\tnginx:1.25\trunning\tUp 2 hours\t0.0.0.0:80->80/tcp, :::80->80/tcp\t2024-05-01 10:11:12 +0000 UTC\n" +
	"9a8b7c6d5e4f3a2b1c0d9e8f7a6b5c4d3e2f1a0b9c8d7e6f5a4b3c2d1e0f9a8b\tdb\tpostgres:16\texited\tExited (0) 3 hours ago\t\t2024-04-30 08:00:00 +0000 UTC\n"

// podman 4.x `podman ps -a --no-trunc --format '...'`: same field order.
const podmanListFixture = "a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0c1d2e3f4a5b6c7d8e9f0a1b2\tredis\tredis:7\trunning\tUp 5 minutes\t0.0.0.0:6379->6379/tcp\t2024-05-02 09:00:00 +0800 CST\n"

// docker 20.x prints the same seven columns; the created stamp has the same
// shape. Kept separate so a difference shows up as its own failing case.
const docker20ListFixture = "abcdef0123456789\tapi\tghcr.io/acme/api:2.1\texited\tExited (137) 2 days ago\t\t2024-03-15 22:01:03 +0000 UTC\n"

const imagesFixture = "3f8a1b2c9d0e\tnginx:1.25\t187MB\n9a8b7c6d5e4f\tpostgres:16\t432MB\n"

func TestParseList(t *testing.T) {
	cases := []struct {
		name    string
		backend container.Backend
		out     string
		want    []container.Container
	}{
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
			name:    "docker 20",
			backend: container.BackendDocker,
			out:     docker20ListFixture,
			want: []container.Container{
				{
					ID: "abcdef0123456789", Name: "api", Image: "ghcr.io/acme/api:2.1",
					State: "exited", Status: "Exited (137) 2 days ago", Created: "2024-03-15 22:01:03 +0000 UTC",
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
			out:     strings.ReplaceAll(docker20ListFixture, "\n", "\r\n"),
			want: []container.Container{
				{
					ID: "abcdef0123456789", Name: "api", Image: "ghcr.io/acme/api:2.1",
					State: "exited", Status: "Exited (137) 2 days ago", Created: "2024-03-15 22:01:03 +0000 UTC",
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

// A6: a short line is an error that carries the raw text, never a container
// with an empty Image.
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
	mixed := docker20ListFixture + "oops\n"
	if _, err := container.ParseList(container.BackendDocker, mixed); err == nil {
		t.Fatal("a malformed line in the middle must fail the parse")
	}

	// A non-container line (a docker warning on stderr, a shell banner) is
	// also an error, not a skipped line.
	if _, err := container.ParseList(container.BackendDocker, "WARNING: something\n"); err == nil {
		t.Fatal("a plain text line must fail the parse")
	}

	// Too many fields is malformed too.
	extra := docker20ListFixture + "\tmore\n"
	if _, err := container.ParseList(container.BackendDocker, strings.TrimSuffix(extra, "\n")); err == nil {
		t.Fatal("an 8 field line must fail the parse")
	}
}

func TestParseListRefusesKubectl(t *testing.T) {
	if _, err := container.ParseList(container.BackendKubectl, docker20ListFixture); err == nil {
		t.Fatal("kubectl is not a list backend in M1")
	}
}

func TestParseImages(t *testing.T) {
	got, err := container.ParseImages(imagesFixture)
	if err != nil {
		t.Fatalf("ParseImages: %v", err)
	}
	want := []container.Image{
		{ID: "3f8a1b2c9d0e", RepoTag: "nginx:1.25", Size: "187MB"},
		{ID: "9a8b7c6d5e4f", RepoTag: "postgres:16", Size: "432MB"},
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
}

// A <none>:<none> image (a dangling layer) is a legitimate row with a colon:
// the parser must not treat the colon as a separator.
func TestParseImagesKeepsDanglingTag(t *testing.T) {
	got, err := container.ParseImages("abc123\t<none>:<none>\t12MB\n")
	if err != nil {
		t.Fatalf("ParseImages: %v", err)
	}
	if len(got) != 1 || got[0].RepoTag != "<none>:<none>" {
		t.Fatalf("dangling image = %+v", got)
	}
}
