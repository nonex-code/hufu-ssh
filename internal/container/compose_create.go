package container

import (
	"encoding/base64"
	"fmt"
	"strings"
)

// Creating a compose project (#340): the GUI's Compose tab writes a compose
// file into a host directory and then starts it. Two things make this a
// command builder instead of a heredoc in the view:
//
//   - the file travels as base64 and is decoded on the host
//     (`printf %s '<b64>' | base64 -d > <path>`), so not one byte of the YAML
//     is parsed by a shell: a quote, a `$VAR` or a backtick in the user's
//     content cannot end the string or be expanded;
//   - the two verbs are one line joined with `&&`, with the up part (which is
//     itself a `<v2> || <v1>` fallback) parenthesised, so `up` only runs when
//     the write actually succeeded and a failed write keeps its own exit code;
//     the human confirms the whole plan once.
//
// Everything here is pure: the same functions build the command the
// confirmation strip shows and the command that is finally sent, so a
// headless test can pin both without a window or a daemon.

const (
	// ComposeFileName is the file the create form writes; `compose up -f`
	// names it explicitly, so a directory that also holds a compose.yaml is
	// not ambiguous.
	ComposeFileName = "docker-compose.yml"

	// ComposeMaxContent bounds the file the form accepts. The whole file
	// travels as base64 inside one OpExec command line and the confirmation
	// strip shows that line, so 16 KiB (a large project) is the ceiling.
	ComposeMaxContent = 16 * 1024
)

// ValidateComposeContent checks the file the create form writes. Newlines are
// the point of the field, so they are allowed; a NUL is not (it would end the
// argv the far side parses). The YAML itself is not judged here: the runtime
// is the authority on that, and a wrong file shows up as a failing `up` with
// the runtime's own message.
func ValidateComposeContent(content string) error {
	if strings.TrimSpace(content) == "" {
		return fmt.Errorf("container: a compose file content is required")
	}
	if len(content) > ComposeMaxContent {
		return fmt.Errorf("container: compose file content is %d bytes, more than the %d byte limit", len(content), ComposeMaxContent)
	}
	if strings.IndexByte(content, 0) >= 0 {
		return fmt.Errorf("container: compose file content must not hold a NUL byte")
	}
	return nil
}

// ComposeFilePath is the file a project directory's compose file lives at.
// The directory is required (the file has to land somewhere known), one path
// and not a flag: ValidateComposeDir refuses newlines and NULs, and a leading
// '-' is refused here because it would read as an option to a later verb.
func ComposeFilePath(dir string) (string, error) {
	dir = strings.TrimSpace(dir)
	if err := ValidateComposeDir(dir); err != nil {
		return "", err
	}
	if dir == "" {
		return "", fmt.Errorf("container: a compose project directory is required")
	}
	if strings.HasPrefix(dir, "-") {
		return "", fmt.Errorf("container: refusing compose directory %q: it starts with '-'", dir)
	}
	return strings.TrimRight(dir, "/") + "/" + ComposeFileName, nil
}

// ComposeFileWriteCommand writes the compose file on the host. The content is
// base64 encoded here and decoded by the host's base64(1) into the target
// path, which Quote wraps; the path's directory must exist already (the form
// says so), so a typo fails with the shell's own message instead of creating
// trees.
func ComposeFileWriteCommand(dir, content string) (string, error) {
	path, err := ComposeFilePath(dir)
	if err != nil {
		return "", err
	}
	if err := ValidateComposeContent(content); err != nil {
		return "", err
	}
	body := base64.StdEncoding.EncodeToString([]byte(content))
	return "printf %s " + Quote(body) + " | base64 -d > " + Quote(path), nil
}

// ComposeUpFileCommand starts the project named by its file. -f names the
// file, so `up` depends neither on the remote shell's working directory nor on
// the file happening to be called compose.yaml; the v2 plugin and the v1
// binary are tried in the order internal/container/compose.go fixes for every
// other compose verb.
func ComposeUpFileCommand(b Backend, project, dir string) (string, error) {
	project = strings.TrimSpace(project)
	if err := ValidateComposeProject(project); err != nil {
		return "", err
	}
	path, err := ComposeFilePath(dir)
	if err != nil {
		return "", err
	}
	return composeVerb(b, "-p "+Quote(project)+" -f "+Quote(path)+" up -d")
}

// ComposeCreateCommand is the whole plan: write the file and, when start is
// set, bring the project up in the same shell line so `up` runs only if the
// write succeeded. start=false is the 只保存不启动 option: the file is written
// and nothing is started.
//
// The up part is parenthesised on purpose. `A && B || C` groups as
// `(A && B) || C`, and up is itself `<v2> || <v1>`, so the bare form
// `write && v2 || v1` runs the v1 up after a failed write — and then reports
// v1's exit code, which is 0, so the GUI would call a failed write a success.
func ComposeCreateCommand(b Backend, project, dir, content string, start bool) (string, error) {
	if err := ValidateComposeProject(project); err != nil {
		return "", err
	}
	write, err := ComposeFileWriteCommand(dir, content)
	if err != nil {
		return "", err
	}
	if !start {
		return write, nil
	}
	up, err := ComposeUpFileCommand(b, project, dir)
	if err != nil {
		return "", err
	}
	return write + " && ( " + up + " )", nil
}
