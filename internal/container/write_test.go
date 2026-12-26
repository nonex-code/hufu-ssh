package container_test

import (
	"strings"
	"testing"

	"github.com/nonex-code/hufu-ssh/internal/container"
	"github.com/nonex-code/hufu-ssh/internal/shellast"
)

func TestWriteCommand(t *testing.T) {
	cases := []struct {
		action  string
		backend container.Backend
		ref     string
		want    string
	}{
		{"start", container.BackendDocker, "web", "docker start 'web'"},
		{"stop", container.BackendDocker, "web", "docker stop 'web'"},
		{"restart", container.BackendDocker, "web-1.api", "docker restart 'web-1.api'"},
		{"rm", container.BackendPodman, "db", "podman rm 'db'"},
	}
	for _, tc := range cases {
		got, err := container.WriteCommand(tc.backend, tc.action, tc.ref)
		if err != nil {
			t.Errorf("WriteCommand(%s, %s): %v", tc.action, tc.backend, err)
			continue
		}
		if got != tc.want {
			t.Errorf("WriteCommand(%s, %s) = %q, want %q", tc.action, tc.backend, got, tc.want)
		}
	}
	// The four named forms are the same builder with the action fixed.
	for action, fn := range map[string]func(container.Backend, string) (string, error){
		"start":   container.StartCommand,
		"stop":    container.StopCommand,
		"restart": container.RestartCommand,
		"rm":      container.RemoveCommand,
	} {
		got, err := fn(container.BackendDocker, "web")
		want, _ := container.WriteCommand(container.BackendDocker, action, "web")
		if err != nil || got != want {
			t.Errorf("%s = %q, %v; want %q", action, got, err, want)
		}
	}
	// rm never carries -f: a running container has to be stopped first.
	rm, _ := container.RemoveCommand(container.BackendDocker, "web")
	if strings.Contains(rm, " -f") || strings.Contains(rm, "--force") {
		t.Fatalf("rm must not force: %q", rm)
	}
}

func TestWriteCommandRefusesBadActionAndBackend(t *testing.T) {
	if _, err := container.WriteCommand(container.BackendDocker, "kill", "web"); err == nil {
		t.Fatal("an action outside start/stop/restart/rm must be refused")
	}
	if _, err := container.WriteCommand(container.BackendDocker, "exec", "web"); err == nil {
		t.Fatal("exec is not a write action")
	}
	if _, err := container.WriteCommand(container.BackendKubectl, "restart", "web"); err == nil {
		t.Fatal("kubectl is not a write backend")
	}
	if _, err := container.WriteCommand(container.Backend("nerdctl"), "start", "web"); err == nil {
		t.Fatal("an unknown backend must be refused")
	}
	if _, err := container.WriteCommand(container.BackendDocker, "start", ""); err == nil {
		t.Fatal("an empty reference must be refused")
	}
}

// A changing command validates the reference before it quotes it: a quote, a
// space, a semicolon or a leading dash is refused outright instead of being
// escaped and passed along.
func TestValidateRefRefusesInjection(t *testing.T) {
	bad := []string{
		"",
		"   ",
		"-f",
		"--force",
		"x'; rm -rf / #",
		"x; reboot",
		"$(id)",
		"`id`",
		"a b",
		"web\nrm -rf /",
		"web/../../etc",
		"'web'",
		`web"`,
		"web|cat",
		"web&",
		"web>out",
		strings.Repeat("a", 256),
	}
	for _, ref := range bad {
		if err := container.ValidateRef(ref); err == nil {
			t.Errorf("ValidateRef(%q) must fail", ref)
		}
		// The command builders must refuse the same values.
		if _, err := container.RestartCommand(container.BackendDocker, ref); err == nil {
			t.Errorf("RestartCommand(%q) must fail", ref)
		}
	}
	good := []string{"web", "web-app", "web_1", "web.1", "3f8a1b2c9d0e", "A1"}
	for _, ref := range good {
		if err := container.ValidateRef(ref); err != nil {
			t.Errorf("ValidateRef(%q) = %v", ref, err)
		}
	}
}

