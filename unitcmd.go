package main

// "hufu-ssh server --print-unit systemd|launchd|windows": print the service
// definition for the server form. It only prints — writing the file, enabling
// the unit and storing the master passphrase are the operator's steps, shown
// in the comments the output carries.

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/nonex-code/hufu-ssh/internal/agent"
)

// unitSpec is everything the three templates need. The endpoint is the raw
// --endpoint value (unix socket path, pipe name or tls://host:port).
type unitSpec struct {
	Binary   string
	Vault    string
	Endpoint string
	DataDir  string
	LogPath  string
}

// unitText renders the service definition of one platform.
func unitText(kind string, spec unitSpec) (string, error) {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "systemd":
		return renderSystemd(spec), nil
	case "launchd":
		return renderLaunchd(spec), nil
	case "windows":
		return renderWindows(spec), nil
	default:
		return "", fmt.Errorf("unknown unit kind %q (want systemd, launchd or windows)", kind)
	}
}

// printUnitFlags is the whole flag surface of "server --print-unit".
var printUnitFlags = map[string]bool{"print-unit": true, "vault": true, "endpoint": true}

// printUnitSpec parses the --print-unit command line into the kind and the
// paths the template needs. Nothing is created or written.
func printUnitSpec(args []string) (string, unitSpec, error) {
	f, err := parseFlags(args, printUnitFlags)
	if err != nil {
		return "", unitSpec{}, err
	}
	if len(f.pos) > 0 {
		return "", unitSpec{}, fmt.Errorf("unexpected argument %q", f.pos[0])
	}
	kind := f.str("print-unit", "")
	vp, err := agent.DefaultVaultPath(f.str("vault", ""))
	if err != nil {
		return "", unitSpec{}, err
	}
	ep, err := endpointFor(f)
	if err != nil {
		return "", unitSpec{}, err
	}
	return kind, unitSpec{
		Binary:   selfPath(),
		Vault:    vp,
		Endpoint: ep.Addr,
		DataDir:  filepath.Dir(vp),
		LogPath:  filepath.Join(filepath.Dir(vp), "serve.log"),
	}, nil
}

// cmdServerPrintUnit implements "server --print-unit KIND". It writes the
// definition to stdout and creates nothing on disk.
func cmdServerPrintUnit(args []string) int {
	kind, us, err := printUnitSpec(args)
	if err != nil {
		fatalf("%v", err)
	}
	text, err := unitText(kind, us)
	if err != nil {
		fatalf("%v", err)
	}
	if _, err := os.Stdout.WriteString(text); err != nil {
		fatalf("write unit: %v", err)
	}
	return 0
}

