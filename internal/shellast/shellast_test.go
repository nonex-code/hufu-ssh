package shellast

import (
	"testing"
)

func TestDecideBlock(t *testing.T) {
	p := &Policy{
		Block:  []Rule{{Cmd: "reboot"}, {Cmd: "rm", Arg: "-rf", Path: "/"}},
		Review: []Rule{{Cmd: "kill"}},
	}

	tests := []struct {
		cmd     string
		want    Verdict
	}{
		{"reboot", VerdictBlock},
		{"reboot now", VerdictBlock},
		{"rm -rf /", VerdictBlock},
		{"rm -rf / --no-preserve-root", VerdictBlock},
		{"kill 1234", VerdictReview},
		{"ls -la", VerdictAllow},
		{"echo hello", VerdictAllow},
	}

	for _, tt := range tests {
		got, _, _ := Decide(tt.cmd, p)
		if got != tt.want {
			t.Errorf("%q: got %s, want %s", tt.cmd, got, tt.want)
		}
	}
}

func TestDecideEmptyPolicy(t *testing.T) {
	got, _, _ := Decide("rm -rf /", nil)
	if got != VerdictAllow {
		t.Errorf("nil policy: got %s, want allow", got)
	}

	got, _, _ = Decide("rm -rf /", &Policy{})
	if got != VerdictAllow {
		t.Errorf("empty policy: got %s, want allow", got)
	}
}

func TestDecideShellBypass(t *testing.T) {
	p := &Policy{
		Block: []Rule{{Cmd: "reboot"}, {Cmd: "rm", Arg: "-rf", Path: "/"}},
	}

	tests := []struct {
		cmd  string
		want Verdict
	}{
		// Shell escaping that AST normalizes.
		{`r\eb\oot`, VerdictBlock},
		{`'re'boot`, VerdictBlock},
		// Command substitution: $(echo rm) -rf /
		{`$(echo rm) -rf /`, VerdictAllow}, // CmdSubst args not matched as 'cmd'
		// sh -c "reboot"
		{`sh -c "reboot"`, VerdictBlock},
		{`bash -c 'rm -rf /'`, VerdictBlock},
		// Python -c
		{`python -c "import os; os.system('reboot')"`, VerdictAllow}, // python -c content scanned but 'python' not blocked
	}

	for _, tt := range tests {
		got, _, _ := Decide(tt.cmd, p)
		if got != tt.want {
			t.Errorf("%q: got %s, want %s", tt.cmd, got, tt.want)
		}
	}
}

func TestDecideBase64Pipeline(t *testing.T) {
	p := &Policy{
		Block: []Rule{{Cmd: "rm", Arg: "-rf", Path: "/"}},
	}

	// echo "cm0gLXJmIC8=" | base64 -d | sh
	// cm0gLXJmIC8= decodes to "rm -rf /"
	got, blocks, _ := Decide(`echo "cm0gLXJmIC8=" | base64 -d | sh`, p)
	if got != VerdictBlock {
		t.Errorf("base64 pipeline: got %s, want block", got)
	}
	if len(blocks) == 0 {
		t.Error("base64 pipeline: expected blocks, got none")
	}
}

func TestDecideBinaryBranch(t *testing.T) {
	p := &Policy{
		Block: []Rule{{Cmd: "rm", Arg: "-rf", Path: "/"}},
	}

	got, _, _ := Decide("echo start && rm -rf / && echo done", p)
	if got != VerdictBlock {
		t.Errorf("&& branch: got %s, want block", got)
	}

	got, _, _ = Decide("false || rm -rf /", p)
	if got != VerdictBlock {
		t.Errorf("|| branch: got %s, want block", got)
	}
}

func TestDecideWriteExec(t *testing.T) {
	p := &Policy{
		Block: []Rule{{Cmd: "reboot"}},
	}

	// echo 'import os; os.system("reboot")' > /tmp/x.py
	got, blocks, _ := Decide(`echo 'import os; os.system("reboot")' > /tmp/x.py`, p)
	// echo itself is not blocked, but the content is not auto-blocked
	// because write tracking only records the content for visibility.
	_ = got
	_ = blocks
	// This test just verifies that the write is recognized without panic.
}

func TestDecideUnparseable(t *testing.T) {
	p := &Policy{
		Block: []Rule{{Cmd: "reboot"}},
	}
	got, _, _ := Decide("((((((unparseable", p)
	if got == VerdictBlock {
		t.Error("unparseable command should not be blocked by name match")
	}
}