func TestWriteCommandsPassShellast(t *testing.T) {
	for _, b := range []container.Backend{container.BackendDocker, container.BackendPodman} {
		for _, action := range container.WriteActions {
			cmd, err := container.WriteCommand(b, action, "web-1")
			if err != nil {
				t.Fatalf("%s %s: %v", b, action, err)
			}
			for _, bad := range []string{"$", "`"} {
				if strings.Contains(cmd, bad) {
					t.Fatalf("%q contains %q", cmd, bad)
				}
			}
			if v, blocks, reviews := shellast.Decide(cmd, testPolicy); v != shellast.VerdictAllow {
				t.Fatalf("%q must not be flagged: %v blocks=%v reviews=%v", cmd, v, blocks, reviews)
			}
		}
	}
}

func TestFind(t *testing.T) {
	list := []container.Container{
		{ID: "a1b2c3d4e5f6a7b8", Name: "redis"},
		{ID: "9a8b7c6d5e4f3a2b", Name: "db"},
	}
	if c, ok := container.Find(list, "redis"); !ok || c.Name != "redis" {
		t.Fatalf("by name: %+v %v", c, ok)
	}
	if c, ok := container.Find(list, "9a8b7c6d"); !ok || c.Name != "db" {
		t.Fatalf("by id prefix: %+v %v", c, ok)
	}
	// A 1-3 character prefix is not enough to act on: it matches several
	// containers on a busy host.
	if _, ok := container.Find(list, "9a8"); ok {
		t.Fatal("a 3 character prefix must not match")
	}
	if _, ok := container.Find(list, "nope"); ok {
		t.Fatal("an unknown name must not match")
	}
	if _, ok := container.Find(list, ""); ok {
		t.Fatal("an empty ref must not match")
	}
	// An exact name wins over a prefix match, even when the name looks like
	// another container's id prefix.
	tricky := []container.Container{{ID: "abcd1234", Name: "abcd123"}, {ID: "ffff0000", Name: "abcd1234"}}
	if c, ok := container.Find(tricky, "abcd1234"); !ok || c.Name != "abcd1234" {
		t.Fatalf("exact name must win: %+v %v", c, ok)
	}
}

func TestWritePlan(t *testing.T) {
	found := container.Container{Name: "web", State: "running", Status: "Up 2 hours"}
	lines := container.WritePlan("restart", "docker restart 'web'", true, true, found)
	if len(lines) < 3 || lines[0] != "docker restart 'web'" {
		t.Fatalf("plan = %v", lines)
	}
	joined := strings.Join(lines, "\n")
	if !strings.Contains(joined, "当前状态: running (Up 2 hours)") {
		t.Fatalf("plan misses the state line: %q", joined)
	}
	if !strings.Contains(joined, "人工审批") {
		t.Fatalf("plan must say it needs approval: %q", joined)
	}

	missing := container.WritePlan("start", "docker start 'web'", true, false, container.Container{})
	if !strings.Contains(strings.Join(missing, "\n"), "没有找到") {
		t.Fatalf("plan must say the guard found nothing: %v", missing)
	}

	// The execute path does not run the guard: the plan is the command and
	// its note, with no invented state line.
	exec := container.WritePlan("restart", "docker restart 'web'", false, false, container.Container{})
	joined = strings.Join(exec, "\n")
	if strings.Contains(joined, "当前状态: ") || strings.Contains(joined, "没有找到") {
		t.Fatalf("an unchecked plan must not claim a state: %v", exec)
	}

	rm := container.WritePlan("rm", "docker rm 'web'", true, true, found)
	if !strings.Contains(strings.Join(rm, "\n"), "不带 -f") {
		t.Fatalf("rm plan must mention the missing force flag: %v", rm)
	}
}
