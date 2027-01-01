package gui

import (
	"regexp"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

// helpSectionTitles are the sections the issue (#24) requires the built-in
// guide to cover. Every one of them must reach the reader, in the web view's
// HTML and in the native fallback alike.
var helpSectionTitles = []string{
	"快速开始",
	"标题栏与窗口",
	"终端",
	"xup",
	"xdn",
	"mdview",
	"命令补全",
	"监控与告警",
	"容器与集群",
	"运维",
	"Runbook",
	"AI Copilot",
	"端口转发",
	"文件面板",
	"活动日志",
	"服务器管理",
	"MCP",
	"设置",
	"快捷键",
	"限制与已知边界",
}

// TestStripHasHelpButton: the help button sits beside settings in the title
// bar, and clicking it opens help (headless: the state bit flips).
func TestStripHasHelpButton(t *testing.T) {
	a := readyApp(demoHosts...)
	tt := ui.NewTester(a.view, 1000, 700)
	if !tt.HasText("帮助") {
		t.Fatalf("the strip has no help button: %v", tt.Texts())
	}
	if a.helpState().open {
		t.Fatal("help must not be open before the click")
	}
	if err := tt.Click("帮助"); err != nil {
		t.Fatal(err)
	}
	st := a.helpState()
	if !st.open {
		t.Fatal("clicking the help button left the help state closed")
	}
	// Headless there is no window to create a web view in: the fallback is
	// what a headless render shows.
	if !st.fallback {
		t.Fatal("headless help must be on the fallback path")
	}
	if st.view != nil {
		t.Fatalf("headless help created a web view: %+v", st)
	}
	if a.activePage != pageHelp || !a.pageOpen(pageHelp) {
		t.Fatalf("clicking 帮助 did not open the help page as a tab: active=%q pages=%v", a.activePage, a.pages)
	}
	// A second click must not open a second window or reset the state.
	if err := tt.Click("帮助"); err != nil {
		t.Fatal(err)
	}
	if !st.open {
		t.Fatal("a second click closed the help state")
	}
}

// TestHelpFallbackDecision: the web view is used only when the machine has one
// and nothing forced the fallback.
func TestHelpFallbackDecision(t *testing.T) {
	old := helpWebViewAvailable
	t.Cleanup(func() { helpWebViewAvailable = old })

	helpWebViewAvailable = func() bool { return true }
	if !helpUseWebView(false) {
		t.Error("with a web view available and no forced fallback, the web view must be used")
	}
	if helpUseWebView(true) {
		t.Error("a forced fallback must win over an available web view")
	}

	helpWebViewAvailable = func() bool { return false }
	if helpUseWebView(false) {
		t.Error("without a web view available the fallback must be used")
	}
	if helpUseWebView(true) {
		t.Error("without a web view and forced, the fallback must be used")
	}
}

// TestHelpOpenUsesAvailableWebViewDecision: openHelp picks the fallback from
// the same decision, so a machine without a web view never asks for one.
func TestHelpOpenUsesAvailableWebViewDecision(t *testing.T) {
	old := helpWebViewAvailable
	t.Cleanup(func() { helpWebViewAvailable = old })

	helpWebViewAvailable = func() bool { return false }
	a := readyApp()
	a.openHelp()
	if st := a.helpState(); !st.open || !st.fallback {
		t.Fatalf("no web view: open=%v fallback=%v, want open and fallback", st.open, st.fallback)
	}
	a.closeHelp()
	if a.helpState().open {
		t.Fatal("closeHelp headless must clear the open state")
	}

	// Headless still shows the fallback even where a web view exists: there is
	// no window to create it in.
	helpWebViewAvailable = func() bool { return true }
	b := readyApp()
	b.openHelp()
	if st := b.helpState(); !st.open || !st.fallback {
		t.Fatalf("headless with a web view: open=%v fallback=%v, want open and fallback", st.open, st.fallback)
	}
}

// TestHelpFallbackViewReadsTheDocument: with no web view the native scrolled
// text still carries every required section, so the window is never blank.
func TestHelpFallbackViewReadsTheDocument(t *testing.T) {
	a := readyApp()
	a.openHelp()
	tt := ui.NewTester(a.helpView, 920, 700)

	for _, want := range []string{
		"帮助",
		"快速开始",
		"xup",
		"监控与告警",
		"容器与集群",
		"Runbook",
		"AI Copilot",
		"快捷键",
		"限制与已知边界",
	} {
		if !tt.HasText(want) {
			t.Fatalf("fallback help view is missing %q: %v", want, tt.Texts())
		}
	}
	// The HTML tags must not leak into the native text.
	for _, leak := range []string{"<h2", "<div", "<style", "<table", "&lt;"} {
		for _, got := range tt.Texts() {
			if strings.Contains(got, leak) {
				t.Fatalf("fallback text carries markup %q: %q", leak, got)
			}
		}
	}
}

// TestHelpDocCoversEverySection: the embedded document has every required
// section as a real heading, not just as a word somewhere.
func TestHelpDocCoversEverySection(t *testing.T) {
	if strings.TrimSpace(helpDocHTML) == "" {
		t.Fatal("the embedded help document is empty")
	}
	for _, want := range helpSectionTitles {
		if !strings.Contains(helpDocHTML, want) {
			t.Errorf("help document is missing %q", want)
		}
	}
	// Spot-check that the required facts are stated, not only the headings.
	for _, want := range []string{
		"ai.policy.terminal",
		"fill",
		"execute",
		"off",
		"PASS",
		"FAIL",
		"WARN",
		"SKIP",
		"monitor.save",
		"docker exec -it",
		"~user",
		"**",
		"sshd",
		"not_running",
	} {
		if !strings.Contains(helpDocHTML, want) {
			t.Errorf("help document does not mention %q", want)
		}
	}
}

// TestHelpDocHasNoInternalIssueNumbers: the guide is written for users, so it
// names no internal issue or plan and promises nothing that has not shipped.
func TestHelpDocHasNoInternalIssueNumbers(t *testing.T) {
	for _, banned := range []string{"issue #", "（#", "(#", "预留位", "合入后生效"} {
		if strings.Contains(helpDocHTML, banned) {
			t.Errorf("help document carries internal wording %q", banned)
		}
	}
}

// TestHelpDocStatesTheServiceAlertFamily: a service alert is judged per daemon
// family, not per name: a name the host does not know is no evidence, and one
// active member (a .socket included) silences the family.
func TestHelpDocStatesTheServiceAlertFamily(t *testing.T) {
	for _, want := range []string{"守护进程族", "不算证据", "没有任何成员处于", "unknown", ".socket"} {
		if !strings.Contains(helpDocHTML, want) {
			t.Errorf("help document does not state the service alert rule (%q missing)", want)
		}
	}
}

// TestHelpDocIsSelfContained: inline CSS and at most one inline script (the
// table-of-contents highlight), no external resources, and every
// table-of-contents link points at a section that exists.
func TestHelpDocIsSelfContained(t *testing.T) {
	low := strings.ToLower(helpDocHTML)
	for _, banned := range []string{"http://", "https://", "<link", "src=", "@import", "url("} {
		if strings.Contains(low, banned) {
			t.Errorf("help document must be self-contained, found %q", banned)
		}
	}
	if !strings.Contains(helpDocHTML, "<style>") || !strings.Contains(helpDocHTML, "prefers-color-scheme") {
		t.Error("help document should carry inline CSS that follows the light/dark appearance")
	}
	if !strings.Contains(helpDocHTML, `charset="utf-8"`) {
		t.Error("help document must declare its charset")
	}

	ids := map[string]bool{}
	for _, m := range regexp.MustCompile(`id="([^"]+)"`).FindAllStringSubmatch(helpDocHTML, -1) {
		ids[m[1]] = true
	}
	links := regexp.MustCompile(`href="#([^"]+)"`).FindAllStringSubmatch(helpDocHTML, -1)
	linked := map[string]bool{}
	for _, m := range links {
		linked[m[1]] = true
		if !ids[m[1]] {
			t.Errorf("anchor #%s has no matching id", m[1])
		}
	}
	// Every section is reachable from the table of contents.
	sections := regexp.MustCompile(`<h2 id="([^"]+)"`).FindAllStringSubmatch(helpDocHTML, -1)
	if len(sections) == 0 {
		t.Fatal("help document has no section headings")
	}
	for _, m := range sections {
		if !linked[m[1]] {
			t.Errorf("section #%s has no table-of-contents link", m[1])
		}
	}
}

// TestHelpDocHasSidebarLayout: the guide is a two-column page — a sticky
// table of contents on the left in seven groups, the prose on the right at a
// readable measure — that folds the contents behind a button on a narrow
// window, with callouts for the notes and limits and one inline script that
// marks the section on screen.
func TestHelpDocHasSidebarLayout(t *testing.T) {
	for _, want := range []string{
		`class="sidebar"`,
		`class="content"`,
		"position: sticky",
		"@media (max-width: 940px)",
		"IntersectionObserver",
		`class="callout`,
		"--content: 800px",
		"<kbd>",
	} {
		if !strings.Contains(helpDocHTML, want) {
			t.Errorf("help document is missing layout piece %q", want)
		}
	}
	if got := strings.Count(helpDocHTML, `class="toc-group"`); got != 7 {
		t.Errorf("table of contents has %d groups, want 7", got)
	}
	// One inline script, and it loads nothing (the self-contained test bans
	// src= and URLs).
	if got := strings.Count(helpDocHTML, "<script>"); got != 1 {
		t.Errorf("help document has %d inline scripts, want 1", got)
	}
	// Every section heading carries its number in a .sec-num span, so the
	// numbered table of contents and the headings cannot drift apart: the
	// guide has 19 numbered sections (xup and xdn share one).
	h2 := regexp.MustCompile(`<h2 id="[^"]+"><span class="sec-num">[0-9]+\.</span> `).FindAllString(helpDocHTML, -1)
	if len(h2) != 19 {
		t.Errorf("help document has %d numbered section headings, want 19", len(h2))
	}
}

// TestHelpPlainTextIsReadable: the HTML-to-text conversion keeps the
// document's structure (headings, items) and drops the markup.
func TestHelpPlainTextIsReadable(t *testing.T) {
	txt := helpPlainText(helpDocHTML)
	if len(txt) < 4000 {
		t.Fatalf("plain-text help is suspiciously short: %d bytes", len(txt))
	}
	for _, want := range []string{"# 虎符 hufu-ssh 使用指南", "## 1. 快速开始", "## 18. 限制与已知边界", "  · "} {
		if !strings.Contains(txt, want) {
			t.Errorf("plain text is missing %q", want)
		}
	}
	for _, banned := range []string{"<style", "<h2", "<p>", "</", "&lt;", "&amp;", "&#"} {
		if strings.Contains(txt, banned) {
			t.Errorf("plain text still carries markup %q", banned)
		}
	}
	// The text must not have a run of more than two blank lines.
	if strings.Contains(txt, "\n\n\n") {
		t.Error("plain text keeps runs of blank lines")
	}
}

// TestHelpEntitiesDecode: the few entities the document writes come back as
// their characters.
func TestHelpEntitiesDecode(t *testing.T) {
	in := "<p>a &lt;b&gt; &amp; &quot;c&quot; &#39;d&#39; &nbsp;e</p>"
	got := helpPlainText(in)
	if got != "a <b> & \"c\" 'd'  e" {
		t.Fatalf("decoded = %q", got)
	}
}
