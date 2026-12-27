package container_test

import (
	"encoding/base64"
	"strings"
	"testing"

	"github.com/nonex-code/hufu-ssh/internal/container"
	"github.com/nonex-code/hufu-ssh/internal/shellast"
	"mvdan.cc/sh/v3/syntax"
)

// composeCreateFixture is a small but realistic compose file: quotes, a
// variable a heredoc would expand and a backtick, i.e. exactly the bytes that
// must not reach the remote shell as text.
const composeCreateFixture = "services:\n" +
	"  web:\n" +
	"    image: nginx:1.25\n" +
	"    ports:\n" +
	"      - \"8080:80\"\n" +
	"    environment:\n" +
	"      GREETING: \"$HOME and `id` and it's fine\"\n"

// The write command carries the file as base64: no byte of the YAML is parsed
// by a shell. This is the injection guard, so it is pinned literally.
func TestComposeFileWriteCommandEncodesTheContent(t *testing.T) {
	cmd, err := container.ComposeFileWriteCommand("/srv/web", composeCreateFixture)
	if err != nil {
		t.Fatal(err)
	}
	want := "printf %s " + "'" + base64.StdEncoding.EncodeToString([]byte(composeCreateFixture)) + "'" +
		" | base64 -d > '/srv/web/docker-compose.yml'"
	if cmd != want {
		t.Fatalf("write command =\n%s\nwant\n%s", cmd, want)
	}
	for _, raw := range []string{"nginx:1.25", "services:", "$HOME", "`id`", "it's fine", "8080:80"} {
		if strings.Contains(cmd, raw) {
			t.Fatalf("the command holds %q verbatim, so the content is not encoded", raw)
		}
	}
	// base64 alone keeps the line free of expansions, so the shell policy has
	// nothing to expand and nothing to guess at.
	if strings.ContainsAny(cmd, "$`") {
		t.Fatalf("%q contains a shell expansion", cmd)
	}
	if v, blocks, reviews := shellast.Decide(cmd, testPolicy); v != shellast.VerdictAllow {
		t.Fatalf("%q must not be flagged: %v blocks=%v reviews=%v", cmd, v, blocks, reviews)
	}
}

// A trailing slash in the directory must not produce a double slash, and the
// content must survive the round trip byte for byte.
func TestComposeFileWriteCommandRoundTrip(t *testing.T) {
	cmd, err := container.ComposeFileWriteCommand("/srv/web/", composeCreateFixture)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(cmd, "> '/srv/web/docker-compose.yml'") {
		t.Fatalf("path = %s", cmd)
	}
	const open, close = "'", "' | base64 -d"
	from := strings.Index(cmd, open)
	to := strings.Index(cmd, close)
	// A missing marker means the command stopped being base64 at all (the
	// degradation the case above pins); fail cleanly instead of slicing -1,
	// so the rest of the package's tests still run.
	if from < 0 || to <= from {
		t.Fatalf("the command is no longer `printf %%s '<base64>' | base64 -d`: %s", cmd)
	}
	body := cmd[from+len(open) : to]
	got, err := base64.StdEncoding.DecodeString(body)
	if err != nil {
		t.Fatalf("the body is not base64: %v", err)
	}
	if string(got) != composeCreateFixture {
		t.Fatalf("round trip = %q", got)
	}
}

func TestComposeCreateRefusesBadInput(t *testing.T) {
	content := "services: {}\n"
	cases := []struct {
		name    string
		project string
		dir     string
		content string
	}{
		{"no project", "", "/srv/web", content},
		{"project with a space", "web app", "/srv/web", content},
		{"project with a slash", "srv/web", "/srv/web", content},
		{"project that is a flag", "-p", "/srv/web", content},
		{"project with a semicolon", "web;id", "/srv/web", content},
		{"uppercase project", "Web", "/srv/web", content},
		{"no directory", "web", "", content},
		{"directory with a newline", "web", "/srv\r\nweb", content},
		{"directory with a NUL", "web", "/srv\x00web", content},
		{"directory that is a flag", "web", "-rf", content},
		{"empty content", "web", "/srv/web", ""},
		{"blank content", "web", "/srv/web", " \n\t\n"},
		{"content with a NUL", "web", "/srv/web", "services:\n\x00\n"},
		{"content too long", "web", "/srv/web", strings.Repeat("a", container.ComposeMaxContent+1)},
	}
	for _, tc := range cases {
		if _, err := container.ComposeCreateCommand(container.BackendDocker, tc.project, tc.dir, tc.content, true); err == nil {
			t.Errorf("%s: must be refused", tc.name)
		}
		if _, err := container.ComposeCreateCommand(container.BackendDocker, tc.project, tc.dir, tc.content, false); err == nil {
			t.Errorf("%s (save only): must be refused", tc.name)
		}
	}
}

func TestValidateComposeContentLimit(t *testing.T) {
	// The limit itself is allowed, one byte more is not: a test that only
	// checks the refusal would pass with the bound off by a factor.
	if err := container.ValidateComposeContent(strings.Repeat("a", container.ComposeMaxContent)); err != nil {
		t.Fatalf("a file of exactly the limit must pass: %v", err)
	}
	if err := container.ValidateComposeContent(strings.Repeat("a", container.ComposeMaxContent+1)); err == nil {
		t.Fatal("one byte over the limit must be refused")
	}
	// Newlines are the point of the field.
	if err := container.ValidateComposeContent("services:\n  web:\n    image: nginx\n"); err != nil {
		t.Fatalf("a multi-line file must pass: %v", err)
	}
}

