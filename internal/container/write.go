package container

import (
	"fmt"
	"regexp"
	"strings"
)

// WriteActions are the four changing actions M2 exposes, in the order the CLI
// documents them. Nothing else is accepted: no force-remove, no kill, no
// prune, no pull — the surface stays as small as plan-12 §4.2 drew it.
var WriteActions = []string{"start", "stop", "restart", "rm"}

// refRe is the only shape a changing command accepts for a container name or
// id. A leading dash is refused (it would parse as a flag), and so is every
// shell metacharacter: Quote still wraps the value, but validation refuses it
// before the command is even built, so a write can never be pointed at
// something that is not a container reference.
var refRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]*$`)

// ValidateRef checks a container name or id before a changing command uses it.
func ValidateRef(ref string) error {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return fmt.Errorf("container: a container name or id is required")
	}
	if len(ref) > 255 {
		return fmt.Errorf("container: refusing a %d character container reference", len(ref))
	}
	if !refRe.MatchString(ref) {
		return fmt.Errorf("container: refusing %q: a container name or id is letters, digits, '_', '.', '-' and cannot start with '-'", ref)
	}
	return nil
}

// WriteCommand builds one changing command: <runtime> start|stop|restart|rm
// '<ref>'. rm deliberately carries no -f: a running container is refused by
// the runtime, so deleting one is always stop-then-rm, never one silent call.
func WriteCommand(b Backend, action, ref string) (string, error) {
	exe, err := commandExe(b)
	if err != nil {
		return "", err
	}
	action = strings.ToLower(strings.TrimSpace(action))
	switch action {
	case "start", "stop", "restart", "rm":
	default:
		return "", fmt.Errorf("container: unknown action %q (want start, stop, restart or rm)", action)
	}
	ref = strings.TrimSpace(ref)
	if err := ValidateRef(ref); err != nil {
		return "", err
	}
	return exe + " " + action + " " + Quote(ref), nil
}

// StartCommand, StopCommand, RestartCommand and RemoveCommand are the four
// named forms; each is WriteCommand with the action fixed.
func StartCommand(b Backend, ref string) (string, error)   { return WriteCommand(b, "start", ref) }
func StopCommand(b Backend, ref string) (string, error)    { return WriteCommand(b, "stop", ref) }
func RestartCommand(b Backend, ref string) (string, error) { return WriteCommand(b, "restart", ref) }
func RemoveCommand(b Backend, ref string) (string, error)  { return WriteCommand(b, "rm", ref) }

// WritePlan is the plan the AI tool, the MCP tool and the CLI show before a
// changing command runs. The words live here so the three front ends cannot
// describe the same action differently. checked says whether the read-only
// guard ran, and target is what it found (the zero value when found is false).
func WritePlan(action, cmd string, checked, found bool, target Container) []string {
	lines := []string{cmd}
	switch strings.ToLower(strings.TrimSpace(action)) {
	case "rm":
		lines = append(lines, "不带 -f：运行中的容器会被运行时拒绝，需要先 stop")
	default:
		lines = append(lines, "只读检查：先确认容器存在并回报当前状态；执行需要人工审批")
	}
	if !checked {
		return lines
	}
	if !found {
		lines = append(lines, "只读检查没有找到这个名字的容器")
		return lines
	}
	line := "当前状态: " + target.State
	if strings.TrimSpace(target.Status) != "" {
		line += " (" + target.Status + ")"
	}
	return append(lines, line)
}

// Find looks a container up by exact name first, then by id prefix (a short
// id works the way it does in the docker CLI). It is what the read-only guard
// of a write action uses to answer "does this container exist, and what state
// is it in".
func Find(list []Container, ref string) (Container, bool) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return Container{}, false
	}
	for _, c := range list {
		if c.Name == ref {
			return c, true
		}
	}
	if len(ref) < 4 {
		// A one to three character prefix matches half the host; refuse to
		// guess instead of acting on the wrong container.
		return Container{}, false
	}
	for _, c := range list {
		if strings.HasPrefix(c.ID, ref) {
			return c, true
		}
	}
	return Container{}, false
}
