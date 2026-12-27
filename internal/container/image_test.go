package container

import (
	"strings"
	"testing"
)

// The exact argv of every image command, for both runtimes. A change to the
// words a user confirms in the strip has to show up here.
func TestImageCommands(t *testing.T) {
	cases := []struct {
		name string
		got  func(Backend) (string, error)
		want string
	}{
		{"pull", func(b Backend) (string, error) { return PullImageCommand(b, "nginx:1.25") }, "EXE pull 'nginx:1.25'"},
		{"pull registry with port", func(b Backend) (string, error) { return PullImageCommand(b, "registry.local:5000/team/app:v2") },
			"EXE pull 'registry.local:5000/team/app:v2'"},
		{"push", func(b Backend) (string, error) { return PushImageCommand(b, "registry.local:5000/team/app:v2") },
			"EXE push 'registry.local:5000/team/app:v2'"},
		{"load", func(b Backend) (string, error) { return LoadImageCommand(b, "/tmp/nginx.tar") }, "EXE load -i '/tmp/nginx.tar'"},
		{"save", func(b Backend) (string, error) { return SaveImageCommand(b, "nginx:1.25", "/root/nginx.tar") },
			"EXE save -o '/root/nginx.tar' 'nginx:1.25'"},
		{"tag", func(b Backend) (string, error) {
			return TagImageCommand(b, "nginx:1.25", "registry.local:5000/team/nginx:1.25")
		},
			"EXE tag 'nginx:1.25' 'registry.local:5000/team/nginx:1.25'"},
		{"rmi", func(b Backend) (string, error) { return RemoveImageCommand(b, "nginx:1.25", false) }, "EXE rmi 'nginx:1.25'"},
		{"rmi -f", func(b Backend) (string, error) { return RemoveImageCommand(b, "nginx:1.25", true) }, "EXE rmi -f 'nginx:1.25'"},
		{"builder prune", func(b Backend) (string, error) { return BuilderPruneCommand(b) }, "EXE builder prune -f"},
		{"image prune", func(b Backend) (string, error) { return ImagePruneCommand(b, false) }, "EXE image prune -f"},
		{"image prune -a", func(b Backend) (string, error) { return ImagePruneCommand(b, true) }, "EXE image prune -f -a"},
		{"build", func(b Backend) (string, error) { return BuildImageCommand(b, "app:dev", "", "/srv/app") },
			"EXE build -t 'app:dev' '/srv/app'"},
		{"build with dockerfile", func(b Backend) (string, error) {
			return BuildImageCommand(b, "app:dev", "/srv/app/Dockerfile.dev", "/srv/app")
		},
			"EXE build -t 'app:dev' -f '/srv/app/Dockerfile.dev' '/srv/app'"},
	}
	for _, b := range []Backend{BackendDocker, BackendPodman} {
		exe := string(b)
		for _, tc := range cases {
			got, err := tc.got(b)
			if err != nil {
				t.Errorf("%s/%s: %v", b, tc.name, err)
				continue
			}
			want := strings.ReplaceAll(tc.want, "EXE", exe)
			if got != want {
				t.Errorf("%s/%s: got %q, want %q", b, tc.name, got, want)
			}
		}
	}
}

// podman names the search columns differently from docker; each backend gets
// the template its own runtime understands.
func TestSearchImageCommandFormat(t *testing.T) {
	docker, err := SearchImageCommand(BackendDocker, "nginx")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(docker, "{{.StarCount}}") || !strings.Contains(docker, "{{.IsOfficial}}") {
		t.Fatalf("docker template = %q", docker)
	}
	if !strings.HasPrefix(docker, "docker search --format '") || !strings.HasSuffix(docker, " 'nginx'") {
		t.Fatalf("docker search command = %q", docker)
	}
	podman, err := SearchImageCommand(BackendPodman, "library/alpine")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(podman, "{{.Stars}}") || !strings.Contains(podman, "{{.Official}}") {
		t.Fatalf("podman template = %q", podman)
	}
	if !strings.HasPrefix(podman, "podman search --format '") || !strings.HasSuffix(podman, " 'library/alpine'") {
		t.Fatalf("podman search command = %q", podman)
	}
	// The template is single-quoted, so its braces reach the runtime and not
	// the remote shell.
	if strings.Count(docker, "'") != 4 {
		t.Fatalf("the template and the term must be the only quoted parts: %q", docker)
	}
}