// selfPath is this executable's absolute path, as the unit must name it (a
// service manager does not inherit the shell's PATH).
func selfPath() string {
	exe, err := os.Executable()
	if err != nil {
		return "hufu-ssh"
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	if abs, err := filepath.Abs(exe); err == nil {
		return abs
	}
	return exe
}

func renderSystemd(s unitSpec) string {
	var b strings.Builder
	b.WriteString("# hufu-ssh serve — systemd user unit.\n")
	b.WriteString("# Install as the user who owns the vault:\n")
	b.WriteString("#   hufu-ssh server --print-unit systemd > ~/.config/systemd/user/hufu-ssh.service\n")
	b.WriteString("#   systemctl --user daemon-reload && systemctl --user enable --now hufu-ssh.service\n")
	b.WriteString("#   loginctl enable-linger \"$USER\"   # keep it running without a login session\n")
	b.WriteString("#\n")
	b.WriteString("# The master passphrase is never written in this file: hufu-ssh serve reads\n")
	b.WriteString("# it from the environment (HUFU_MASTER_PASSWORD) — put it in a file only you can read\n")
	b.WriteString("# (chmod 600) and point EnvironmentFile at it.\n\n")
	b.WriteString("[Unit]\n")
	b.WriteString("Description=hufu-ssh server (credential holder)\n")
	b.WriteString("After=network-online.target\nWants=network-online.target\n\n")
	b.WriteString("[Service]\n")
	b.WriteString("Type=simple\n")
	fmt.Fprintf(&b, "ExecStart=%s serve --vault %s --endpoint %s --no-idle-lock\n", s.Binary, s.Vault, s.Endpoint)
	b.WriteString("Restart=on-failure\nRestartSec=3\n")
	fmt.Fprintf(&b, "StandardOutput=append:%s\nStandardError=append:%s\n", s.LogPath, s.LogPath)
	b.WriteString("# EnvironmentFile=%h/.hufu-ssh/serve.env\n\n")
	b.WriteString("[Install]\nWantedBy=default.target\n")
	return b.String()
}

func renderLaunchd(s unitSpec) string {
	esc := xmlEscape
	var b strings.Builder
	b.WriteString("<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n")
	b.WriteString("<!DOCTYPE plist PUBLIC \"-//Apple//DTD PLIST 1.0//EN\" \"http://www.apple.com/DTDs/PropertyList-1.0.dtd\">\n")
	b.WriteString("<!-- hufu-ssh serve — LaunchAgent for the user who owns the vault.\n")
	b.WriteString("     Install:\n")
	b.WriteString("       hufu-ssh server --print-unit launchd > ~/Library/LaunchAgents/dev.hufu-ssh.serve.plist\n")
	b.WriteString("       launchctl load -w ~/Library/LaunchAgents/dev.hufu-ssh.serve.plist\n")
	b.WriteString("     The master passphrase is never written here: hufu-ssh serve reads it from\n")
	b.WriteString("     the environment (HUFU_MASTER_PASSWORD), e.g. through launchctl setenv. -->\n")
	b.WriteString("<plist version=\"1.0\">\n<dict>\n")
	b.WriteString("\t<key>Label</key>\n\t<string>dev.hufu-ssh.serve</string>\n")
	b.WriteString("\t<key>ProgramArguments</key>\n\t<array>\n")
	for _, a := range []string{s.Binary, "serve", "--vault", s.Vault, "--endpoint", s.Endpoint, "--no-idle-lock"} {
		fmt.Fprintf(&b, "\t\t<string>%s</string>\n", esc(a))
	}
	b.WriteString("\t</array>\n")
	b.WriteString("\t<key>RunAtLoad</key>\n\t<true/>\n")
	b.WriteString("\t<key>KeepAlive</key>\n\t<dict>\n\t\t<key>SuccessfulExit</key>\n\t\t<false/>\n\t</dict>\n")
	fmt.Fprintf(&b, "\t<key>StandardOutPath</key>\n\t<string>%s</string>\n", esc(s.LogPath))
	fmt.Fprintf(&b, "\t<key>StandardErrorPath</key>\n\t<string>%s</string>\n", esc(s.LogPath))
	b.WriteString("</dict>\n</plist>\n")
	return b.String()
}

func renderWindows(s unitSpec) string {
	var b strings.Builder
	b.WriteString("rem hufu-ssh serve on Windows — a scheduled task, not a service.\n")
	b.WriteString("rem hufu-ssh is not an SCM service binary; run it as a task under the\n")
	b.WriteString("rem account that owns the vault, or wrap it with nssm/winsw if you need a\n")
	b.WriteString("rem real service. The master passphrase is never written here: store it\n")
	b.WriteString("rem once in the environment (setx HUFU_MASTER_PASSWORD …), which the task\n")
	b.WriteString("rem inherits for that account.\n\n")
	fmt.Fprintf(&b, "schtasks /Create /TN \"hufu-ssh serve\" /SC ONLOGON /RL HIGHEST /TR \"\\\"%s\\\" serve --vault \\\"%s\\\" --endpoint \\\"%s\\\" --no-idle-lock\"\n",
		s.Binary, s.Vault, s.Endpoint)
	b.WriteString("rem start it now:  schtasks /Run /TN \"hufu-ssh serve\"\n")
	b.WriteString("rem remove it:     schtasks /Delete /TN \"hufu-ssh serve\" /F\n")
	b.WriteString("rem\n")
	b.WriteString("rem nssm (optional, real Windows service):\n")
	fmt.Fprintf(&b, "rem   nssm install hufu-ssh \"%s\" serve --vault \"%s\" --endpoint \"%s\" --no-idle-lock\n", s.Binary, s.Vault, s.Endpoint)
	fmt.Fprintf(&b, "rem   rem the task log is %s; nssm keeps its own\n", s.LogPath)
	return b.String()
}

// xmlEscape escapes the five XML entities in an attribute or text node.
func xmlEscape(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", "\"", "&quot;", "'", "&apos;")
	return r.Replace(s)
}
