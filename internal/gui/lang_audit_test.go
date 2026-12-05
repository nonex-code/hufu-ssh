package gui

import "testing"

// F5.2.1: the activity page must not rewrite shared UI words. "拒绝" is the
// approval button and "失败" is the queue state; the filter uses its own keys.
func TestEnglishCatalogKeepsExistingWording(t *testing.T) {
	old := currentLanguage()
	t.Cleanup(func() { setLanguage(old) })
	setLanguage("en")

	if got := tr("拒绝"); got != "Decline" {
		t.Fatalf("approval button = %q, want Decline", got)
	}
	if got := tr("失败"); got != "failed" {
		t.Fatalf("queue state = %q, want failed", got)
	}
	if got := tr("结果：拒绝"); got != "Result: denied" {
		t.Fatalf("filter label = %q", got)
	}
	if got := tr("结果：失败"); got != "Result: failed" {
		t.Fatalf("filter label = %q", got)
	}
}
