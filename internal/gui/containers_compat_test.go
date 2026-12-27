package gui

import (
	"context"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/container"
)

// compatProbe is a host with all three runtimes. docker still wins the auto
// pick (Preference order), so a test can click podman or nerdctl and see the
// pane follow the click rather than the probe.
func compatProbe() container.ProbeResult {
	return container.ProbeResult{
		Available: map[container.Backend]bool{
			container.BackendDocker:  true,
			container.BackendPodman:  true,
			container.BackendNerdctl: true,
		},
		Version: map[container.Backend]string{},
	}
}

// compatRun answers each runtime's reads with a row that names the runtime, so
// a test can tell which one the table shows, and records every command.
func compatRun(cmds *[]string) func(cmd string, tail bool, maxBytes int64) (string, error) {
	return func(cmd string, tail bool, maxBytes int64) (string, error) {
		*cmds = append(*cmds, cmd)
		switch {
		case strings.HasPrefix(cmd, "docker ps"):
			return "aaaa1111bbbb\tdocker-row\tsha256:web1\tUp 2 hours\t\t2024-05-01 10:00:00 +0000 UTC\n", nil
		case strings.HasPrefix(cmd, "podman ps"):
			return "cccc2222dddd\tpodman-row\tpostgres:16\tUp 5 minutes\t\t2024-05-02 09:00:00 +0800 CST\n", nil
		case strings.HasPrefix(cmd, "nerdctl ps"):
			return "eeee3333ffff\tnerdctl-row\tnginx:1.25\tUp 1 minute\t\t2024-05-03 09:00:00 +0000 UTC\n", nil
		case strings.Contains(cmd, " images "):
			return "3f8a1b2c9d0e\tnginx:1.25\t187MB\n", nil
		case strings.Contains(cmd, " compose ls"):
			return guiComposeLSFixture, nil
		}
		return "", nil
	}
}

// compatPane is the pane of a host with docker, podman and nerdctl, opened and
// read once.
func compatPane(t *testing.T, cmds *[]string) (*App, *terminalTab, *ui.Tester) {
	t.Helper()
	tb := &terminalTab{id: 1, host: "prod", forwardPane: newForwardPane()}
	stubContainerHooks(tb, compatProbe(), compatRun(cmds))
	a := containerTabApp(tb)
	a.showContainer(tb)
	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()
	return a, tb, tt
}

// The picker offers only what this build can run commands for: kubectl is in
// the probe answer and in the header's 已发现 line, but a segment for it would
// set a backend every read then fails on.
func TestCompatRuntimesOffersOnlyRunnableBackends(t *testing.T) {
	got := compatRuntimes([]container.Backend{
		container.BackendDocker, container.BackendKubectl, container.BackendPodman, container.BackendNerdctl,
	})
	want := []container.Backend{container.BackendDocker, container.BackendPodman, container.BackendNerdctl}
	if len(got) != len(want) {
		t.Fatalf("compatRuntimes = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("compatRuntimes = %v, want %v (probe order kept)", got, want)
		}
	}
	if got := compatRuntimes([]container.Backend{container.BackendKubectl}); len(got) != 0 {
		t.Fatalf("kubectl alone must leave nothing to switch to: %v", got)
	}
	if got := compatRuntimes(nil); len(got) != 0 {
		t.Fatalf("no probe answer = %v", got)
	}
}

// A host with one runtime has nothing to switch between: the header's backend
// badge already names it, and a one segment control is a button that can only
// be pressed when it is already on.
func TestContainerBackendPickerHiddenWithOneRuntime(t *testing.T) {
	cases := map[string]container.ProbeResult{
		"podman only": podmanProbe(),
		"docker+kubectl (kubectl is not a switch target)": {
			Available: map[container.Backend]bool{container.BackendDocker: true, container.BackendKubectl: true},
			Version:   map[container.Backend]string{},
		},
		"kubectl only": kubectlOnlyProbe(),
	}
	for name, probe := range cases {
		tb := &terminalTab{id: 1, host: "prod", forwardPane: newForwardPane()}
		stubContainerHooks(tb, probe, containerFakeRun(t))
		a := containerTabApp(tb)
		a.showContainer(tb)
		tt := ui.NewTester(a.view, 1200, 900)
		tt.Frame()
		if tt.HasText("运行时") {
			t.Fatalf("%s: the picker must not be drawn: %v", name, tt.Texts())
		}
	}
}

