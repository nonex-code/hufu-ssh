package container

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// docker-compose support (#264 item 2): list the compose projects on a host
// and drive the everyday verbs against one project. Both the compose v2
// plugin (`docker compose`) and the standalone v1 binary (`docker-compose`)
// are covered: the project list tries the plugin and falls back to the
// standalone binary, so an older host that only installed docker-compose still
// answers.
//
// ComposeReadActions never change the host; ComposeWriteActions do and are
// plan-first at the call sites (read-only guard + RequireApproval), exactly
// like the container and k8s verbs.
var (
	ComposeReadActions  = []string{"logs", "ls", "ps"}
	ComposeWriteActions = []string{"down", "restart", "up"}
)

// composeProjectRe is a compose project name: lower case letters, digits, '-'
// and '_'. Anything else is refused instead of quoted, so a project name can
// never smuggle a flag or a second command into the argv.
var composeProjectRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)

// ValidateComposeProject checks a project name.
func ValidateComposeProject(project string) error {
	project = strings.TrimSpace(project)
	if project == "" {
		return fmt.Errorf("container: a compose project name is required")
	}
	if len(project) > 63 {
		return fmt.Errorf("container: compose project name is longer than 63 characters")
	}
	if !composeProjectRe.MatchString(project) {
		return fmt.Errorf("container: refusing compose project %q: lower case letters, digits, '-' and '_' only", project)
	}
	return nil
}

// ValidateComposeDir checks the optional project directory a compose command
// runs in (the directory holding the compose file, needed by `up`).
func ValidateComposeDir(dir string) error {
	if dir == "" {
		return nil
	}
	if len(dir) > 4096 {
		return fmt.Errorf("container: compose directory is longer than 4096 characters")
	}
	if strings.ContainsAny(dir, "\x00\r\n") {
		return fmt.Errorf("container: compose directory must be one path (no newline or NUL)")
	}
	return nil
}

// composeBase is the two-word prefix for a backend: `<exe> compose` for the
// v2 plugin and `<exe>-compose` for the v1 binary. `ls` tries the plugin
// first and falls back; the verbs use the same preference in one shell line.
func composePlugin(b Backend) (string, error) {
	exe, err := commandExe(b)
	if err != nil {
		return "", err
	}
	return exe + " compose", nil
}

func composeStandalone(b Backend) (string, error) {
	exe, err := commandExe(b)
	if err != nil {
		return "", err
	}
	return exe + "-compose", nil
}

// composeVerb builds `<plugin> <args> 2>/dev/null || <standalone> <args>` so
// one command works on hosts with only one of the two installed. The first
// branch's stderr is dropped because a missing plugin prints "docker: 'compose'
// is not a docker command"; when the fallback also fails its stderr is kept
// (the 2>/dev/null only covers the first branch).
func composeVerb(b Backend, args string) (string, error) {
	plugin, err := composePlugin(b)
	if err != nil {
		return "", err
	}
	standalone, err := composeStandalone(b)
	if err != nil {
		return "", err
	}
	return plugin + " " + args + " 2>/dev/null || " + standalone + " " + args, nil
}

// ComposeLSCommand lists the compose projects on the host (read-only).
func ComposeLSCommand(b Backend) (string, error) {
	return composeVerb(b, "ls")
}

// ComposeCommand builds one compose verb for a project.
//
//	action: ls | ps | logs | up | down | restart
//
// project is required for everything except ls. dir is optional and prefixes
// `cd '<dir>' && `: `up` needs it (compose resolves the compose file from the
// working directory), and the other verbs accept it too. tail bounds logs.
func ComposeCommand(b Backend, action, project, dir string, tail int) (string, error) {
	action = strings.ToLower(strings.TrimSpace(action))
	if err := ValidateComposeDir(dir); err != nil {
		return "", err
	}
	if action == "ls" {
		cmd, err := ComposeLSCommand(b)
		if err != nil {
			return "", err
		}
		return withComposeDir(cmd, dir), nil
	}
	switch action {
	case "ps", "logs", "up", "down", "restart":
	default:
		return "", fmt.Errorf("container: unknown compose action %q (want ls, ps, logs, up, down or restart)", action)
	}
	if err := ValidateComposeProject(project); err != nil {
		return "", err
	}
	if action == "up" && strings.TrimSpace(dir) == "" {
		return "", fmt.Errorf("container: compose up needs the project directory (dir) holding the compose file")
	}
	args := "-p " + Quote(project)
	switch action {
	case "ps":
		args += " ps -a"
	case "logs":
		args += " logs --tail " + strconv.Itoa(NormalizeTail(tail))
	case "up":
		args += " up -d"
	case "down":
		args += " down"
	case "restart":
		args += " restart"
	}
	cmd, err := composeVerb(b, args)
	if err != nil {
		return "", err
	}
	return withComposeDir(cmd, dir), nil
}

func withComposeDir(cmd, dir string) string {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return cmd
	}
	return "cd " + Quote(dir) + " && " + cmd
}

// ComposeProjectListed reports whether a project name appears in the
// `compose ls` output. The first column of every row is the project name
// (NAME STATUS CONFIG FILES), so the match is on a whole first field: a
// project "web" must not match a row for "web-admin".
func ComposeProjectListed(out, project string) bool {
	project = strings.TrimSpace(project)
	if project == "" {
		return false
	}
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		if fields[0] == project {
			return true
		}
	}
	return false
}

// ParseComposeProjects returns the project names from a `compose ls` output:
// the first column of every data row, header row (NAME ...) skipped. A line
// whose first field is not a valid project name (a banner, a warning) is
// skipped rather than shown as a project.
func ParseComposeProjects(out string) []string {
	var names []string
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) == 0 || strings.EqualFold(f[0], "NAME") {
			continue
		}
		if ValidateComposeProject(f[0]) != nil {
			continue
		}
		names = append(names, f[0])
	}
	return names
}

// ComposePlan is the plan the AI tool, the MCP tool and the CLI show before a
// changing compose verb runs. checked says whether the read-only guard (the
// project list) ran and found says whether the project is listed.
func ComposePlan(action, cmd string, checked, found bool) []string {
	lines := []string{cmd}
	switch strings.ToLower(strings.TrimSpace(action)) {
	case "up":
		lines = append(lines, "后台启动该项目的容器（up -d）；会创建/重建项目自己的容器与网络，不动别的项目")
	case "down":
		lines = append(lines, "停止并移除该项目的容器与网络（down；不带 -v，数据卷不删）")
	case "restart":
		lines = append(lines, "重启该项目的容器（restart）")
	default:
		lines = append(lines, "只读检查：先确认项目存在；执行需要人工审批")
	}
	lines = append(lines, "执行需要人工审批")
	if checked {
		if found {
			lines = append(lines, "只读检查：项目在 compose ls 里存在")
		} else {
			lines = append(lines, "只读检查：compose ls 里没有这个项目")
		}
	}
	return lines
}
