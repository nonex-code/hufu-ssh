package container_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/nonex-code/hufu-ssh/internal/container"
	"github.com/nonex-code/hufu-ssh/internal/shellast"
)

// testPolicy is a non-empty policy so shellast.Decide actually parses the
// command and runs the dynamic check. Decide with a nil (or empty) policy
// returns VerdictAllow before looking at the command at all, which would make
// this whole check vacuous.
var testPolicy = &shellast.Policy{
	Block:  []shellast.Rule{{Cmd: "reboot"}, {Cmd: "mkfs"}},
	Review: []shellast.Rule{{Cmd: "rm"}, {Cmd: "dd"}},
}

func mustCmd(t *testing.T, fn func() (string, error)) string {
	t.Helper()
	cmd, err := fn()
	if err != nil {
		t.Fatalf("command: %v", err)
	}
	if cmd == "" {
		t.Fatal("empty command")
	}
	return cmd
}

func TestListCommand(t *testing.T) {
	all := mustCmd(t, func() (string, error) { return container.ListCommand(container.BackendDocker, true) })
	if !strings.HasPrefix(all, "docker ps -a ") {
		t.Fatalf("docker ps -a = %q", all)
	}
	for _, want := range []string{"--format", "{{.ID}}", "{{.Names}}", "{{.Image}}", "{{.Status}}", "{{.Ports}}", "{{.CreatedAt}}"} {
		if !strings.Contains(all, want) {
			t.Fatalf("list command %q misses %q", all, want)
		}
	}
	// D-1: docker 18.09 has no {{.State}} on the ps formatter and fails the
	// whole command with a template error, so the template must not ask for
	// it. The state is derived from Status by ParseList.
	if strings.Contains(all, "{{.State}}") {
		t.Fatalf("the list template must not ask for {{.State}} (#17 D-1): %q", all)
	}
	// The template is one tab separated field list: 6 placeholders, 5 \t.
	if got := strings.Count(all, `\t`); got != 5 {
		t.Fatalf("template has %d separators, want 5: %q", got, all)
	}
	only := mustCmd(t, func() (string, error) { return container.ListCommand(container.BackendDocker, false) })
	if strings.Contains(only, " -a ") || !strings.HasPrefix(only, "docker ps ") {
		t.Fatalf("docker ps = %q", only)
	}
	podman := mustCmd(t, func() (string, error) { return container.ListCommand(container.BackendPodman, true) })
	if !strings.HasPrefix(podman, "podman ps -a ") {
		t.Fatalf("podman ps = %q", podman)
	}
	if _, err := container.ListCommand(container.BackendKubectl, true); err == nil {
		t.Fatal("kubectl must be refused in M1")
	}
	// nerdctl is a runtime like docker and podman: same ps, same template.
	nerdctl := mustCmd(t, func() (string, error) { return container.ListCommand(container.BackendNerdctl, true) })
	if nerdctl != "nerdctl"+strings.TrimPrefix(all, "docker") {
		t.Fatalf("nerdctl ps = %q, want the docker line with nerdctl as the exe (%q)", nerdctl, all)
	}
	if _, err := container.ListCommand(container.Backend("cri-o"), true); err == nil {
		t.Fatal("an unknown backend must be refused")
	}
}

func TestImagesCommand(t *testing.T) {
	docker := mustCmd(t, func() (string, error) { return container.ImagesCommand(container.BackendDocker) })
	if docker != `docker images --no-trunc --format '{{.ID}}\t{{.Repository}}:{{.Tag}}\t{{.Size}}'` {
		t.Fatalf("docker images = %q", docker)
	}
	// D-10: --no-trunc keeps the full id, matching the container list.
	if !strings.Contains(docker, " --no-trunc ") {
		t.Fatalf("images must not truncate ids (#17 D-10): %q", docker)
	}
	podman := mustCmd(t, func() (string, error) { return container.ImagesCommand(container.BackendPodman) })
	if !strings.HasPrefix(podman, "podman images ") {
		t.Fatalf("podman images = %q", podman)
	}
	nerdctl := mustCmd(t, func() (string, error) { return container.ImagesCommand(container.BackendNerdctl) })
	if !strings.HasPrefix(nerdctl, "nerdctl images --no-trunc ") {
		t.Fatalf("nerdctl images = %q", nerdctl)
	}
	if _, err := container.ImagesCommand(container.BackendKubectl); err == nil {
		t.Fatal("kubectl must be refused in M1")
	}
}