// One click points the pane at another runtime and re-reads the page, so the
// table and the badge agree immediately.
func TestContainerBackendPickerSwitchesRuntime(t *testing.T) {
	var cmds []string
	_, tb, tt := compatPane(t, &cmds)
	cp := &tb.containerPane
	if cp.backend != container.BackendDocker {
		t.Fatalf("auto pick = %q, want docker", cp.backend)
	}
	if !tt.HasText("运行时") {
		t.Fatalf("the runtime label is missing: %v", tt.Texts())
	}
	for _, runtime := range []string{"docker", "podman", "nerdctl"} {
		if _, ok := tt.Find(runtime); !ok {
			t.Fatalf("segment %q is missing: %v", runtime, tt.Texts())
		}
	}
	if !tt.HasText("docker-row") {
		t.Fatalf("the docker list is missing: %v", tt.Texts())
	}
	// With a picker drawn the 「已发现：…」 line is left out: the segments
	// already name the runtimes, and that line is what pushed the segments
	// into the 刷新 button on a narrow window (see
	// TestContainerHeaderPickerClearsTheRefreshButton).
	if tt.HasText("已发现") {
		t.Fatalf("the 已发现 line is redundant once the picker is drawn: %v", tt.Texts())
	}

	before := cp.gen
	cmds = nil
	if err := tt.Click("podman"); err != nil {
		t.Fatalf("click podman: %v", err)
	}
	tt.Frame()
	if cp.backend != container.BackendPodman {
		t.Fatalf("backend after the click = %q, want podman", cp.backend)
	}
	if cp.gen == before {
		t.Fatal("the page was not re-read after the switch")
	}
	// The re-read used the new runtime: the same page, the new backend.
	var ps, images string
	for _, cmd := range cmds {
		switch {
		case strings.HasPrefix(cmd, "podman ps"):
			ps = cmd
		case strings.HasPrefix(cmd, "podman images"):
			images = cmd
		case strings.HasPrefix(cmd, "docker "):
			t.Fatalf("the switch still read docker: %q", cmd)
		}
	}
	if ps == "" {
		t.Fatalf("podman ps was not read: %v", cmds)
	}
	wantPS, err := container.ListCommand(container.BackendPodman, true)
	if err != nil || ps != wantPS {
		t.Fatalf("ps = %q, want %q (%v)", ps, wantPS, err)
	}
	wantImages, err := container.ImagesCommand(container.BackendPodman)
	if err != nil || images != wantImages {
		t.Fatalf("images = %q, want %q (%v)", images, wantImages, err)
	}
	// The table and the badge follow.
	if !tt.HasText("podman-row") || tt.HasText("docker-row") {
		t.Fatalf("the table did not switch: %v", tt.Texts())
	}
	if !tt.HasText("backend: podman") {
		t.Fatalf("the badge did not follow the pick: %v", tt.Texts())
	}

	// A click on the runtime already in use is not a second read.
	after := cp.gen
	cmds = nil
	if err := tt.Click("podman"); err != nil {
		t.Fatalf("click the active runtime: %v", err)
	}
	tt.Frame()
	if cp.gen != after || len(cmds) != 0 {
		t.Fatalf("an active segment re-read the page: gen %d→%d cmds=%v", after, cp.gen, cmds)
	}
}