// The reference shape allows '+': the value goes through Quote, so it stays one
// word. The 容器 tab calls this same ValidateImageRef (TestOpsShareImageRefCheck
// pins it from the other side), so the two tabs agree on it.
func TestImageRefAllowsPlus(t *testing.T) {
	if err := ValidateImageRef("nginx:1.25+patched"); err != nil {
		t.Errorf("a '+' is one quoted word, not a refusal: %v", err)
	}
	if err := ValidateImageRef("+nginx"); err == nil {
		t.Error("a reference still cannot start with '+'")
	}
}

// Nothing that is not an image reference, a path or a search term is ever
// built: the value is refused before Quote sees it.
func TestImageCommandsRefuseHostileValues(t *testing.T) {
	refs := []string{
		"",
		"   ",
		"-rm",
		"nginx; rm -rf /",
		"nginx:1.25 | sh",
		"$(id)",
		"`id`",
		"nginx:1.25 && curl evil",
		"nginx:1.25\nrm -rf /",
		"nginx\x00:1.25",
		"nginx 1.25",
		"'quoted'",
		strings.Repeat("a", imageRefMaxLen+1),
	}
	for _, ref := range refs {
		if _, err := PullImageCommand(BackendDocker, ref); err == nil {
			t.Errorf("pull must refuse %q", ref)
		}
		if _, err := PushImageCommand(BackendDocker, ref); err == nil {
			t.Errorf("push must refuse %q", ref)
		}
		if _, err := RemoveImageCommand(BackendDocker, ref, true); err == nil {
			t.Errorf("rmi must refuse %q", ref)
		}
		if _, err := TagImageCommand(BackendDocker, "nginx:1.25", ref); err == nil {
			t.Errorf("tag destination must refuse %q", ref)
		}
		if _, err := BuildImageCommand(BackendDocker, ref, "", "/srv/app"); err == nil {
			t.Errorf("build tag must refuse %q", ref)
		}
	}
	paths := []string{
		"",
		"-i",
		"/tmp/x.tar\n/bin/sh",
		"/tmp/\x00x.tar",
		strings.Repeat("p", imagePathMaxLen+1),
	}
	for _, p := range paths {
		if _, err := LoadImageCommand(BackendDocker, p); err == nil {
			t.Errorf("load must refuse path %q", p)
		}
		if _, err := SaveImageCommand(BackendDocker, "nginx:1.25", p); err == nil {
			t.Errorf("save must refuse path %q", p)
		}
		if _, err := BuildImageCommand(BackendDocker, "app:dev", "", p); err == nil {
			t.Errorf("build must refuse context %q", p)
		}
	}
	terms := []string{"", "  ", "-s", "nginx; sh", "nginx\nrm", "$(id)", strings.Repeat("t", imageSearchMaxLen+1)}
	for _, term := range terms {
		if _, err := SearchImageCommand(BackendDocker, term); err == nil {
			t.Errorf("search must refuse term %q", term)
		}
	}
	// A path with a space or a quote is a real path: it is quoted, not refused.
	if cmd, err := LoadImageCommand(BackendDocker, "/tmp/my images/nginx.tar"); err != nil {
		t.Fatalf("a path with a space must be accepted: %v", err)
	} else if cmd != `docker load -i '/tmp/my images/nginx.tar'` {
		t.Fatalf("quoted path = %q", cmd)
	}
	if cmd, err := LoadImageCommand(BackendDocker, "/tmp/it's.tar"); err != nil {
		t.Fatalf("a path with a quote must be accepted: %v", err)
	} else if !strings.Contains(cmd, `'\''`) {
		t.Fatalf("the quote in the path was not escaped: %q", cmd)
	}
	// A ';' in a file name is one quoted word, not a second command.
	if cmd, err := LoadImageCommand(BackendDocker, "/tmp/x.tar; rm -rf /"); err != nil {
		t.Fatalf("a path with a semicolon must be accepted and quoted: %v", err)
	} else if cmd != `docker load -i '/tmp/x.tar; rm -rf /'` {
		t.Fatalf("the semicolon path escaped its quoting: %q", cmd)
	}
}