func TestLogsCommand(t *testing.T) {
	cmd := mustCmd(t, func() (string, error) { return container.LogsCommand(container.BackendDocker, "web-app", 0) })
	if cmd != `docker logs --tail 200 -- 'web-app'` {
		t.Fatalf("logs = %q", cmd)
	}
	cmd = mustCmd(t, func() (string, error) { return container.LogsCommand(container.BackendPodman, "db", 99999) })
	if cmd != `podman logs --tail 5000 -- 'db'` {
		t.Fatalf("logs clamp = %q", cmd)
	}
	cmd = mustCmd(t, func() (string, error) { return container.LogsCommand(container.BackendDocker, "db", -5) })
	if cmd != `docker logs --tail 200 -- 'db'` {
		t.Fatalf("logs default = %q", cmd)
	}
	cmd = mustCmd(t, func() (string, error) { return container.LogsCommand(container.BackendNerdctl, "db", 10) })
	if cmd != `nerdctl logs --tail 10 -- 'db'` {
		t.Fatalf("nerdctl logs = %q", cmd)
	}
	if _, err := container.LogsCommand(container.BackendDocker, "   ", 100); err == nil {
		t.Fatal("an empty reference must be refused")
	}
	if _, err := container.LogsCommand(container.BackendKubectl, "pod", 100); err == nil {
		t.Fatal("kubectl must be refused in M1")
	}
}

// A3: a quote in the reference must not escape its quotes.
func TestLogsCommandRejectsInjection(t *testing.T) {
	ref := "x'; rm -rf / #"
	out := mustCmd(t, func() (string, error) { return container.LogsCommand(container.BackendDocker, ref, 200) })
	if !strings.Contains(out, `'\''`) {
		t.Fatalf("the quote was not escaped: %q", out)
	}
	// The escaped form: 'x'\''; rm -rf / #' — one quoted string, nothing runs.
	want := `docker logs --tail 200 -- 'x'\''; rm -rf / #'`
	if out != want {
		t.Fatalf("logs = %q, want %q", out, want)
	}
	// The same policy that reviews rm must still allow this line: the rm is
	// inside an argument, not a command.
	if v, blocks, reviews := shellast.Decide(out, testPolicy); v != shellast.VerdictAllow {
		t.Fatalf("injected logs line was flagged: %v blocks=%v reviews=%v line=%q", v, blocks, reviews, out)
	}
	// A dollar sign and a backtick stay literal inside the quotes too.
	for _, evil := range []string{"$(rm -rf /)", "`reboot`", "a; reboot"} {
		cmd := mustCmd(t, func() (string, error) { return container.LogsCommand(container.BackendDocker, evil, 10) })
		if v, blocks, reviews := shellast.Decide(cmd, testPolicy); v != shellast.VerdictAllow {
			t.Fatalf("%q escaped the quotes: %v blocks=%v reviews=%v line=%q", evil, v, blocks, reviews, cmd)
		}
	}
}

func TestQuote(t *testing.T) {
	cases := map[string]string{
		"web-app":        `'web-app'`,
		"a b":            `'a b'`,
		"x'; rm -rf / #": `'x'\''; rm -rf / #'`,
		"'":              `''\'''`,
		"":               `''`,
		"a;b|c&d$(id)":   `'a;b|c&d$(id)'`,
		"a`b":            "'a`b'",
	}
	for in, want := range cases {
		if got := container.Quote(in); got != want {
			t.Errorf("Quote(%q) = %q, want %q", in, got, want)
		}
	}
}

