package container_test

import (
	"strings"
	"testing"

	"github.com/nonex-code/hufu-ssh/internal/container"
	"github.com/nonex-code/hufu-ssh/internal/shellast"
)

func TestComposeLSCommand(t *testing.T) {
	got, err := container.ComposeLSCommand(container.BackendDocker)
	if err != nil {
		t.Fatalf("ComposeLSCommand: %v", err)
	}
	want := "docker compose ls 2>/dev/null || docker-compose ls"
	if got != want {
		t.Fatalf("compose ls = %q, want %q", got, want)
	}
	podman, err := container.ComposeLSCommand(container.BackendPodman)
	if err != nil {
		t.Fatal(err)
	}
	if podman != "podman compose ls 2>/dev/null || podman-compose ls" {
		t.Fatalf("podman compose ls = %q", podman)
	}
	if _, err := container.ComposeLSCommand(container.BackendKubectl); err == nil {
		t.Fatal("kubectl is not a compose backend")
	}
}

func TestComposeCommand(t *testing.T) {
	cases := []struct {
		action  string
		project string
		dir     string
		tail    int
		want    string
	}{
		{"ps", "web", "", 0, "docker compose -p 'web' ps -a 2>/dev/null || docker-compose -p 'web' ps -a"},
		{"logs", "web", "", 50, "docker compose -p 'web' logs --tail 50 2>/dev/null || docker-compose -p 'web' logs --tail 50"},
		{"logs", "web", "", 0, "docker compose -p 'web' logs --tail 200 2>/dev/null || docker-compose -p 'web' logs --tail 200"},
		{"down", "web", "", 0, "docker compose -p 'web' down 2>/dev/null || docker-compose -p 'web' down"},
		{"restart", "web", "", 0, "docker compose -p 'web' restart 2>/dev/null || docker-compose -p 'web' restart"},
		{"up", "web", "/srv/app", 0, "cd '/srv/app' && docker compose -p 'web' up -d 2>/dev/null || docker-compose -p 'web' up -d"},
		{"ps", "web", "/srv/app", 0, "cd '/srv/app' && docker compose -p 'web' ps -a 2>/dev/null || docker-compose -p 'web' ps -a"},
		{"ls", "", "/srv/app", 0, "cd '/srv/app' && docker compose ls 2>/dev/null || docker-compose ls"},
	}
	for _, tc := range cases {
		got, err := container.ComposeCommand(container.BackendDocker, tc.action, tc.project, tc.dir, tc.tail)
		if err != nil {
			t.Errorf("ComposeCommand(%s, %s, %s): %v", tc.action, tc.project, tc.dir, err)
			continue
		}
		if got != tc.want {
			t.Errorf("ComposeCommand(%s) = %q, want %q", tc.action, got, tc.want)
		}
	}
	got, err := container.ComposeCommand(container.BackendPodman, "down", "web", "", 0)
	if err != nil || !strings.HasPrefix(got, "podman compose -p 'web' down") {
		t.Fatalf("podman down = %q, %v", got, err)
	}
}

func TestComposeCommandValidation(t *testing.T) {
	// up needs the directory: compose resolves the compose file from cwd.
	if _, err := container.ComposeCommand(container.BackendDocker, "up", "web", "", 0); err == nil {
		t.Fatal("compose up without dir must be refused")
	}
	for _, bad := range []string{"", "Web", "a b", "web;id", "$(id)", "-p", "--help", "web\nrm", strings.Repeat("a", 64)} {
		if err := container.ValidateComposeProject(bad); err == nil {
			t.Errorf("project %q must be refused", bad)
		}
		if _, err := container.ComposeCommand(container.BackendDocker, "down", bad, "", 0); err == nil {
			t.Errorf("ComposeCommand down %q must be refused", bad)
		}
	}
	for _, good := range []string{"web", "web-1", "web_app", "0app"} {
		if err := container.ValidateComposeProject(good); err != nil {
			t.Errorf("ValidateComposeProject(%q) = %v", good, err)
		}
	}
	if _, err := container.ComposeCommand(container.BackendDocker, "pause", "web", "", 0); err == nil {
		t.Fatal("an unknown compose action must be refused")
	}
	for _, bad := range []string{"a\nb", "a\x00b", "/x\nrm -rf /"} {
		if _, err := container.ComposeCommand(container.BackendDocker, "up", "web", bad, 0); err == nil {
			t.Errorf("dir %q must be refused", bad)
		}
	}
}

