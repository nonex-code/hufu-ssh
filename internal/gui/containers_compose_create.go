package gui

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/container"
)

// The Compose tab's create form (#340): write a compose file into a host
// directory and start the project, without leaving the window.
//
// Both steps are one pending write (guiPendingWrite with its own build
// closure), so nothing reaches the host before the human confirms the strip —
// and the strip shows the target file, the up command and, in place of the
// manifest, the base64 the command carries. The file is shipped as base64 and
// decoded on the host (internal/container.ComposeCreateCommand): a heredoc
// would let a quote in the YAML end the string and a `$VAR` in it expand.
//
// 只保存不启动 writes the file and starts nothing, which is what a project the
// human wants to review first needs.

// composeCreateState is the Compose tab's own state for creating a project
// (the compose file editor and the up that follows it). Reached through
// containerPane.composeCreateState().
type composeCreateState struct {
	open     bool
	project  string
	dir      string
	content  string
	saveOnly bool
	// err is why the last 写入 armed nothing: the draft check's answer and the
	// arm step's refusal both land here and are drawn in this form's card, not
	// on the page's error line (cp.err is for a whole-page read that failed).
	err string
}

// ctComposeEditorH is the height of the compose file editor: enough for a
// service block, small enough that the project table beside it keeps its
// rows.
const ctComposeEditorH float32 = 96

// ctComposePreviewCols is how many characters of the file's first line the
// plan shows. The manifest is never laid out whole: the form is a plan, not a
// file viewer.
const ctComposePreviewCols = 60

// composeCreateDraft is the form as it stands at one moment. A plan is built
// from a draft (never from the live fields), so editing the form after 写入
// cannot change what an armed strip will run.
type composeCreateDraft struct {
	project string
	dir     string
	content string
	start   bool
}

// composeCreateDraftOf snapshots the form.
func composeCreateDraftOf(st *composeCreateState) composeCreateDraft {
	return composeCreateDraft{
		project: strings.TrimSpace(st.project),
		dir:     strings.TrimSpace(st.dir),
		content: st.content,
		start:   !st.saveOnly,
	}
}

// composeCreatePending builds the confirmation for one draft: the command is
// rebuilt from the captured values, so the strip and the write always agree.
// It refuses a draft whose command cannot be built, exactly like every other
// armPendingWriteFor caller. Pure, so a headless test pins it without a window.
func composeCreatePending(b container.Backend, d composeCreateDraft) (*guiPendingWrite, error) {
	if _, err := container.ComposeCreateCommand(b, d.project, d.dir, d.content, d.start); err != nil {
		return nil, err
	}
	p := &guiPendingWrite{kind: "compose", action: "create", name: d.project, dir: d.dir}
	p.build = func(backend container.Backend) (string, error) {
		return container.ComposeCreateCommand(backend, d.project, d.dir, d.content, d.start)
	}
	return p, nil
}

// composeContentLines is how many lines the file has as it will be written:
// a trailing newline ends the last line instead of adding an empty one, the
// way wc -l counts. It reads the same string the bytes are counted from, so
// the two numbers in the plan always describe one file.
func composeContentLines(content string) int {
	if content == "" {
		return 0
	}
	n := strings.Count(content, "\n")
	if !strings.HasSuffix(content, "\n") {
		n++
	}
	return n
}

// composeContentPreview is the one-line glimpse of the file: the first
// non-blank line, cut short, with the line and byte counts of the content as
// it is written beside it. It is what the plan shows in place of the manifest.
func composeContentPreview(content string) string {
	trimmed := strings.TrimSpace(content)
	if trimmed == "" {
		return tr("（还没有内容）")
	}
	first := strings.SplitN(trimmed, "\n", 2)[0]
	if runes := []rune(first); len(runes) > ctComposePreviewCols {
		first = string(runes[:ctComposePreviewCols]) + "…"
	}
	return fmt.Sprintf(tr("%s（共 %d 行 / %d 字节）"), first, composeContentLines(content), len(content))
}

// composeCreatePlanLines is the plan in words, shown above the 写入 button and
// before anything is armed: which file the content goes to, a glimpse of it,
// and either the up command that follows or the note that nothing starts.
func composeCreatePlanLines(b container.Backend, d composeCreateDraft) []string {
	path, err := container.ComposeFilePath(d.dir)
	if err != nil {
		return nil
	}
	lines := []string{
		fmt.Sprintf(tr("写入 %s：%s"), path, composeContentPreview(d.content)),
	}
	if !d.start {
		return append(lines, tr("只保存：不执行 up，写完刷新项目列表"))
	}
	up, err := container.ComposeUpFileCommand(b, d.project, d.dir)
	if err != nil {
		return nil
	}
	return append(lines, fmt.Sprintf(tr("启动：%s"), up))
}

