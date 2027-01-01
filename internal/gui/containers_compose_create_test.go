package gui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/container"
)

// composeCreateFixture is the file the form is filled with: quotes, a $VAR and
// a backtick, i.e. the bytes that must travel as base64 and never as text.
const composeCreateFixture = "services:\n" +
	"  web:\n" +
	"    image: nginx:1.25\n" +
	"    environment:\n" +
	"      GREETING: \"$HOME and `id` and it's fine\"\n"

// The armed confirmation is the write the page will send: writing the file and
// starting the project in one line, both steps guarded by the human's 确认.
func TestComposeCreatePendingCommand(t *testing.T) {
	d := composeCreateDraft{project: "web", dir: "/srv/web", content: composeCreateFixture, start: true}
	p, err := composeCreatePending(container.BackendDocker, d)
	if err != nil {
		t.Fatal(err)
	}
	// kind compose is what makes runPendingWrite refresh the project list
	// once the write is done.
	if p.kind != "compose" || p.name != "web" || p.dir != "/srv/web" {
		t.Fatalf("pending = %+v", p)
	}
	cmd, err := guiPendingCommand(container.BackendDocker, p)
	if err != nil {
		t.Fatal(err)
	}
	write, err := container.ComposeFileWriteCommand("/srv/web", composeCreateFixture)
	if err != nil {
		t.Fatal(err)
	}
	up, err := container.ComposeUpFileCommand(container.BackendDocker, "web", "/srv/web")
	if err != nil {
		t.Fatal(err)
	}
	// The up part is grouped, so a failed write keeps its own exit code and
	// never falls through to the v1 up (`A && B || C` is `(A && B) || C`).
	if want := write + " && ( " + up + " )"; cmd != want {
		t.Fatalf("armed command =\n%s\nwant\n%s", cmd, want)
	}
	if strings.Contains(cmd, "nginx:1.25") || strings.Contains(cmd, "$HOME") {
		t.Fatalf("the content must not reach the shell as text: %s", cmd)
	}
	if !strings.Contains(cmd, "base64 -d > '/srv/web/docker-compose.yml'") {
		t.Fatalf("the file is not written to the project directory: %s", cmd)
	}

	// 只保存不启动 writes the file and starts nothing.
	d.start = false
	p, err = composeCreatePending(container.BackendDocker, d)
	if err != nil {
		t.Fatal(err)
	}
	saved, err := guiPendingCommand(container.BackendDocker, p)
	if err != nil {
		t.Fatal(err)
	}
	if saved != write {
		t.Fatalf("save only =\n%s\nwant\n%s", saved, write)
	}
	if strings.Contains(saved, "up -d") {
		t.Fatalf("只保存不启动 must not start anything: %s", saved)
	}
}

// The draft is the snapshot the strip was armed from: editing the form
// afterwards must not change the command that was confirmed.
func TestComposeCreatePendingSnapshotsTheForm(t *testing.T) {
	st := &composeCreateState{project: "web", dir: "/srv/web", content: "services: {}\n"}
	p, err := composeCreatePending(container.BackendDocker, composeCreateDraftOf(st))
	if err != nil {
		t.Fatal(err)
	}
	st.content = "changed after the click\n"
	st.dir = "/somewhere/else"
	cmd, err := guiPendingCommand(container.BackendDocker, p)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(cmd, "/somewhere/else") {
		t.Fatalf("the armed command followed the edited directory: %s", cmd)
	}
	if !strings.Contains(cmd, "> '/srv/web/docker-compose.yml'") {
		t.Fatalf("the armed command followed the edited form: %s", cmd)
	}
}