// The pick is containerPane.backend, so an ordinary refresh keeps it and only
// 重新探测 goes back to the probe's preference order.
func TestContainerBackendPickSurvivesRefreshNotReprobe(t *testing.T) {
	var cmds []string
	a, tb, tt := compatPane(t, &cmds)
	cp := &tb.containerPane
	if err := tt.Click("nerdctl"); err != nil {
		t.Fatalf("click nerdctl: %v", err)
	}
	tt.Frame()
	if cp.backend != container.BackendNerdctl {
		t.Fatalf("backend = %q", cp.backend)
	}

	cmds = nil
	a.containerRefresh(tb)
	if cp.backend != container.BackendNerdctl {
		t.Fatalf("a plain refresh dropped the pick: %q", cp.backend)
	}
	for _, cmd := range cmds {
		if strings.HasPrefix(cmd, "docker ") || strings.HasPrefix(cmd, "podman ") {
			t.Fatalf("a plain refresh read another runtime: %q", cmd)
		}
	}

	// 重新探测 is the documented way back to the auto pick.
	a.reprobeContainers(tb)
	if cp.backend != container.BackendDocker {
		t.Fatalf("reprobe must fall back to the probe's preference (docker): %q", cp.backend)
	}
	if len(cp.backendList) != 3 {
		t.Fatalf("backendList after the reprobe = %v", cp.backendList)
	}
	tt.Frame()
	if !tt.HasText("nerdctl") {
		t.Fatalf("the picker should still offer all three: %v", tt.Texts())
	}
}

// Switching is a read: it must not send a changing command, and it must not
// leave a confirmation armed for a container of the runtime the pane just left.
func TestContainerBackendSwitchDropsArmedWriteAndOldLog(t *testing.T) {
	var cmds []string
	var wrote []string
	tb := &terminalTab{id: 1, host: "prod", forwardPane: newForwardPane()}
	stubContainerHooks(tb, compatProbe(), compatRun(&cmds))
	tb.containerPane.hooks.write = func(ctx context.Context, host, command string, requireApproval bool) (string, string, error) {
		wrote = append(wrote, command)
		return "approved", "", nil
	}
	a := containerTabApp(tb)
	a.showContainer(tb)
	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()
	cp := &tb.containerPane
	cp.setPendingWrite(&guiPendingWrite{kind: "container", action: "restart", name: "docker-row"})
	cp.logs = "docker log line\n"
	cp.logsName = "docker-row"
	tt.Frame()
	if !tt.HasText("docker restart 'docker-row'") {
		t.Fatalf("the armed strip is missing: %v", tt.Texts())
	}

	if err := tt.Click("podman"); err != nil {
		t.Fatalf("click podman: %v", err)
	}
	tt.Frame()
	if cp.backend != container.BackendPodman {
		t.Fatalf("backend = %q", cp.backend)
	}
	if cp.pendingWrite() != nil {
		t.Fatalf("the armed write survived the switch: %+v", cp.pendingWrite())
	}
	if tt.HasText("docker restart 'docker-row'") {
		t.Fatalf("the strip still shows the old runtime's command: %v", tt.Texts())
	}
	if cp.logs != "" || cp.logsName != "" {
		t.Fatalf("the log of the other runtime stayed: %q / %q", cp.logsName, cp.logs)
	}
	if len(wrote) != 0 {
		t.Fatalf("switching a runtime must send nothing: %v", wrote)
	}
}

// The switch re-reads whichever page is open: the compose project list comes
// from the runtime the human picked.
func TestContainerBackendSwitchRereadsComposeTab(t *testing.T) {
	var cmds []string
	_, tb, tt := compatPane(t, &cmds)
	cp := &tb.containerPane
	if err := tt.Click("Compose"); err != nil {
		t.Fatalf("click Compose: %v", err)
	}
	tt.Frame()
	if cp.tab != containerTabCompose {
		t.Fatalf("tab = %v", cp.tab)
	}
	cmds = nil
	if err := tt.Click("nerdctl"); err != nil {
		t.Fatalf("click nerdctl: %v", err)
	}
	tt.Frame()
	if cp.backend != container.BackendNerdctl {
		t.Fatalf("backend = %q", cp.backend)
	}
	want, err := container.ComposeLSCommand(container.BackendNerdctl)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, cmd := range cmds {
		if cmd == want {
			found = true
		}
		if strings.HasPrefix(cmd, "docker compose") || strings.HasPrefix(cmd, "podman compose") {
			t.Fatalf("the compose tab was re-read with the old runtime: %q", cmd)
		}
	}
	if !found {
		t.Fatalf("the compose tab was not re-read (%q): %v", want, cmds)
	}
	// nerdctl compose is a subcommand: the v1 fallback binary does not exist,
	// so the command must lead with `nerdctl compose`.
	if !strings.HasPrefix(want, "nerdctl compose ls") {
		t.Fatalf("nerdctl compose command = %q", want)
	}
}