// up names the file explicitly and keeps the v2/v1 preference the rest of the
// compose verbs use.
func TestComposeUpFileCommand(t *testing.T) {
	cases := []struct {
		backend container.Backend
		project string
		dir     string
		want    string
	}{
		{container.BackendDocker, "web", "/srv/web",
			"docker compose -p 'web' -f '/srv/web/docker-compose.yml' up -d 2>/dev/null || " +
				"docker-compose -p 'web' -f '/srv/web/docker-compose.yml' up -d"},
		{container.BackendPodman, "web", "/srv/web/",
			"podman compose -p 'web' -f '/srv/web/docker-compose.yml' up -d 2>/dev/null || " +
				"podman-compose -p 'web' -f '/srv/web/docker-compose.yml' up -d"},
		{container.BackendDocker, "blog", "/srv/with space",
			"docker compose -p 'blog' -f '/srv/with space/docker-compose.yml' up -d 2>/dev/null || " +
				"docker-compose -p 'blog' -f '/srv/with space/docker-compose.yml' up -d"},
	}
	for _, tc := range cases {
		got, err := container.ComposeUpFileCommand(tc.backend, tc.project, tc.dir)
		if err != nil {
			t.Errorf("%s %s: %v", tc.backend, tc.dir, err)
			continue
		}
		if got != tc.want {
			t.Errorf("%s %s:\n got %s\nwant %s", tc.backend, tc.dir, got, tc.want)
		}
		if v, blocks, reviews := shellast.Decide(got, testPolicy); v != shellast.VerdictAllow {
			t.Errorf("%q must not be flagged: %v blocks=%v reviews=%v", got, v, blocks, reviews)
		}
	}
	if _, err := container.ComposeUpFileCommand(container.BackendKubectl, "web", "/srv/web"); err == nil {
		t.Fatal("kubectl has no compose verb: it must be refused")
	}
}

// The two steps are one shell line joined with &&, so up never runs on a
// failed write; 只保存不启动 leaves up out entirely.
func TestComposeCreateCommandJoinsWriteAndUp(t *testing.T) {
	cmd, err := container.ComposeCreateCommand(container.BackendDocker, "web", "/srv/web", composeCreateFixture, true)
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
	// The up part is grouped: `A && B || C` is `(A && B) || C`, and up is
	// `<v2> || <v1>` itself, so a flattened `write && v2 || v1` would run the
	// v1 up after a failed write and report its exit code 0 as success.
	if want := write + " && ( " + up + " )"; cmd != want {
		t.Fatalf("create command =\n%s\nwant\n%s", cmd, want)
	}
	if !strings.Contains(cmd, "&& ( ") || !strings.HasSuffix(cmd, " )") {
		t.Fatalf("the up fallback is not parenthesised: %s", cmd)
	}
	if strings.Count(cmd, "&&") != 1 {
		t.Fatalf("the write must be guarded by exactly one &&: %s", cmd)
	}
	if v, blocks, reviews := shellast.Decide(cmd, testPolicy); v != shellast.VerdictAllow {
		t.Fatalf("%q must not be flagged: %v blocks=%v reviews=%v", cmd, v, blocks, reviews)
	}

	saved, err := container.ComposeCreateCommand(container.BackendDocker, "web", "/srv/web", composeCreateFixture, false)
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

// TestComposeCreateCommandGroupingIsStructural reads the command's real shell
// tree instead of its text: the top level must be `<write> && ( … )`. A string
// comparison can be kept green by reformatting; the tree cannot, because a
// flattened command parses as `(<write> && <v2>) || <v1>` and then the v1 up
// runs after a failed write.
func TestComposeCreateCommandGroupingIsStructural(t *testing.T) {
	cmd, err := container.ComposeCreateCommand(container.BackendDocker, "web", "/srv/web", "services: {}\n", true)
	if err != nil {
		t.Fatal(err)
	}
	file, err := syntax.NewParser().Parse(strings.NewReader(cmd), "")
	if err != nil {
		t.Fatalf("the command does not parse: %v\n%s", err, cmd)
	}
	if len(file.Stmts) != 1 {
		t.Fatalf("the command is %d statements, so it is not one plan: %s", len(file.Stmts), cmd)
	}
	top, ok := file.Stmts[0].Cmd.(*syntax.BinaryCmd)
	if !ok || top.Op != syntax.AndStmt {
		t.Fatalf("the top level is not `<write> && …`: %T %s", file.Stmts[0].Cmd, cmd)
	}
	// The left side is the write, the right side is the grouped up.
	if _, ok := top.X.Cmd.(*syntax.BinaryCmd); !ok {
		t.Fatalf("the left side is not the `printf … | base64 -d > …` pipeline: %T", top.X.Cmd)
	}
	switch top.Y.Cmd.(type) {
	case *syntax.Subshell, *syntax.Block:
	default:
		t.Fatalf("the up fallback is not grouped (%T), so `up` runs even when the write failed: %s", top.Y.Cmd, cmd)
	}
}