// A draft the command builder refuses arms nothing: the reason is shown
// instead, so a half-filled form never leaves a stuck confirmation.
func TestComposeCreatePendingRefusesBadDraft(t *testing.T) {
	cases := []composeCreateDraft{
		{project: "", dir: "/srv/web", content: "services: {}\n", start: true},
		{project: "Web", dir: "/srv/web", content: "services: {}\n", start: true},
		{project: "web", dir: "", content: "services: {}\n", start: true},
		{project: "web", dir: "/srv/web", content: "", start: true},
		{project: "web", dir: "/srv/web", content: strings.Repeat("a", container.ComposeMaxContent+1), start: true},
	}
	for i, d := range cases {
		p, err := composeCreatePending(container.BackendDocker, d)
		if err == nil {
			t.Errorf("case %d (%+v) must be refused", i, d)
		}
		if p != nil {
			t.Errorf("case %d armed a confirmation although it cannot build", i)
		}
	}
}

// The plan in words names the file, shows one cut-down line of it with the
// counts, and says which up command follows — the manifest itself is never
// laid out in the pane.
func TestComposeCreatePlanLines(t *testing.T) {
	long := strings.Repeat("x", ctComposePreviewCols+20) + "\nservices: {}\n"
	d := composeCreateDraft{project: "web", dir: "/srv/web/", content: long, start: true}
	lines := composeCreatePlanLines(container.BackendDocker, d)
	if len(lines) != 2 {
		t.Fatalf("plan = %q", lines)
	}
	if !strings.HasPrefix(lines[0], "写入 /srv/web/docker-compose.yml：") {
		t.Fatalf("the plan must name the target file: %q", lines[0])
	}
	if !strings.Contains(lines[0], "…") {
		t.Fatalf("a long line must be cut: %q", lines[0])
	}
	if !strings.Contains(lines[0], fmt.Sprintf("共 2 行 / %d 字节", len(long))) {
		t.Fatalf("the plan must carry the line and byte counts: %q", lines[0])
	}
	if strings.Contains(lines[0], long) {
		t.Fatal("the whole file was laid out in the plan")
	}

	// Blank lines at either end: both counts must describe the same file, the
	// one that is written. "wc -l" counts a trailing newline as the end of the
	// last line, not as one more empty line.
	padded := "\n\nservices: {}\n\n"
	got := composeContentPreview(padded)
	if want := fmt.Sprintf("services: {}（共 4 行 / %d 字节）", len(padded)); got != want {
		t.Fatalf("preview with blank lines = %q, want %q", got, want)
	}
	if got := composeContentPreview("services: {}\n"); !strings.Contains(got, "共 1 行") {
		t.Fatalf("a one line file = %q", got)
	}
	if got := composeContentPreview("services: {}"); !strings.Contains(got, "共 1 行") {
		t.Fatalf("a one line file without a trailing newline = %q", got)
	}
	if got := composeContentPreview(" \n\t\n"); got != tr("（还没有内容）") {
		t.Fatalf("a blank file = %q", got)
	}
	if !strings.HasPrefix(lines[1], "启动：docker compose -p 'web'") {
		t.Fatalf("the plan must show the up command: %q", lines[1])
	}
	if !strings.Contains(lines[1], "up -d") {
		t.Fatalf("the up command is not the one that runs: %q", lines[1])
	}

	// 只保存不启动 says so and names no up.
	d.start = false
	lines = composeCreatePlanLines(container.BackendDocker, d)
	if len(lines) != 2 || !strings.HasPrefix(lines[1], "只保存") {
		t.Fatalf("save only plan = %q", lines)
	}
	for _, line := range lines {
		if strings.Contains(line, "up -d") {
			t.Fatalf("save only must not name an up command: %q", line)
		}
	}

	// A draft that cannot be built has no plan to show.
	if got := composeCreatePlanLines(container.BackendDocker, composeCreateDraft{project: "web", dir: ""}); len(got) != 0 {
		t.Fatalf("a draft without a directory must not produce a plan: %q", got)
	}
}