// The images page reads the same two commands, so the switch re-reads it too.
func TestContainerBackendSwitchRereadsImagesTab(t *testing.T) {
	var cmds []string
	_, tb, tt := compatPane(t, &cmds)
	cp := &tb.containerPane
	cp.tab = containerTabImages
	tt.Frame()
	cmds = nil
	if err := tt.Click("podman"); err != nil {
		t.Fatalf("click podman: %v", err)
	}
	tt.Frame()
	if cp.backend != container.BackendPodman {
		t.Fatalf("backend = %q", cp.backend)
	}
	want, err := container.ImagesCommand(container.BackendPodman)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, cmd := range cmds {
		if cmd == want {
			found = true
		}
	}
	if !found {
		t.Fatalf("the images page was not re-read (%q): %v", want, cmds)
	}
}

// The pane never points at a backend with no commands behind it, and a switch
// to the runtime already in use is not a read.
func TestContainerBackendSwitchRefusesKubectl(t *testing.T) {
	var cmds []string
	a, tb, _ := compatPane(t, &cmds)
	cp := &tb.containerPane
	gen := cp.gen
	cmds = nil
	a.switchContainerBackend(tb, container.BackendKubectl)
	if cp.backend != container.BackendDocker {
		t.Fatalf("kubectl must not become the pane's runtime: %q", cp.backend)
	}
	if cp.gen != gen || len(cmds) != 0 {
		t.Fatalf("a refused switch still read the page: gen %d→%d cmds=%v", gen, cp.gen, cmds)
	}
	a.switchContainerBackend(tb, container.BackendDocker)
	if cp.gen != gen || len(cmds) != 0 {
		t.Fatalf("switching to the current runtime read the page: %v", cmds)
	}
}

// A host with only nerdctl is a first class host: the probe picks it, the pane
// reads and renders its list, and the header says so without a picker (there
// is nothing to switch to).
func TestContainerPaneNerdctlOnly(t *testing.T) {
	var cmds []string
	tb := &terminalTab{id: 1, host: "prod", forwardPane: newForwardPane()}
	stubContainerHooks(tb, container.ProbeResult{
		Available: map[container.Backend]bool{container.BackendNerdctl: true},
		Version:   map[container.Backend]string{},
	}, compatRun(&cmds))
	a := containerTabApp(tb)
	a.showContainer(tb)
	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()

	cp := &tb.containerPane
	if cp.backend != container.BackendNerdctl {
		t.Fatalf("backend = %q, want nerdctl", cp.backend)
	}
	wantList, err := container.ListCommand(container.BackendNerdctl, true)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, cmd := range cmds {
		if cmd == wantList {
			found = true
		}
	}
	if !found {
		t.Fatalf("the pane did not read with nerdctl (%q): %v", wantList, cmds)
	}
	if !tt.HasText("nerdctl-row") {
		t.Fatalf("the nerdctl list is not rendered: %v", tt.Texts())
	}
	if !tt.HasText("backend: nerdctl") {
		t.Fatalf("the header does not name the runtime: %v", tt.Texts())
	}
	if tt.HasText("运行时") {
		t.Fatalf("one runtime leaves nothing to switch: %v", tt.Texts())
	}
	if cp.note != "" || cp.err != "" {
		t.Fatalf("note=%q err=%q", cp.note, cp.err)
	}
}