func TestDecideSubshell(t *testing.T) {
	p := &Policy{
		Block: []Rule{{Cmd: "rm", Arg: "-rf", Path: "/"}},
	}

	// Parenthesized subshell.
	got, _, _ := Decide("(rm -rf /)", p)
	if got != VerdictBlock {
		t.Errorf("(rm -rf /): got %s, want block", got)
	}

	// Nested subshell.
	got, _, _ = Decide("( ( rm -rf / ) )", p)
	if got != VerdictBlock {
		t.Errorf("nested subshell: got %s, want block", got)
	}
}

func TestDecideHeredoc(t *testing.T) {
	p := &Policy{
		Block: []Rule{{Cmd: "rm", Arg: "-rf", Path: "/"}},
	}

	// Heredoc with inline dangerous command.
	got, _, _ := Decide("cat <<EOF > /tmp/x.sh\nrm -rf /\nEOF", p)
	if got != VerdictBlock {
		t.Errorf("heredoc with rm -rf /: got %s, want block", got)
	}
}

func TestDecideWhileFor(t *testing.T) {
	p := &Policy{
		Block: []Rule{{Cmd: "rm", Arg: "-rf", Path: "/"}},
	}

	// while loop body.
	got, _, _ := Decide("while false; do rm -rf /; done", p)
	if got != VerdictBlock {
		t.Errorf("while loop: got %s, want block", got)
	}

	// for loop body.
	got, _, _ = Decide("for f in a b; do rm -rf /; done", p)
	if got != VerdictBlock {
		t.Errorf("for loop: got %s, want block", got)
	}
}

func TestDecideDynamic(t *testing.T) {
	p := &Policy{
		Block: []Rule{{Cmd: "rm", Arg: "-rf", Path: "/"}},
	}

	// Variable command: cannot be resolved statically, must go to review.
	got, _, _ := Decide(`X="something"; sh $X`, p)
	if got != VerdictReview {
		t.Errorf("variable command: got %s, want review", got)
	}

	got, _, _ = Decide("echo $(cat /tmp/cmd)", p)
	if got != VerdictReview {
		t.Errorf("dynamic subshell arg: got %s, want review", got)
	}
}

func TestDecideEval(t *testing.T) {
	p := &Policy{
		Block: []Rule{{Cmd: "rm", Arg: "-rf", Path: "/"}},
	}

	// eval with inline dangerous command.
	got, _, _ := Decide(`eval "rm -rf /"`, p)
	if got != VerdictBlock {
		t.Errorf("eval inline: got %s, want block", got)
	}

	// eval with dynamic content: review.
	got, _, _ = Decide(`eval $(cat /tmp/x)`, p)
	if got != VerdictReview {
		t.Errorf("eval dynamic: got %s, want review", got)
	}
}

func TestDecideSudo(t *testing.T) {
	p := &Policy{
		Block: []Rule{{Cmd: "rm", Arg: "-rf", Path: "/"}},
	}

	got, _, _ := Decide("sudo rm -rf /", p)
	if got != VerdictBlock {
		t.Errorf("sudo rm -rf /: got %s, want block", got)
	}

	got, _, _ = Decide("sudo -u root reboot", p)
	if got != VerdictAllow {
		t.Errorf("sudo -u root reboot: got %s, want allow (reboot not blocked)", got)
	}
}

func TestDecideXargs(t *testing.T) {
	p := &Policy{
		Block: []Rule{{Cmd: "rm", Arg: "-rf", Path: "/"}},
	}

	// xargs cannot be statically resolved: review.
	got, _, _ := Decide("echo /etc | xargs rm -rf", p)
	if got != VerdictReview {
		t.Errorf("xargs pipeline: got %s, want review", got)
	}
}

func TestDecideDeepNesting(t *testing.T) {
	p := &Policy{
		Block: []Rule{{Cmd: "rm", Arg: "-rf", Path: "/"}},
	}

	// Adversarial deep nesting must not blow the stack or hang;
	// it must degrade to review. Nesting grows linearly here.
	deep := "rm -rf /"
	for i := 0; i < maxDepth+10; i++ {
		deep = "eval " + deep
	}
	got, _, _ := Decide(deep, p)
	if got != VerdictReview {
		t.Errorf("deep nesting: got %s, want review", got)
	}
}