// The whole path a human walks: open the form, fill it, 写入 arms the strip
// (nothing runs), 确认 sends the one command with RequireApproval, and the
// project list is read again afterwards.
func TestComposeCreateFormArmsAndWrites(t *testing.T) {
	a, tb := containersPage(t, containerTabCompose, "")
	var wrote []string
	var approvals []bool
	var runs []string
	tb.containerPane.hooks.write = func(ctx context.Context, host, command string, requireApproval bool) (string, string, error) {
		wrote = append(wrote, command)
		approvals = append(approvals, requireApproval)
		return "approved", "", nil
	}
	inner := tb.containerPane.hooks.run
	tb.containerPane.hooks.run = func(ctx context.Context, host, command string, tail bool, maxBytes int64) (string, error) {
		runs = append(runs, command)
		return inner(ctx, host, command, tail, maxBytes)
	}
	ex := tb.containerPane.extraState()
	ex.composeDir = "/srv/web"

	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()
	if err := tt.Click("新建项目"); err != nil {
		t.Fatalf("open the form: %v", err)
	}
	tt.Frame()
	st := tb.containerPane.composeCreateState()
	if !st.open {
		t.Fatal("the form did not open")
	}
	// The directory the 按目录操作 card already names is offered as the target.
	if st.dir != "/srv/web" {
		t.Fatalf("the form did not offer the card's directory: %q", st.dir)
	}

	st.project = "web"
	st.content = composeCreateFixture
	tt.Frame()
	for _, want := range []string{
		"写入 /srv/web/docker-compose.yml",
		"启动：docker compose -p 'web'",
	} {
		if !tt.HasText(want) {
			t.Fatalf("the plan misses %q: %v", want, tt.Texts())
		}
	}

	if err := tt.Click("写入"); err != nil {
		t.Fatalf("click 写入: %v", err)
	}
	tt.Frame()
	if len(wrote) != 0 {
		t.Fatalf("nothing may reach the host before 确认: %q", wrote)
	}
	p := tb.containerPane.pendingWrite()
	if p == nil {
		t.Fatalf("写入 must arm the confirmation strip: %v", tt.Texts())
	}
	if p.kind != "compose" {
		t.Fatalf("pending kind = %q, so the project list would not refresh", p.kind)
	}
	if !tt.HasText("确认执行：printf %s") {
		t.Fatalf("the strip does not show the command: %v", tt.Texts())
	}

	if err := tt.Click("确认"); err != nil {
		t.Fatalf("click 确认: %v", err)
	}
	tt.Frame()
	want, err := container.ComposeCreateCommand(container.BackendDocker, "web", "/srv/web", composeCreateFixture, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(wrote) != 1 || wrote[0] != want {
		t.Fatalf("wrote = %q, want one command\n%s", wrote, want)
	}
	if !approvals[0] {
		t.Fatal("the write must carry RequireApproval")
	}
	if tb.containerPane.pendingWrite() != nil {
		t.Fatal("the strip stays armed after the write")
	}
	if !hasRun(runs, "docker compose ls") {
		t.Fatalf("the project list was not read again after the write: %q", runs)
	}
}

// 只保存不启动 is a mode of the same form, and the strip it arms holds no up.
func TestComposeCreateFormSavesWithoutStarting(t *testing.T) {
	a, tb := containersPage(t, containerTabCompose, "")
	var wrote []string
	tb.containerPane.hooks.write = func(ctx context.Context, host, command string, requireApproval bool) (string, string, error) {
		wrote = append(wrote, command)
		return "approved", "", nil
	}
	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()
	if err := tt.Click("新建项目"); err != nil {
		t.Fatalf("open the form: %v", err)
	}
	tt.Frame()
	st := tb.containerPane.composeCreateState()
	st.project = "web"
	st.dir = "/srv/web"
	st.content = composeCreateFixture
	tt.Frame()
	if err := tt.Click("只保存不启动"); err != nil {
		t.Fatalf("click the mode: %v", err)
	}
	tt.Frame()
	if !st.saveOnly {
		t.Fatal("the mode did not stick")
	}
	if err := tt.Click("写入"); err != nil {
		t.Fatalf("click 写入: %v", err)
	}
	tt.Frame()
	p := tb.containerPane.pendingWrite()
	if p == nil {
		t.Fatalf("写入 must arm the strip: %v", tt.Texts())
	}
	cmd, err := guiPendingCommand(container.BackendDocker, p)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(cmd, "up -d") {
		t.Fatalf("只保存不启动 armed an up: %s", cmd)
	}
	if err := tt.Click("确认"); err != nil {
		t.Fatalf("click 确认: %v", err)
	}
	tt.Frame()
	if len(wrote) != 1 || strings.Contains(wrote[0], "up -d") {
		t.Fatalf("wrote = %q", wrote)
	}
}

// An empty form refuses to arm and says why, in the form itself: the reason is
// where the human is looking, not only on the page's error line.
func TestComposeCreateFormRefusesAnEmptyDraft(t *testing.T) {
	a, tb := containersPage(t, containerTabCompose, "")
	wrote := 0
	tb.containerPane.hooks.write = func(ctx context.Context, host, command string, requireApproval bool) (string, string, error) {
		wrote++
		return "", "", nil
	}
	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()
	if err := tt.Click("新建项目"); err != nil {
		t.Fatalf("open the form: %v", err)
	}
	tt.Frame()
	if err := tt.Click("写入"); err != nil {
		t.Fatalf("click 写入: %v", err)
	}
	tt.Frame()
	if tb.containerPane.pendingWrite() != nil {
		t.Fatal("an empty form armed a confirmation")
	}
	st := tb.containerPane.composeCreateState()
	if st.err == "" {
		t.Fatal("the form did not say why it refused")
	}
	if tb.containerPane.err != "" {
		t.Fatalf("the refusal went to the page's error line: %q", tb.containerPane.err)
	}
	if !tt.HasText(st.err) {
		t.Fatalf("the reason %q is not shown in the pane: %v", st.err, tt.Texts())
	}
	if head := mustBox(t, tt, "新建编排"); ctFormMsg(t, tt, st.err).Y < head.Y {
		t.Fatalf("the reason is above the form that refused (y=%.0f < %.0f)",
			ctFormMsg(t, tt, st.err).Y, head.Y)
	}
	if wrote != 0 {
		t.Fatalf("a refused form wrote %d commands", wrote)
	}
}

// The arm step of 写入 shares the form's own error line: a refusal there shows
// in the 新建编排 card too, and the page's error line (cp.err) stays empty.
func TestComposeCreateArmRefusalStaysInTheForm(t *testing.T) {
	a, tb := containersPage(t, containerTabCompose, "")
	tt := ui.NewTester(a.view, 1200, 900)
	tt.Frame()
	if err := tt.Click("新建项目"); err != nil {
		t.Fatalf("open the form: %v", err)
	}
	tt.Frame()
	cp := &tb.containerPane
	st := cp.composeCreateState()
	if !st.open {
		t.Fatal("the form did not open")
	}
	// A pending write whose command cannot be built: this is what the arm step
	// sees when the builder refuses it.
	a.armPendingWriteFor(tb, &guiPendingWrite{
		kind: "compose", action: "create", name: "web", dir: "/srv/web",
		build: func(container.Backend) (string, error) { return "", errors.New("compose create refused") },
	}, &st.err)
	tt.Frame()
	if cp.pendingWrite() != nil {
		t.Fatalf("a refused arm left the strip armed: %+v", cp.pendingWrite())
	}
	if cp.err != "" {
		t.Fatalf("the arm refusal went to the page's error line: %q", cp.err)
	}
	if !strings.Contains(st.err, "compose create refused") {
		t.Fatalf("the form did not keep the arm refusal: %q", st.err)
	}
	if !tt.HasText(st.err) {
		t.Fatalf("the arm refusal %q is not drawn: %v", st.err, tt.Texts())
	}
	head := mustBox(t, tt, "新建编排")
	if r := ctFormMsg(t, tt, "compose create refused"); r.Y < head.Y {
		t.Errorf("the arm refusal (y=%.0f) is above its own form (y=%.0f)", r.Y, head.Y)
	}
}

func hasRun(runs []string, prefix string) bool {
	for _, r := range runs {
		if strings.HasPrefix(r, prefix) {
			return true
		}
	}
	return false
}