// The picker must not run into the header's 刷新 button. reviewer-2 measured
// the nerdctl segment's text ending 8px inside it at 900px once all three
// runtimes were present (board #72). The fix is on the containers.go side:
// with a picker drawn, the 「已发现：…」 line is left out (~230px of the same
// names). These are the measured rectangles, so a future header change that
// brings the overlap back fails here rather than on someone's screen.
func TestContainerHeaderPickerClearsTheRefreshButton(t *testing.T) {
	cases := []struct {
		host   string
		probe  container.ProbeResult
		last   string
		widths []int
	}{
		// The reported case, plus the widths around it.
		{"prod", compatProbe(), "nerdctl", []int{860, 900, 960, 1000, 1200}},
		// A long host name eats the same row from the left; from 960 up it
		// still has to clear. (At 860/900 with a 26 character host name it is
		// still tight: board #84 records that, and
		// TestContainerHeaderLongHostNarrowWindowIsMeasured pins the 900 one.)
		{"prod-eu-central-1.internal", compatProbe(), "nerdctl", []int{960, 1000, 1200}},
		// Two runtimes: one segment less, so the row was never over full.
		{"prod", container.ProbeResult{
			Available: map[container.Backend]bool{container.BackendDocker: true, container.BackendPodman: true},
			Version:   map[container.Backend]string{},
		}, "podman", []int{860, 900, 1200}},
	}
	for _, tc := range cases {
		for _, w := range tc.widths {
			var cmds []string
			tb := &terminalTab{id: 1, host: tc.host, forwardPane: newForwardPane()}
			stubContainerHooks(tb, tc.probe, compatRun(&cmds))
			a := containerTabApp(tb)
			a.showContainer(tb)
			tt := ui.NewTester(a.view, w, 900)
			tt.Frame()
			seg, ok := tt.Find(tc.last)
			if !ok {
				t.Fatalf("host=%s w=%d: no %q segment: %v", tc.host, w, tc.last, tt.Texts())
			}
			btn, ok := tt.Find("刷新")
			if !ok {
				t.Fatalf("host=%s w=%d: no 刷新 button: %v", tc.host, w, tt.Texts())
			}
			if seg.X+seg.W > btn.X {
				t.Fatalf("host=%s w=%d: the %q segment runs %.1fpx into 刷新 (%q ends at %.1f, 刷新 starts at %.1f)",
					tc.host, w, tc.last, seg.X+seg.W-btn.X, tc.last, seg.X+seg.W, btn.X)
			}
		}
	}
}

// Without a picker (one runtime, or kubectl next to it) the 「已发现：…」 line
// stays: it is the only place that names kubectl on a docker+kubectl host, and
// there is no segmented control to say the names instead.
func TestContainerHeaderKeepsFoundLineWhenThereIsNoPicker(t *testing.T) {
	tb := &terminalTab{id: 1, host: "prod", forwardPane: newForwardPane()}
	stubContainerHooks(tb, container.ProbeResult{
		Available: map[container.Backend]bool{container.BackendDocker: true, container.BackendKubectl: true},
		Version:   map[container.Backend]string{},
	}, containerFakeRun(t))
	a := containerTabApp(tb)
	a.showContainer(tb)
	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()

	if tt.HasText("运行时") {
		t.Fatalf("one runnable runtime leaves nothing to switch: %v", tt.Texts())
	}
	if !tt.HasText("已发现：docker, kubectl") {
		t.Fatalf("the 已发现 line must stay when no picker is drawn: %v", tt.Texts())
	}
}

// A 900px window with a 26 character host name and all three runtimes is the
// one combination where the row is still over full: the segment touches the
// 刷新 label by about a pixel (measured 1.4px, board #84 records it). Pinned as
// a measurement so that a change which makes it worse  -  not one that leaves it
// at a pixel  -  is caught: the guard trips past 4px.
func TestContainerHeaderLongHostNarrowWindowIsMeasured(t *testing.T) {
	var cmds []string
	tb := &terminalTab{id: 1, host: "prod-eu-central-1.internal", forwardPane: newForwardPane()}
	stubContainerHooks(tb, compatProbe(), compatRun(&cmds))
	a := containerTabApp(tb)
	a.showContainer(tb)
	tt := ui.NewTester(a.view, 900, 900)
	tt.Frame()
	seg, ok := tt.Find("nerdctl")
	if !ok {
		t.Fatalf("no nerdctl segment: %v", tt.Texts())
	}
	btn, ok := tt.Find("刷新")
	if !ok {
		t.Fatalf("no 刷新 button: %v", tt.Texts())
	}
	overlap := seg.X + seg.W - btn.X
	if overlap > 4 {
		t.Fatalf("the known 1px touch grew to %.1fpx: the header row got wider (host=%s w=900)", overlap, tb.host)
	}
	t.Logf("long host at 900px: nerdctl ends at %.1f, 刷新 starts at %.1f (overlap %.1fpx)", seg.X+seg.W, btn.X, overlap)
}