// Tagging onto the same reference would either fail or be a no-op; both are a
// mistake worth refusing before anything runs.
func TestTagImageRefusesSameRef(t *testing.T) {
	if _, err := TagImageCommand(BackendDocker, "nginx:1.25", "nginx:1.25"); err == nil {
		t.Fatal("tagging an image onto itself must be refused")
	}
}

// kubectl is not a runtime for these commands.
func TestImageCommandsRefuseKubectl(t *testing.T) {
	if _, err := PullImageCommand(BackendKubectl, "nginx:1.25"); err == nil {
		t.Fatal("pull must refuse kubectl")
	}
	if _, err := BuilderPruneCommand(BackendKubectl); err == nil {
		t.Fatal("builder prune must refuse kubectl")
	}
}

// ParseImageSearch reads both runtimes' output: docker's and podman's tabs are
// the same columns, the star and official columns sit at the end so a tab in a
// description cannot move them, and a banner line is skipped.
func TestParseImageSearch(t *testing.T) {
	// docker's .IsOfficial prints true/false, podman's .Official the same.
	dockerTrue := "nginx\tOfficial build of Nginx.\t20137\ttrue\nbitnami/nginx\tBitnami\t78\tfalse\n"
	podman := "docker.io/library/nginx\tOfficial build of Nginx.\t20137\ttrue\n"

	rows := ParseImageSearch(dockerTrue)
	if len(rows) != 2 {
		t.Fatalf("rows = %+v", rows)
	}
	if rows[0].Name != "nginx" || rows[0].Stars != "20137" || !rows[0].Official {
		t.Fatalf("first row = %+v", rows[0])
	}
	if rows[0].Description != "Official build of Nginx." {
		t.Fatalf("description = %q", rows[0].Description)
	}
	if rows[1].Official {
		t.Fatalf("second row = %+v", rows[1])
	}
	pod := ParseImageSearch(podman)
	if len(pod) != 1 || pod[0].Name != "docker.io/library/nginx" || !pod[0].Official {
		t.Fatalf("podman rows = %+v", pod)
	}
	// A tab inside the description keeps the star and official columns.
	tabbed := ParseImageSearch("app\ttabs\tin here\t12\ttrue\n")
	if len(tabbed) != 1 || tabbed[0].Stars != "12" || !tabbed[0].Official {
		t.Fatalf("tabbed description = %+v", tabbed)
	}
	if got := tabbed[0].Description; got != "tabs in here" {
		t.Fatalf("tabbed description text = %q", got)
	}

	// A host with no network answer, a login banner and the plain header of an
	// older runtime produce no rows instead of bogus ones.
	for _, empty := range []string{"", "\n\n", "WARN[0000] short-name resolution enforced\n"} {
		if rows := ParseImageSearch(empty); len(rows) != 0 {
			t.Fatalf("output %q gave rows %+v", empty, rows)
		}
	}
}

func TestValidateImagePath(t *testing.T) {
	for _, ok := range []string{"/root/x.tar", "x.tar", "C:/tmp/x.tar", "/srv/my app/ctx"} {
		if err := ValidateImagePath(ok); err != nil {
			t.Errorf("path %q must be accepted: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "   ", "-x", "a\nb", "a\x00b"} {
		if err := ValidateImagePath(bad); err == nil {
			t.Errorf("path %q must be refused", bad)
		}
	}
}
