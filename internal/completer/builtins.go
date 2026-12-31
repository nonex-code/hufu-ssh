package completer

import (
	"strings"
	"unicode/utf8"
)

// builtinCommands is the short table of commands an operator types on a server
// all day: what a host with no history of its own (a brand new host, a fresh
// install, a shell the user has never driven from hufu-ssh) can still be
// completed with. It is a hint and nothing else: a built-in never becomes a
// record, never enters TopKeys, is never written to disk, and sorts behind
// every candidate that came from real use (see builtinCandidates).
//
// The order is how often the commands are typed, the only thing that breaks a
// tie between two built-ins of the same prefix ("ta" offers tar before tail).
// No entry is the beginning of another one: a shorter name must not drag a
// longer one along behind the prefix the user already typed in full.
var builtinCommands = []string{
	// Files and directories.
	"cd", "ls", "pwd", "cp", "mv", "rm", "mkdir", "touch", "ln", "find",
	"chmod", "chown", "stat", "du", "df", "tree", "rsync", "tar", "zip",
	"unzip", "gzip", "md5sum", "sha256sum",
	// Looking at files.
	"cat", "less", "head", "tail", "grep", "sed", "awk", "sort", "uniq",
	"wc", "diff", "tee", "cut", "xargs", "vim", "nano",
	// Machines.
	"ssh", "scp", "curl", "wget", "ping", "nc", "dig", "nslookup", "ip",
	"netstat", "openssl", "telnet",
	// Processes, users, services.
	"ps", "top", "htop", "kill", "free", "uptime", "uname",
	"whoami", "id", "sudo", "crontab", "systemctl", "journalctl",
	"service", "mount", "umount", "watch", "nohup", "screen", "tmux",
	// The shell itself.
	"echo", "env", "export", "source", "alias", "history", "date", "sleep",
	// Packages and development.
	"apt", "dpkg", "yum", "dnf", "rpm", "pip", "make", "go", "git",
	"node", "npm", "python3", "java",
	// Containers and clusters.
	"docker", "kubectl", "helm",
	// The commands the window itself carries (termcmd) are commands too.
	"mdview", "xup", "xdn",
}

// builtinMinRunes is how much of a command word has to be typed before the
// built-in table answers. One character would list half the table and the bar
// only holds eight rows: after one character the user's own records and the
// shell's history still answer, exactly as before.
const builtinMinRunes = 2

// builtinPrefix returns the built-in command names that begin with the typed
// command word, in table order. An empty answer means the prefix is no command
// word at all: it carries a space (an argument list is being typed, and there
// the command name is no completion any more) or it is too short.
func builtinPrefix(prefix string) []string {
	if strings.ContainsAny(prefix, " \t") || utf8.RuneCountInString(prefix) < builtinMinRunes {
		return nil
	}
	var out []string
	for _, name := range builtinCommands {
		if name != prefix && strings.HasPrefix(name, prefix) {
			out = append(out, name)
		}
	}
	return out
}

// builtinCandidates appends the built-in command names that begin with the
// typed command word behind the candidates real history produced. They only
// take the room the bar has left, so a record of the user's own (or the
// shell's own history, or another host open in this window) always stands in
// front of them; and a command word the history already answers for is not
// offered twice as a bare name beside its own lines.
//
// The insert is the rest of the command name alone: a completion writes one
// command.
func builtinCandidates(out []Candidate, prefix string, hidden map[string]bool) []Candidate {
	if len(out) >= maxCandidates {
		return out
	}
	names := builtinPrefix(prefix)
	if len(names) == 0 {
		return out
	}
	// The command words the history already covers: "kub" with a record of
	// `kubectl get pods` is answered by that line, not by a bare "kubectl".
	covered := make(map[string]bool, len(out))
	for _, c := range out {
		covered[strings.ToLower(firstWord(c.Text))] = true
	}
	for _, name := range names {
		if len(out) >= maxCandidates {
			break
		}
		low := strings.ToLower(name)
		if hidden[low] || covered[low] {
			continue
		}
		covered[low] = true
		out = append(out, Candidate{
			Text:   name,
			Insert: name[len(prefix):],
			Source: SourceBuiltin,
		})
	}
	return out
}