// composeCreateBar is drawn on the Compose tab above the project list: the
// entry point to create a new compose project and the directory up -d runs in.
// Both live in one card: the tab has one table and it needs the room — at a 600
// tall window two separate form cards above it left the table 24px of scroll,
// which is no row at all.
func (a *App) composeCreateBar(c *ui.Context, t *ui.Theme, tb *terminalTab) {
	cp := &tb.containerPane
	ex := cp.extraState()
	st := cp.composeCreateState()
	card := ctCard(c, t, 0).Gap(gapSmall)
	if st.open {
		// Open, the form is capped at half the page and scrolls inside
		// itself: left unbounded it pushed the project table out of a 600
		// tall window entirely.
		card = card.MaxHeightPercent(ctFormMaxPct)
	}
	card.Children(func() {
		ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tr("新建编排")).FontSize(fontSmall).Bold().TextColor(t.TextMuted)
			ui.Spacer(c)
			label := tr("新建项目")
			if st.open {
				label = tr("收起")
			}
			ctButton(c, t, "ct:compose:new", label, ctButtonPlain, label, func() {
				st.open = !st.open
				st.err = ""
				// The directory the 按目录操作 row already names is the one
				// the human is most likely to write into.
				if st.open && strings.TrimSpace(st.dir) == "" {
					st.dir = strings.TrimSpace(ex.composeDir)
				}
				a.invalidate()
			})
		})
		// 按目录操作: up -d runs in the project's directory, so the directory is
		// its own labelled row rather than a field floating above the table.
		ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tr("按目录操作")).FontSize(fontSmall).Bold().TextColor(t.TextMuted)
			ui.Text(c, tr("项目目录")).FontSize(fontMicro).TextColor(t.TextMuted)
			ui.TextInput(c.Key("ct:compose:dir"), &ex.composeDir).
				Placeholder(tr("含 compose 文件的目录（up 需要，其它动作可选）")).Grow(1)
		})
		ui.Text(c, tr("up -d 在这个目录里执行；只填项目名时只有 down / 重启 / ps / 日志可用")).
			FontSize(fontMicro).TextColor(t.TextMuted)
		if !st.open {
			return
		}
		ui.Divider(c)
		ui.Scroll(c).Grow(1).Gap(gapSmall).Children(func() {
			ui.Text(c, tr("写一份 compose 文件到主机目录：写入与启动在同一条命令里，确认条确认后才改主机")).
				FontSize(fontMicro).TextColor(t.TextMuted)

			ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
				ui.Text(c, tr("项目名")).FontSize(fontMicro).TextColor(t.TextMuted)
				ui.TextInput(c.Key("ct:compose:new:project"), &st.project).
					Placeholder(tr("小写字母、数字、- 和 _")).Width(ctNameW + 80)
				ui.Text(c, tr("主机目录")).FontSize(fontMicro).TextColor(t.TextMuted)
				ui.TextInput(c.Key("ct:compose:new:dir"), &st.dir).
					Placeholder(tr("主机上已存在的目录，例如 /srv/app")).Grow(1)
			})

			ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
				ctSegmented(c, t, func() {
					for _, saveOnly := range []bool{false, true} {
						label := tr("保存并启动")
						key := "ct:compose:new:mode:start"
						if saveOnly {
							label, key = tr("只保存不启动"), "ct:compose:new:mode:save"
						}
						active := saveOnly == st.saveOnly
						el := ctSegment(c, t, key, label, active)
						if el.Clicked() && !active {
							st.saveOnly = saveOnly
							st.err = ""
							a.invalidate()
						}
					}
				})
				ui.Spacer(c)
				ui.Text(c, tr("compose 文件内容")).FontSize(fontMicro).TextColor(t.TextMuted)
				ui.Text(c, fmt.Sprintf(tr("%d / %d 字节"), len(st.content), container.ComposeMaxContent)).
					FontSize(fontMicro).TextColor(t.TextMuted)
			})

			ui.TextArea(c, &st.content).Height(ctComposeEditorH).
				Placeholder("services:\n  web:\n    image: nginx:1.25\n    ports:\n      - \"8080:80\"")

			d := composeCreateDraftOf(st)
			for _, line := range composeCreatePlanLines(cp.backend, d) {
				ui.Text(c, line).FontSize(fontMicro).TextColor(t.TextMuted).SingleLine()
			}
			if st.err != "" {
				ui.Text(c, st.err).FontSize(fontSmall).TextColor(t.Danger)
			}
			ui.Row(c).FillWidth().Gap(gapSmall).AlignItems(ui.Center).Children(func() {
				ctButton(c, t, "ct:compose:new:write", tr("写入"), ctButtonPrimary,
					tr("先在确认条里确认，确认后才写文件并启动"), func() {
						p, err := composeCreatePending(cp.backend, d)
						if err != nil {
							st.err = err.Error()
							a.invalidate()
							return
						}
						st.err = ""
						a.armPendingWriteFor(tb, p, &st.err)
					})
				ui.Text(c, tr("确认条里显示目标路径与 up 命令；内容以 base64 出现在命令里，不展开原文")).
					FontSize(fontMicro).TextColor(t.TextMuted).SingleLine()
			})
		})
	})
}