// A2: neither the list template nor the probe may be flagged by shellast,
// or every `docker ps` (and every probe) would pop an approval dialog.
func TestCommandsPassShellast(t *testing.T) {
	listDocker := mustCmd(t, func() (string, error) { return container.ListCommand(container.BackendDocker, true) })
	listPodman := mustCmd(t, func() (string, error) { return container.ListCommand(container.BackendPodman, false) })
	images := mustCmd(t, func() (string, error) { return container.ImagesCommand(container.BackendDocker) })
	logs := mustCmd(t, func() (string, error) { return container.LogsCommand(container.BackendDocker, "web-app", 200) })
	cases := map[string]string{
		"list":   listDocker,
		"podman": listPodman,
		"images": images,
		"logs":   logs,
		"probe":  container.ProbeCommand(),
	}
	for name, cmd := range cases {
		if v, blocks, reviews := shellast.Decide(cmd, testPolicy); v != shellast.VerdictAllow {
			t.Fatalf("%s must not be flagged: %v blocks=%v reviews=%v cmd=%q", name, v, blocks, reviews, cmd)
		}
	}
	// A quoted semicolon inside an argument is not a second command.
	if v, _, _ := shellast.Decide("docker logs --tail 200 'x;rm -rf /'", testPolicy); v != shellast.VerdictAllow {
		t.Fatalf("quoted semicolon flagged: %v", v)
	}
}

// The check above only means something if this policy does flag a dynamic
// command. If a future shellast stops flagging variables, this test fails and
// tells the reviewer the A2 evidence is no longer valid.
func TestShellastPolicyFlagsDynamic(t *testing.T) {
	loop := "for b in docker podman; do command -v \"$b\" >/dev/null && echo have:$b; done"
	if v, _, _ := shellast.Decide(loop, testPolicy); v != shellast.VerdictReview {
		t.Fatalf("a loop with a shell variable must be Review under the test policy, got %v", v)
	}
	if v, _, _ := shellast.Decide("reboot", testPolicy); v != shellast.VerdictBlock {
		t.Fatalf("reboot must be Block, got %v", v)
	}
	if v, _, _ := shellast.Decide("rm -rf /tmp/x", testPolicy); v != shellast.VerdictReview {
		t.Fatalf("rm must be Review, got %v", v)
	}
}

func TestProbeCommandHasNoShellVariables(t *testing.T) {
	cmd := container.ProbeCommand()
	for _, bad := range []string{"$", "`", "$("} {
		if strings.Contains(cmd, bad) {
			t.Fatalf("probe command contains %q, so it would be flagged dynamic: %q", bad, cmd)
		}
	}
	for _, want := range []string{"command -v docker", "have:docker", "command -v podman", "have:podman", "command -v nerdctl", "have:nerdctl", "command -v kubectl", "have:kubectl"} {
		if !strings.Contains(cmd, want) {
			t.Fatalf("probe command misses %q: %q", want, cmd)
		}
	}
	// One line per backend, so a runtime added to Backends cannot silently go
	// unprobed (and then never be offered).
	for _, b := range container.Backends {
		if !strings.Contains(cmd, "command -v "+string(b)) || !strings.Contains(cmd, "have:"+string(b)) {
			t.Fatalf("backend %q is in Backends but not probed: %q", b, cmd)
		}
	}
	if !strings.HasSuffix(cmd, "; true") {
		t.Fatalf("probe command must end with true so a host with no backend exits 0: %q", cmd)
	}
}

func TestParseBackend(t *testing.T) {
	for in, want := range map[string]container.Backend{
		"docker":    container.BackendDocker,
		" DOCKER ":  container.BackendDocker,
		"podman":    container.BackendPodman,
		"nerdctl":   container.BackendNerdctl,
		" NERDCTL ": container.BackendNerdctl,
		"kubectl":   container.BackendKubectl,
	} {
		got, err := container.ParseBackend(in)
		if err != nil || got != want {
			t.Errorf("ParseBackend(%q) = %q, %v", in, got, err)
		}
	}
	for _, bad := range []string{"", "auto", "cri-o", "nerdctl "} {
		if bad == "nerdctl " {
			continue // trimmed on purpose: checked above
		}
		if _, err := container.ParseBackend(bad); err == nil {
			t.Errorf("ParseBackend(%q) must fail", bad)
		}
	}
}

// The probe turning an exec failure into "nothing found" is a contract: an
// unreachable host must not look like a host without docker, so the caller
// keeps the exec error for itself and Probe only reports availability.
func TestProbeSwallowsExecError(t *testing.T) {
	calls := 0
	res := container.Probe(context.Background(), func(ctx context.Context, command string) (string, error) {
		calls++
		if command != container.ProbeCommand() {
			t.Errorf("probe ran %q", command)
		}
		return "", errors.New("connection refused")
	})
	if calls != 1 {
		t.Fatalf("probe ran %d times, want exactly 1 (no retry)", calls)
	}
	if res.Any() || len(res.List()) != 0 {
		t.Fatalf("failed probe must report nothing available: %+v", res)
	}
	if _, ok := res.Pick(); ok {
		t.Fatal("Pick must not pick anything from a failed probe")
	}
}