// The a quoted dir keeps the shell in one command and one argument.
func TestComposeCommandsPassShellast(t *testing.T) {
	cmds := []string{}
	for _, b := range []container.Backend{container.BackendDocker, container.BackendPodman} {
		ls, err := container.ComposeLSCommand(b)
		if err != nil {
			t.Fatal(err)
		}
		cmds = append(cmds, ls)
		for _, action := range append(append([]string{}, container.ComposeReadActions...), container.ComposeWriteActions...) {
			cmd, err := container.ComposeCommand(b, action, "web", "/srv/my app", 100)
			if err != nil {
				t.Fatalf("%s %s: %v", b, action, err)
			}
			cmds = append(cmds, cmd)
		}
	}
	for _, cmd := range cmds {
		if strings.ContainsAny(cmd, "$`") {
			t.Fatalf("%q contains a shell expansion", cmd)
		}
		if v, blocks, reviews := shellast.Decide(cmd, testPolicy); v != shellast.VerdictAllow {
			t.Fatalf("%q must not be flagged: %v blocks=%v reviews=%v", cmd, v, blocks, reviews)
		}
	}
}

func TestComposeProjectListed(t *testing.T) {
	out := "NAME                STATUS              CONFIG FILES\n" +
		"web-admin           running(2)          /srv/admin/compose.yaml\n" +
		"web                 running(3)          /srv/web/compose.yaml\n" +
		"blog                exited(1)           /srv/blog/docker-compose.yml\n"
	if !container.ComposeProjectListed(out, "web") {
		t.Fatal("web must be listed")
	}
	if container.ComposeProjectListed(out, "we") {
		t.Fatal("a prefix must not match")
	}
	if container.ComposeProjectListed(out, "") {
		t.Fatal("an empty project must not match")
	}
	if container.ComposeProjectListed("NAME STATUS CONFIG FILES\n", "web") {
		t.Fatal("the header row must not match")
	}
	if !container.ComposeProjectListed("web   running(1)   /srv/web/compose.yaml\r\n", "web") {
		t.Fatal("crlf rows must match too")
	}
}

// ParseComposeProjects is what the GUI's Compose tab lists.
func TestParseComposeProjects(t *testing.T) {
	out := "NAME                STATUS              CONFIG FILES\n" +
		"web-admin           running(2)          /srv/admin/compose.yaml\n" +
		"web                 running(3)          /srv/web/compose.yaml\n" +
		"blog                exited(1)           /srv/blog/docker-compose.yml\n" +
		"warning: no config  \n" +
		"\n"
	got := container.ParseComposeProjects(out)
	want := []string{"web-admin", "web", "blog"}
	if len(got) != len(want) {
		t.Fatalf("projects = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("project %d = %q, want %q", i, got[i], want[i])
		}
	}
	if empty := container.ParseComposeProjects("NAME STATUS CONFIG FILES\n"); len(empty) != 0 {
		t.Fatalf("header only = %v", empty)
	}
	if empty := container.ParseComposeProjects(""); len(empty) != 0 {
		t.Fatalf("empty = %v", empty)
	}
	// A row with a dotted first field is not a valid project name and is
	// skipped rather than shown.
	if got := container.ParseComposeProjects("NAME STATUS\nBad.Project running\ngood running\n"); len(got) != 1 || got[0] != "good" {
		t.Fatalf("dotted = %v", got)
	}
}

func TestComposePlan(t *testing.T) {
	lines := container.ComposePlan("down", "docker compose -p 'web' down", true, true)
	joined := strings.Join(lines, "\n")
	if lines[0] != "docker compose -p 'web' down" {
		t.Fatalf("plan = %v", lines)
	}
	for _, want := range []string{"不带 -v", "人工审批", "compose ls 里存在"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("plan %q misses %q", joined, want)
		}
	}
	missing := strings.Join(container.ComposePlan("restart", "x", true, false), "\n")
	if !strings.Contains(missing, "没有这个项目") {
		t.Fatalf("plan = %q", missing)
	}
	unchecked := strings.Join(container.ComposePlan("up", "x", false, false), "\n")
	if strings.Contains(unchecked, "compose ls 里") {
		t.Fatalf("an unchecked plan must not claim a verdict: %q", unchecked)
	}
}