// Runnable is the one answer to "may this phase build commands for b", and it
// must agree with every builder: a runtime listed as runnable but refused by
// ListCommand would be a picker segment that empties the pane.
func TestRunnableAgreesWithEveryBuilder(t *testing.T) {
	for _, b := range append(append([]container.Backend{}, container.Backends...), container.Backend("cri-o")) {
		runnable := container.Runnable(b)
		for name, build := range map[string]func() (string, error){
			"list":   func() (string, error) { return container.ListCommand(b, true) },
			"images": func() (string, error) { return container.ImagesCommand(b) },
			"logs":   func() (string, error) { return container.LogsCommand(b, "web", 10) },
			"write":  func() (string, error) { return container.WriteCommand(b, "restart", "web") },
			"compose": func() (string, error) {
				return container.ComposeLSCommand(b)
			},
			"parse": func() (string, error) {
				_, err := container.ParseList(b, "id\tname\timage\tUp 1 minute\t\t2024-05-01 10:00:00 +0000 UTC\n")
				return "parse", err
			},
		} {
			cmd, err := build()
			if runnable && err != nil {
				t.Errorf("%q is Runnable but %s refuses it: %v", b, name, err)
			}
			if !runnable && err == nil {
				t.Errorf("%q is not Runnable but %s answered %q", b, name, cmd)
			}
		}
	}
	for _, b := range []container.Backend{container.BackendDocker, container.BackendPodman, container.BackendNerdctl} {
		if !container.Runnable(b) {
			t.Fatalf("%q must be runnable", b)
		}
	}
	if container.Runnable(container.BackendKubectl) {
		t.Fatal("kubectl is not a runtime: the k8s path builds its own commands")
	}
}

// Every runnable backend gets its own exe in front of the same arguments, so
// a command can never be built for one runtime and sent as another.
func TestEveryRuntimePrefixesItsOwnExe(t *testing.T) {
	for _, b := range []container.Backend{container.BackendDocker, container.BackendPodman, container.BackendNerdctl} {
		write, err := container.WriteCommand(b, "restart", "web")
		if err != nil {
			t.Fatalf("%s restart: %v", b, err)
		}
		if want := string(b) + " restart 'web'"; write != want {
			t.Fatalf("%s restart = %q, want %q", b, write, want)
		}
		ls, err := container.ComposeLSCommand(b)
		if err != nil {
			t.Fatalf("%s compose ls: %v", b, err)
		}
		if want := string(b) + " compose ls 2>/dev/null || " + string(b) + "-compose ls"; ls != want {
			t.Fatalf("%s compose ls = %q, want %q", b, ls, want)
		}
	}
}

// Backends is what is probed, Preference is what is picked, and kubectl is in
// the first but never in the second (it needs a kubeconfig; the cluster has
// its own subcommand).
func TestBackendsAndPreferenceAgree(t *testing.T) {
	inBackends := map[container.Backend]bool{}
	for _, b := range container.Backends {
		if inBackends[b] {
			t.Fatalf("%q is listed twice in Backends", b)
		}
		inBackends[b] = true
	}
	if !inBackends[container.BackendKubectl] {
		t.Fatal("kubectl must be probed: the pane distinguishes a kubectl-only host")
	}
	for _, b := range container.Preference {
		if !inBackends[b] {
			t.Fatalf("Preference lists %q, which Backends never probes", b)
		}
	}
	for _, b := range container.Preference {
		if b == container.BackendKubectl {
			t.Fatal("kubectl must never be picked automatically")
		}
		if !container.Runnable(b) {
			t.Fatalf("Preference lists %q, which has no command behind it", b)
		}
	}
	// docker stays first and podman second: the hosts that already work keep
	// working, and nerdctl (a containerd CLI) only wins when neither is there.
	if len(container.Preference) < 3 ||
		container.Preference[0] != container.BackendDocker ||
		container.Preference[1] != container.BackendPodman ||
		container.Preference[2] != container.BackendNerdctl {
		t.Fatalf("Preference = %v", container.Preference)
	}
}
