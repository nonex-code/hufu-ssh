package ai

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/go-gocel/gocel/admission"
	"github.com/go-gocel/gocel/extension"

	"github.com/nonex-code/hufu-ssh/internal/container"
	"github.com/nonex-code/hufu-ssh/internal/cronjobs"
	"github.com/nonex-code/hufu-ssh/internal/firewall"
	"github.com/nonex-code/hufu-ssh/internal/ipc"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// wantWriteTools is the complete list of changing tools this batch adds
// (issue #44 phase 2): services (6), timers (5), crontab write, firewall
// write, images (8), container actions (6), resources (7), compose create.
var wantWriteTools = []string{
	"ssh_service_start", "ssh_service_stop", "ssh_service_restart",
	"ssh_service_reload", "ssh_service_enable", "ssh_service_disable",
	"ssh_timer_start", "ssh_timer_stop", "ssh_timer_enable", "ssh_timer_disable",
	"ssh_timer_trigger",
	"ssh_crontab_write",
	"ssh_firewall_write",
	"ssh_image_pull", "ssh_image_build", "ssh_image_prune", "ssh_image_builder_prune",
	"ssh_image_push", "ssh_image_tag", "ssh_image_save", "ssh_image_rm",
	"ssh_container_create", "ssh_container_import", "ssh_container_upgrade",
	"ssh_container_edit", "ssh_container_commit", "ssh_container_export",
	"ssh_container_network_create", "ssh_container_network_rm",
	"ssh_container_volume_create", "ssh_container_volume_rm", "ssh_container_volume_prune",
	"ssh_container_config_create", "ssh_container_config_rm",
	"ssh_compose_create",
}

// writeTool returns one registered callable by name.
func writeTool(t *testing.T, ep ipc.Endpoint, name string) extension.Callable {
	t.Helper()
	for _, c := range MergeTools(nil, ep) {
		if c.Name() == name {
			return c
		}
	}
	t.Fatalf("no registered tool %q", name)
	return nil
}

// dockerAgent answers the backend probe with docker, the calls extra handles,
// and everything else with a zero exit.
func dockerAgent(t *testing.T, extra func(req proto.Request) (proto.Response, bool)) (ipc.Endpoint, func() []proto.Request) {
	t.Helper()
	return containerAgent(t, func(req proto.Request) proto.Response {
		if strings.Join(req.Command, " ") == container.ProbeCommand() {
			return execOK("have:docker\n")
		}
		if extra != nil {
			if resp, ok := extra(req); ok {
				return resp
			}
		}
		return execOK("ok\n")
	})
}

// Every changing tool is registered, declares exec+write effects and says in
// its own words that it changes the host and is dry-run first.
func TestWriteToolsAreRegisteredAndPlanFirst(t *testing.T) {
	registered := map[string]extension.Callable{}
	for _, c := range MergeTools(nil, ipc.Endpoint{}) {
		registered[c.Name()] = c
	}
	for _, name := range wantWriteTools {
		c, ok := registered[name]
		if !ok {
			t.Fatalf("write tool %q is not registered", name)
		}
		hasExec, hasWrite := false, false
		for _, e := range c.Meta().Effects {
			if e == admission.EffectExec {
				hasExec = true
			}
			if e == admission.EffectWrite {
				hasWrite = true
			}
		}
		if !hasExec || !hasWrite {
			t.Errorf("%s effects = %v, want exec+write", name, c.Meta().Effects)
		}
		desc := c.Description()
		if !strings.Contains(desc, "dry-run") || !strings.Contains(desc, "confirm=true") {
			t.Errorf("%s description does not explain dry-run/confirm: %s", name, desc)
		}
		// The gate means confirm+dry_run=false alone does not promise an
		// execution: the description must say so (default ask refuses it).
		if !strings.Contains(desc, "参与程度") || !strings.Contains(desc, "ask") {
			t.Errorf("%s description does not mention the AI participation gate: %s", name, desc)
		}
		props, _ := c.Schema()["properties"].(map[string]any)
		for _, prop := range []string{"confirm", "dry_run"} {
			p, _ := props[prop].(map[string]any)
			pd, _ := p["description"].(string)
			if !strings.Contains(pd, "参与程度") {
				t.Errorf("%s %s property description does not mention the participation gate: %q", name, prop, pd)
			}
		}
		if !strings.Contains(desc, "会修改主机") && !strings.Contains(desc, "会修改主机或镜像仓库") {
			t.Errorf("%s description does not say it changes the host: %s", name, desc)
		}
		if c.Schema()["type"] != "object" {
			t.Errorf("%s has no object schema", name)
		}
	}
}

// call runs one tool with the given JSON arguments and decodes its answer.
func callWrite(t *testing.T, c extension.Callable, args string) (map[string]any, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	text, err := c.Run(ctx, nil, args)
	if err != nil {
		return nil, err
	}
	var out map[string]any
	if jerr := json.Unmarshal([]byte(text), &out); jerr != nil {
		t.Fatalf("%s answer is not JSON: %v (%s)", c.Name(), jerr, text)
	}
	return out, nil
}

// ── services ───────────────────────────────────────────────────────────────

func TestServiceWriteTools(t *testing.T) {
	participation(t, "ask")
	ep, requests := containerAgent(t, func(req proto.Request) proto.Response { return execOK("") })

	// dry run: the exact systemctl line, no request, no approval.
	out, err := callWrite(t, writeTool(t, ep, "ssh_service_restart"), `{"host":"prod","unit":"nginx.service"}`)
	if err != nil {
		t.Fatalf("dry restart: %v", err)
	}
	if out["dry_run"] != true || out["command"] != "systemctl restart 'nginx.service'" {
		t.Fatalf("dry restart = %v", out)
	}
	if len(requests()) != 0 {
		t.Fatalf("a dry run sent requests: %+v", requests())
	}

	// --now only exists on enable/disable: start --now is refused by the
	// builder, and enable --now builds the right line.
	if _, err := callWrite(t, writeTool(t, ep, "ssh_service_start"), `{"host":"prod","unit":"nginx.service","now":true}`); err == nil {
		t.Fatal("start --now was accepted")
	}
	out, err = callWrite(t, writeTool(t, ep, "ssh_service_enable"), `{"host":"prod","unit":"nginx.service","now":true}`)
	if err != nil {
		t.Fatalf("enable --now: %v", err)
	}
	if out["command"] != "systemctl enable --now 'nginx.service'" {
		t.Fatalf("enable --now command = %v", out["command"])
	}

	// invalid unit is refused before anything is sent.
	for _, unit := range []string{"nginx; rm -rf /", "nginx.socket", "", "-evil.service"} {
		if _, err := callWrite(t, writeTool(t, ep, "ssh_service_stop"), `{"host":"prod","unit":"`+unit+`"}`); err == nil {
			t.Errorf("unit %q was accepted", unit)
		}
	}
	if len(requests()) != 0 {
		t.Fatalf("refused calls sent requests: %+v", requests())
	}

	// ask (the default): confirm=true + dry_run=false is refused, and nothing
	// is sent.
	if _, err := callWrite(t, writeTool(t, ep, "ssh_service_restart"),
		`{"host":"prod","unit":"nginx.service","confirm":true,"dry_run":false}`); err == nil || !strings.Contains(err.Error(), "ask") {
		t.Fatalf("ask refusal = %v", err)
	}
	if len(requests()) != 0 {
		t.Fatalf("ask refusal sent requests: %+v", requests())
	}

	// allow: the real run goes out with RequireApproval and the tool label.
	participation(t, "allow")
	out, err = callWrite(t, writeTool(t, ep, "ssh_service_restart"),
		`{"host":"prod","unit":"nginx.service","confirm":true,"dry_run":false}`)
	if err != nil {
		t.Fatalf("real restart: %v", err)
	}
	if out["dry_run"] != false {
		t.Fatalf("real restart = %v", out)
	}
	reqs := requests()
	if len(reqs) != 1 {
		t.Fatalf("real restart sent %d requests", len(reqs))
	}
	req := reqs[0]
	if !req.RequireApproval || req.Tool != "ssh_service_restart" || req.Source != proto.SourceAI ||
		len(req.Command) != 1 || req.Command[0] != "systemctl restart 'nginx.service'" {
		t.Fatalf("real restart request = %+v", req)
	}

	// Hard-coded deny: a critical system service is refused under allow too,
	// and nothing is sent.
	for _, unit := range []string{"sshd.service", "ssh.service", "NetworkManager.service", "firewalld.service", "auditd.service", "systemd-journald.service"} {
		if _, err := callWrite(t, writeTool(t, ep, "ssh_service_stop"),
			`{"host":"prod","unit":"`+unit+`","confirm":true,"dry_run":false}`); err == nil || !strings.Contains(err.Error(), "关键系统服务") {
			t.Errorf("critical unit %q refusal = %v", unit, err)
		}
	}
	if len(requests()) != 1 {
		t.Fatalf("critical refusals sent requests: %+v", requests())
	}
}

func TestServiceWriteGateDeny(t *testing.T) {
	participation(t, "deny")
	ep, requests := containerAgent(t, func(req proto.Request) proto.Response { return execOK("") })
	if _, err := callWrite(t, writeTool(t, ep, "ssh_service_restart"), `{"host":"prod","unit":"nginx.service"}`); err == nil || !strings.Contains(err.Error(), "deny") {
		t.Fatalf("deny refusal (dry run) = %v", err)
	}
	if len(requests()) != 0 {
		t.Fatalf("deny sent requests: %+v", requests())
	}
}

// ── timers ─────────────────────────────────────────────────────────────────

func TestTimerWriteTools(t *testing.T) {
	participation(t, "allow")
	ep, requests := containerAgent(t, func(req proto.Request) proto.Response { return execOK("") })

	out, err := callWrite(t, writeTool(t, ep, "ssh_timer_stop"), `{"host":"prod","unit":"logrotate.timer"}`)
	if err != nil {
		t.Fatalf("dry timer stop: %v", err)
	}
	if out["command"] != "systemctl stop 'logrotate.timer'" || out["dry_run"] != true {
		t.Fatalf("dry timer stop = %v", out)
	}
	// trigger starts the service the timer activates.
	out, err = callWrite(t, writeTool(t, ep, "ssh_timer_trigger"), `{"host":"prod","unit":"logrotate.service"}`)
	if err != nil {
		t.Fatalf("dry trigger: %v", err)
	}
	if out["command"] != "systemctl start 'logrotate.service'" {
		t.Fatalf("trigger command = %v", out["command"])
	}
	if len(requests()) != 0 {
		t.Fatalf("dry timer calls sent requests: %+v", requests())
	}

	if _, err := callWrite(t, writeTool(t, ep, "ssh_timer_start"), `{"host":"prod","unit":"bad unit"}`); err == nil {
		t.Fatal("an invalid timer unit was accepted")
	}
	// Hard-coded deny also covers a timer verb aimed at a critical service.
	if _, err := callWrite(t, writeTool(t, ep, "ssh_timer_trigger"),
		`{"host":"prod","unit":"sshd.service","confirm":true,"dry_run":false}`); err == nil || !strings.Contains(err.Error(), "关键系统服务") {
		t.Fatalf("critical timer trigger = %v", err)
	}
	if len(requests()) != 0 {
		t.Fatalf("refused timer calls sent requests: %+v", requests())
	}

	out, err = callWrite(t, writeTool(t, ep, "ssh_timer_enable"),
		`{"host":"prod","unit":"logrotate.timer","confirm":true,"dry_run":false}`)
	if err != nil {
		t.Fatalf("real timer enable: %v", err)
	}
	if out["dry_run"] != false {
		t.Fatalf("real timer enable = %v", out)
	}
	reqs := requests()
	if len(reqs) != 1 || !reqs[0].RequireApproval || reqs[0].Command[0] != "systemctl enable 'logrotate.timer'" {
		t.Fatalf("real timer request = %+v", reqs)
	}
}

// ── crontab write ──────────────────────────────────────────────────────────

func TestCrontabWriteTool(t *testing.T) {
	participation(t, "ask")
	ep, requests := containerAgent(t, func(req proto.Request) proto.Response { return execOK("") })
	text := "SHELL=/bin/bash\n0 3 * * * /usr/local/bin/backup.sh\n"
	args, _ := json.Marshal(map[string]any{"host": "prod", "content": text})

	out, err := callWrite(t, writeTool(t, ep, "ssh_crontab_write"), string(args))
	if err != nil {
		t.Fatalf("dry crontab write: %v", err)
	}
	if out["dry_run"] != true || out["content"] != text {
		t.Fatalf("dry crontab write = %v", out)
	}
	summary, _ := out["summary"].(map[string]any)
	if summary["lines"] != float64(2) || summary["entries"] != float64(1) || summary["empty"] != false {
		t.Fatalf("crontab summary = %v", summary)
	}
	if out["command"] != cronjobs.WriteCommand(text) {
		t.Fatalf("crontab command is not cronjobs.WriteCommand: %v", out["command"])
	}
	if len(requests()) != 0 {
		t.Fatalf("dry crontab write sent requests: %+v", requests())
	}

	// missing content is a usage error, not an empty crontab.
	if _, err := callWrite(t, writeTool(t, ep, "ssh_crontab_write"), `{"host":"prod"}`); err == nil {
		t.Fatal("missing content was accepted")
	}
	// an explicit empty string means "clear the crontab" and is planned.
	emptyArgs, _ := json.Marshal(map[string]any{"host": "prod", "content": ""})
	out, err = callWrite(t, writeTool(t, ep, "ssh_crontab_write"), string(emptyArgs))
	if err != nil {
		t.Fatalf("clear crontab plan: %v", err)
	}
	if summary, _ := out["summary"].(map[string]any); summary["empty"] != true {
		t.Fatalf("empty plan summary = %v", out["summary"])
	}
	// NUL and oversized content are refused.
	nulArgs, _ := json.Marshal(map[string]any{"host": "prod", "content": "a\x00b"})
	if _, err := callWrite(t, writeTool(t, ep, "ssh_crontab_write"), string(nulArgs)); err == nil {
		t.Fatal("content with NUL was accepted")
	}
	bigArgs, _ := json.Marshal(map[string]any{"host": "prod", "content": strings.Repeat("x", crontabWriteMaxBytes+1)})
	if _, err := callWrite(t, writeTool(t, ep, "ssh_crontab_write"), string(bigArgs)); err == nil {
		t.Fatal("oversized crontab was accepted")
	}

	// ask refuses the real write and sends nothing.
	if _, err := callWrite(t, writeTool(t, ep, "ssh_crontab_write"),
		`{"host":"prod","content":"0 3 * * * /bin/true\n","confirm":true,"dry_run":false}`); err == nil || !strings.Contains(err.Error(), "ask") {
		t.Fatalf("ask refusal = %v", err)
	}
	if len(requests()) != 0 {
		t.Fatalf("ask refusal sent requests: %+v", requests())
	}

	participation(t, "allow")
	out, err = callWrite(t, writeTool(t, ep, "ssh_crontab_write"), string(args))
	if err != nil {
		t.Fatalf("plan under allow: %v", err)
	}
	if out["dry_run"] != true {
		t.Fatalf("a call with no confirm executed: %v", out)
	}
	confirmArgs, _ := json.Marshal(map[string]any{"host": "prod", "content": text, "confirm": true, "dry_run": false})
	if _, err := callWrite(t, writeTool(t, ep, "ssh_crontab_write"), string(confirmArgs)); err != nil {
		t.Fatalf("real crontab write: %v", err)
	}
	reqs := requests()
	if len(reqs) != 1 || !reqs[0].RequireApproval || reqs[0].Command[0] != cronjobs.WriteCommand(text) {
		t.Fatalf("real crontab request = %+v", reqs)
	}
}

// ── firewall write ─────────────────────────────────────────────────────────

func TestFirewallWriteTool(t *testing.T) {
	participation(t, "ask")
	ep, requests := containerAgent(t, func(req proto.Request) proto.Response {
		if req.Command[0] == firewall.ProbeCommand {
			return execOK(firewallUfwProbeFixture)
		}
		return execOK("success\n")
	})

	out, err := callWrite(t, writeTool(t, ep, "ssh_firewall_write"), `{"host":"prod","action":"open","port":"8080"}`)
	if err != nil {
		t.Fatalf("dry firewall open: %v", err)
	}
	if out["dry_run"] != true || out["backend"] != firewall.Ufw || out["command"] != "ufw allow '8080/tcp'" {
		t.Fatalf("dry firewall open = %v", out)
	}
	// The only request of a dry run is the read-only probe.
	reqs := requests()
	if len(reqs) != 1 || reqs[0].RequireApproval || reqs[0].Command[0] != firewall.ProbeCommand {
		t.Fatalf("dry firewall requests = %+v", reqs)
	}

	// firewalld permanent builds both commands; an explicit backend needs no
	// probe.
	out, err = callWrite(t, writeTool(t, ep, "ssh_firewall_write"),
		`{"host":"prod","backend":"firewalld","action":"close","port":"8000-8010","proto":"udp","permanent":true}`)
	if err != nil {
		t.Fatalf("dry firewalld close: %v", err)
	}
	if out["command"] != "firewall-cmd --permanent --remove-port='8000-8010/udp' && firewall-cmd --reload" {
		t.Fatalf("firewalld close command = %v", out["command"])
	}
	if len(requests()) != 1 {
		t.Fatalf("an explicit backend still probed: %+v", requests())
	}

	// nftables and iptables writes are refused by BuildPlan.
	for _, b := range []string{"nftables", "iptables"} {
		if _, err := callWrite(t, writeTool(t, ep, "ssh_firewall_write"),
			`{"host":"prod","backend":"`+b+`","action":"open","port":"8080"}`); err == nil {
			t.Errorf("backend %s accepted a write", b)
		}
	}
	// An invalid port / protocol / action is refused.
	for _, bad := range []string{
		`{"host":"prod","backend":"ufw","action":"open","port":"99999"}`,
		`{"host":"prod","backend":"ufw","action":"open","port":"8080","proto":"icmp"}`,
		`{"host":"prod","backend":"ufw","action":"toggle","port":"8080"}`,
		`{"host":"prod","backend":"ufw","action":"open","port":"80; rm -rf /"}`,
	} {
		if _, err := callWrite(t, writeTool(t, ep, "ssh_firewall_write"), bad); err == nil {
			t.Errorf("bad firewall args accepted: %s", bad)
		}
	}

	// ask refuses the real change before even probing.
	if _, err := callWrite(t, writeTool(t, ep, "ssh_firewall_write"),
		`{"host":"prod","action":"open","port":"8080","confirm":true,"dry_run":false}`); err == nil || !strings.Contains(err.Error(), "ask") {
		t.Fatalf("ask refusal = %v", err)
	}
	if len(requests()) != 1 {
		t.Fatalf("ask refusal sent requests: %+v", requests())
	}

	participation(t, "allow")
	out, err = callWrite(t, writeTool(t, ep, "ssh_firewall_write"),
		`{"host":"prod","action":"open","port":"8080","confirm":true,"dry_run":false}`)
	if err != nil {
		t.Fatalf("real firewall open: %v", err)
	}
	if out["dry_run"] != false {
		t.Fatalf("real firewall open = %v", out)
	}
	reqs = requests()
	if len(reqs) != 3 {
		t.Fatalf("real firewall open requests = %+v", reqs)
	}
	last := reqs[len(reqs)-1]
	if !last.RequireApproval || last.Command[0] != "ufw allow '8080/tcp'" || last.Tool != "ssh_firewall_write" {
		t.Fatalf("real firewall request = %+v", last)
	}
}

// ── images ─────────────────────────────────────────────────────────────────

func TestImageWriteTools(t *testing.T) {
	participation(t, "allow")
	b := container.BackendDocker
	// expected builds the command with the same exported builder the tool
	// uses, so a quoting change in internal/container cannot pass unnoticed.
	expect := func(t *testing.T, f func() (string, error)) string {
		t.Helper()
		s, err := f()
		if err != nil {
			t.Fatalf("builder: %v", err)
		}
		return s
	}
	cases := []struct {
		tool string
		args string
		cmd  func() (string, error)
	}{
		{"ssh_image_pull", `{"host":"prod","backend":"docker","ref":"nginx:1.25"}`,
			func() (string, error) { return container.PullImageCommand(b, "nginx:1.25") }},
		{"ssh_image_build", `{"host":"prod","backend":"docker","tag":"app:dev","context":"/srv/app"}`,
			func() (string, error) { return container.BuildImageCommand(b, "app:dev", "", "/srv/app") }},
		{"ssh_image_prune", `{"host":"prod","backend":"docker","all":true}`,
			func() (string, error) { return container.ImagePruneCommand(b, true) }},
		{"ssh_image_builder_prune", `{"host":"prod","backend":"docker"}`,
			func() (string, error) { return container.BuilderPruneCommand(b) }},
		{"ssh_image_push", `{"host":"prod","backend":"docker","ref":"registry.local/app:1"}`,
			func() (string, error) { return container.PushImageCommand(b, "registry.local/app:1") }},
		{"ssh_image_tag", `{"host":"prod","backend":"docker","source":"app:dev","target":"app:1.0"}`,
			func() (string, error) { return container.TagImageCommand(b, "app:dev", "app:1.0") }},
		{"ssh_image_save", `{"host":"prod","backend":"docker","ref":"app:1.0","path":"/srv/app.tar"}`,
			func() (string, error) { return container.SaveImageCommand(b, "app:1.0", "/srv/app.tar") }},
		{"ssh_image_rm", `{"host":"prod","backend":"docker","ref":"app:1.0","force":true}`,
			func() (string, error) { return container.RemoveImageCommand(b, "app:1.0", true) }},
	}
	for _, c := range cases {
		ep, requests := containerAgent(t, func(req proto.Request) proto.Response { return execOK("ok\n") })
		tool := writeTool(t, ep, c.tool)
		want := expect(t, c.cmd)

		out, err := callWrite(t, tool, c.args)
		if err != nil {
			t.Fatalf("%s dry run: %v", c.tool, err)
		}
		if out["dry_run"] != true || out["command"] != want {
			t.Fatalf("%s dry run = %v, want command %q", c.tool, out, want)
		}
		if len(requests()) != 0 {
			t.Fatalf("%s dry run sent requests: %+v", c.tool, requests())
		}

		// confirm=true AND dry_run=false: exactly one request carrying
		// RequireApproval and the built command.
		var argsMap map[string]any
		if err := json.Unmarshal([]byte(c.args), &argsMap); err != nil {
			t.Fatal(err)
		}
		argsMap["confirm"] = true
		argsMap["dry_run"] = false
		confirmJSON, _ := json.Marshal(argsMap)
		out, err = callWrite(t, tool, string(confirmJSON))
		if err != nil {
			t.Fatalf("%s real run: %v", c.tool, err)
		}
		if out["dry_run"] != false {
			t.Fatalf("%s real run = %v", c.tool, out)
		}
		reqs := requests()
		if len(reqs) != 1 {
			t.Fatalf("%s real run sent %d requests", c.tool, len(reqs))
		}
		if !reqs[0].RequireApproval || reqs[0].Command[0] != want || reqs[0].Tool != c.tool || reqs[0].Source != proto.SourceAI {
			t.Fatalf("%s real request = %+v, want command %q", c.tool, reqs[0], want)
		}
	}

	// confirm without dry_run=false is still a plan (the default is dry-run).
	ep, requests := containerAgent(t, func(req proto.Request) proto.Response { return execOK("ok\n") })
	out, err := callWrite(t, writeTool(t, ep, "ssh_image_pull"), `{"host":"prod","backend":"docker","ref":"nginx:1.25","confirm":true}`)
	if err != nil {
		t.Fatalf("confirm without dry_run=false: %v", err)
	}
	if out["dry_run"] != true || len(requests()) != 0 {
		t.Fatalf("confirm without dry_run=false executed: %v (%+v)", out, requests())
	}

	// An invalid reference is refused with no request at all.
	if _, err := callWrite(t, writeTool(t, ep, "ssh_image_pull"), `{"host":"prod","backend":"docker","ref":"nginx; rm -rf /"}`); err == nil {
		t.Fatal("an invalid image reference was accepted")
	}
	if _, err := callWrite(t, writeTool(t, ep, "ssh_image_save"), `{"host":"prod","backend":"docker","ref":"app:1","path":"-oops"}`); err == nil {
		t.Fatal("a path starting with '-' was accepted")
	}
	if len(requests()) != 0 {
		t.Fatalf("refused image calls sent requests: %+v", requests())
	}
}

// ── container actions ──────────────────────────────────────────────────────

// inspectFixture is a plain nginx container that RebuildSpec can reproduce.
const inspectFixture = `[{
  "Id": "a1b2c3d4e5f6a7b8",
  "Name": "/web",
  "Config": {
    "Image": "nginx:1.25",
    "Env": ["A=1", "PATH=/usr/bin"],
    "Cmd": ["nginx", "-g", "daemon off;"],
    "Entrypoint": ["/docker-entrypoint.sh"],
    "User": "",
    "WorkingDir": "/srv",
    "Labels": {}
  },
  "HostConfig": {
    "PortBindings": {"80/tcp": [{"HostIp": "0.0.0.0", "HostPort": "8080"}]},
    "RestartPolicy": {"Name": "unless-stopped", "MaximumRetryCount": 0},
    "Binds": ["/srv/a:/data"],
    "Mounts": [{"Type": "bind", "Source": "/srv/a", "Target": "/data"}],
    "NetworkMode": "bridge",
    "IpcMode": "private",
    "LogConfig": {"Type": "json-file"},
    "MemorySwap": -1,
    "ShmSize": 67108864
  },
  "Mounts": [
    {"Type": "bind", "Source": "/srv/a", "Destination": "/data", "RW": false}
  ]
}]`

func TestContainerOpsWriteTools(t *testing.T) {
	participation(t, "allow")
	b := container.BackendDocker
	ep, requests := dockerAgent(t, func(req proto.Request) (proto.Response, bool) {
		cmd := strings.Join(req.Command, " ")
		switch {
		case req.Tool == "container_list_guard" || strings.Contains(cmd, "ps -a"):
			return execOK(writeListFixture), true
		case strings.Contains(cmd, " inspect "):
			return execOK(inspectFixture), true
		}
		return proto.Response{}, false
	})

	// create: dry run returns the RunCommand line and the read-only list
	// guard (probe + list, no approval); confirm sends run with approval.
	createArgs := `{"host":"prod","backend":"docker","image":"nginx:1.25","name":"web2","ports":["8080:80"],"env":["A=1"],"volumes":["/srv/a:/data"],"restart":"unless-stopped"}`
	wantCreate, cerr := container.RunCommand(b, container.RunSpec{
		Image: "nginx:1.25", Name: "web2", Ports: []string{"8080:80"}, Env: []string{"A=1"},
		Volumes: []string{"/srv/a:/data"}, Restart: "unless-stopped",
	})
	if cerr != nil {
		t.Fatalf("RunCommand: %v", cerr)
	}
	out, err := callWrite(t, writeTool(t, ep, "ssh_container_create"), createArgs)
	if err != nil {
		t.Fatalf("dry create: %v", err)
	}
	if out["dry_run"] != true || out["command"] != wantCreate || out["found"] != false {
		t.Fatalf("dry create = %v", out)
	}
	for _, r := range requests() {
		if r.RequireApproval {
			t.Fatalf("the create plan asked for approval: %+v", r)
		}
		if strings.Contains(r.Command[0], " run -d ") {
			t.Fatalf("the create plan sent the run command: %+v", r)
		}
	}
	before := len(requests())
	var createMap map[string]any
	_ = json.Unmarshal([]byte(createArgs), &createMap)
	createMap["confirm"] = true
	createMap["dry_run"] = false
	confirmCreate, _ := json.Marshal(createMap)
	if _, err := callWrite(t, writeTool(t, ep, "ssh_container_create"), string(confirmCreate)); err != nil {
		t.Fatalf("real create: %v", err)
	}
	reqs := requests()[before:]
	if len(reqs) == 0 {
		t.Fatal("real create sent nothing")
	}
	lastReq := reqs[len(reqs)-1]
	if !lastReq.RequireApproval || lastReq.Command[0] != wantCreate {
		t.Fatalf("real create request = %+v, want %q", lastReq, wantCreate)
	}

	// import / commit / export: built by internal/container, plan then run.
	for _, c := range []struct {
		tool string
		args string
		cmd  func() (string, error)
	}{
		{"ssh_container_import", `{"host":"prod","backend":"docker","path":"/srv/rootfs.tar","name":"rootfs1"}`,
			func() (string, error) { return container.ImportCommand(b, "/srv/rootfs.tar", "rootfs1") }},
		{"ssh_container_commit", `{"host":"prod","backend":"docker","name":"web","tag":"registry.local/web:snap1"}`,
			func() (string, error) { return container.CommitCommand(b, "web", "registry.local/web:snap1") }},
		{"ssh_container_export", `{"host":"prod","backend":"docker","name":"web","path":"/srv/web.tar"}`,
			func() (string, error) { return container.ExportCommand(b, "web", "/srv/web.tar") }},
	} {
		want, werr := c.cmd()
		if werr != nil {
			t.Fatalf("%s builder: %v", c.tool, werr)
		}
		epX, reqX := dockerAgent(t, nil)
		tool := writeTool(t, epX, c.tool)
		out, err := callWrite(t, tool, c.args)
		if err != nil {
			t.Fatalf("%s dry: %v", c.tool, err)
		}
		if out["dry_run"] != true || out["command"] != want || len(reqX()) != 0 {
			t.Fatalf("%s dry = %v (%+v)", c.tool, out, reqX())
		}
		var m map[string]any
		_ = json.Unmarshal([]byte(c.args), &m)
		m["confirm"] = true
		m["dry_run"] = false
		cj, _ := json.Marshal(m)
		if _, err := callWrite(t, tool, string(cj)); err != nil {
			t.Fatalf("%s real: %v", c.tool, err)
		}
		rs := reqX()
		if len(rs) != 1 || !rs[0].RequireApproval || rs[0].Command[0] != want {
			t.Fatalf("%s real request = %+v", c.tool, rs)
		}
	}

	// edit: update + rename combined; at least one field is required.
	wantUpdate, _ := container.UpdateCommand(b, "web", container.UpdateSpec{Restart: "always", CPUs: "1.5"})
	wantRename, _ := container.RenameCommand(b, "web", "web-old")
	out, err = callWrite(t, writeTool(t, ep, "ssh_container_edit"),
		`{"host":"prod","backend":"docker","name":"web","restart":"always","cpus":"1.5","new_name":"web-old"}`)
	if err != nil {
		t.Fatalf("dry edit: %v", err)
	}
	if out["command"] != wantUpdate+" && "+wantRename {
		t.Fatalf("edit command = %v", out["command"])
	}
	if _, err := callWrite(t, writeTool(t, ep, "ssh_container_edit"), `{"host":"prod","backend":"docker","name":"web"}`); err == nil {
		t.Fatal("edit with nothing to change was accepted")
	}

	// upgrade: the dry run inspects (read-only, no approval) and shows the
	// rebuild plan; the confirm call inspects and then sends the built
	// UpgradeCommand with RequireApproval.
	ins, perr := container.ParseInspect(inspectFixture)
	if perr != nil {
		t.Fatalf("ParseInspect: %v", perr)
	}
	wantUpgrade, uerr := container.UpgradeCommand(b, ins)
	if uerr != nil {
		t.Fatalf("UpgradeCommand: %v", uerr)
	}
	epU, reqU := dockerAgent(t, func(req proto.Request) (proto.Response, bool) {
		if strings.Contains(strings.Join(req.Command, " "), " inspect ") {
			return execOK(inspectFixture), true
		}
		return proto.Response{}, false
	})
	out, err = callWrite(t, writeTool(t, epU, "ssh_container_upgrade"), `{"host":"prod","backend":"docker","name":"web"}`)
	if err != nil {
		t.Fatalf("dry upgrade: %v", err)
	}
	if out["dry_run"] != true || out["command"] != wantUpgrade {
		t.Fatalf("dry upgrade = %v", out)
	}
	if plan, _ := out["plan"].([]any); len(plan) == 0 {
		t.Fatalf("dry upgrade has no plan: %v", out)
	}
	rs := reqU()
	if len(rs) != 1 || !strings.Contains(rs[0].Command[0], " inspect ") || rs[0].RequireApproval {
		t.Fatalf("dry upgrade requests = %+v", rs)
	}
	if _, err := callWrite(t, writeTool(t, epU, "ssh_container_upgrade"),
		`{"host":"prod","backend":"docker","name":"web","confirm":true,"dry_run":false}`); err != nil {
		t.Fatalf("real upgrade: %v", err)
	}
	rs = reqU()
	if len(rs) != 3 {
		t.Fatalf("real upgrade requests = %+v (want dry inspect, guard inspect and the write)", rs)
	}
	if rs[0].RequireApproval || rs[1].RequireApproval {
		t.Fatalf("the upgrade guard asked for approval: %+v", rs[:2])
	}
	if !rs[2].RequireApproval || rs[2].Command[0] != wantUpgrade {
		t.Fatalf("real upgrade request = %+v", rs[2])
	}

	// upgrade refuses a container RebuildSpec cannot reproduce (privileged).
	priv := strings.Replace(inspectFixture, `"LogConfig": {"Type": "json-file"},`, `"LogConfig": {"Type": "json-file"}, "Privileged": true,`, 1)
	epP, _ := dockerAgent(t, func(req proto.Request) (proto.Response, bool) {
		if strings.Contains(strings.Join(req.Command, " "), " inspect ") {
			return execOK(priv), true
		}
		return proto.Response{}, false
	})
	if _, err := callWrite(t, writeTool(t, epP, "ssh_container_upgrade"), `{"host":"prod","backend":"docker","name":"web"}`); err == nil {
		t.Fatal("upgrade of a container RebuildSpec refuses was accepted")
	}

	// invalid arguments are refused before any request.
	for _, bad := range []string{
		`{"host":"prod","backend":"docker","image":"bad image"}`,
		`{"host":"prod","backend":"docker","image":"nginx:1.25","ports":["oops"]}`,
		`{"host":"prod","backend":"docker","image":"nginx:1.25","name":"-bad"}`,
	} {
		if _, err := callWrite(t, writeTool(t, ep, "ssh_container_create"), bad); err == nil {
			t.Errorf("invalid create args accepted: %s", bad)
		}
	}
}

// ── resources ──────────────────────────────────────────────────────────────

func TestResourceWriteTools(t *testing.T) {
	participation(t, "allow")
	b := container.BackendDocker
	cases := []struct {
		tool string
		args string
		cmd  func() (string, error)
	}{
		{"ssh_container_network_create", `{"host":"prod","backend":"docker","name":"appnet","driver":"bridge","subnet":"172.30.0.0/16"}`,
			func() (string, error) { return container.NetworkCreateCommand(b, "appnet", "bridge", "172.30.0.0/16") }},
		{"ssh_container_network_rm", `{"host":"prod","backend":"docker","name":"appnet"}`,
			func() (string, error) { return container.NetworkRemoveCommand(b, "appnet") }},
		{"ssh_container_volume_create", `{"host":"prod","backend":"docker","name":"appdata","driver":"local"}`,
			func() (string, error) { return container.VolumeCreateCommand(b, "appdata", "local") }},
		{"ssh_container_volume_rm", `{"host":"prod","backend":"docker","name":"appdata"}`,
			func() (string, error) { return container.VolumeRemoveCommand(b, "appdata") }},
		{"ssh_container_volume_prune", `{"host":"prod","backend":"docker"}`,
			func() (string, error) { return container.VolumePruneCommand(b) }},
		{"ssh_container_config_create", `{"host":"prod","backend":"docker","name":"appcfg","path":"/srv/app.conf"}`,
			func() (string, error) { return container.ConfigCreateCommand(b, "appcfg", "/srv/app.conf") }},
		{"ssh_container_config_rm", `{"host":"prod","backend":"docker","name":"appcfg"}`,
			func() (string, error) { return container.ConfigRemoveCommand(b, "appcfg") }},
	}
	for _, c := range cases {
		ep, requests := containerAgent(t, func(req proto.Request) proto.Response { return execOK("ok\n") })
		tool := writeTool(t, ep, c.tool)
		want, werr := c.cmd()
		if werr != nil {
			t.Fatalf("%s builder: %v", c.tool, werr)
		}
		out, err := callWrite(t, tool, c.args)
		if err != nil {
			t.Fatalf("%s dry: %v", c.tool, err)
		}
		if out["dry_run"] != true || out["command"] != want || len(requests()) != 0 {
			t.Fatalf("%s dry = %v (%+v), want command %q", c.tool, out, requests(), want)
		}
		var m map[string]any
		_ = json.Unmarshal([]byte(c.args), &m)
		m["confirm"] = true
		m["dry_run"] = false
		cj, _ := json.Marshal(m)
		if _, err := callWrite(t, tool, string(cj)); err != nil {
			t.Fatalf("%s real: %v", c.tool, err)
		}
		rs := requests()
		if len(rs) != 1 || !rs[0].RequireApproval || rs[0].Command[0] != want {
			t.Fatalf("%s real request = %+v", c.tool, rs)
		}
	}

	// An invalid resource name or subnet is refused.
	ep, requests := dockerAgent(t, nil)
	for _, bad := range []string{
		`{"host":"prod","backend":"docker","name":"bad name"}`,
		`{"host":"prod","backend":"docker","name":"-bad"}`,
		`{"host":"prod","backend":"docker","name":"ok","subnet":"not-a-cidr"}`,
	} {
		if _, err := callWrite(t, writeTool(t, ep, "ssh_container_network_create"), bad); err == nil {
			t.Errorf("invalid resource args accepted: %s", bad)
		}
	}
	if len(requests()) != 0 {
		t.Fatalf("refused resource calls sent requests: %+v", requests())
	}
	// config commands are docker-only: podman is refused by the builder.
	if _, err := callWrite(t, writeTool(t, ep, "ssh_container_config_create"),
		`{"host":"prod","backend":"podman","name":"appcfg","path":"/srv/app.conf"}`); err == nil {
		t.Fatal("podman accepted a config create")
	}
}

// ── compose create ─────────────────────────────────────────────────────────

func TestComposeCreateTool(t *testing.T) {
	participation(t, "allow")
	b := container.BackendDocker
	content := "services:\n  web:\n    image: nginx:1.25\n"
	args := `{"host":"prod","backend":"docker","project":"web","dir":"/srv/web","content":` +
		mustJSON(content) + `}`
	want, werr := container.ComposeCreateCommand(b, "web", "/srv/web", content, true)
	if werr != nil {
		t.Fatalf("ComposeCreateCommand: %v", werr)
	}

	ep, requests := containerAgent(t, func(req proto.Request) proto.Response {
		if strings.Contains(strings.Join(req.Command, " "), "compose") && strings.Contains(strings.Join(req.Command, " "), " ls") {
			return execOK(`NAME   STATUS   CONFIG FILES`)
		}
		return execOK("ok\n")
	})
	out, err := callWrite(t, writeTool(t, ep, "ssh_compose_create"), args)
	if err != nil {
		t.Fatalf("dry compose create: %v", err)
	}
	if out["dry_run"] != true || out["command"] != want || out["path"] != "/srv/web/"+container.ComposeFileName {
		t.Fatalf("dry compose create = %v", out)
	}
	rs := requests()
	if len(rs) != 1 || rs[0].RequireApproval {
		t.Fatalf("dry compose create requests = %+v (want the read-only compose ls guard only)", rs)
	}

	// start=false plans the write only.
	out, err = callWrite(t, writeTool(t, ep, "ssh_compose_create"), `{"host":"prod","backend":"docker","project":"web","dir":"/srv/web","content":`+mustJSON(content)+`,"start":false}`)
	if err != nil {
		t.Fatalf("dry compose create start=false: %v", err)
	}
	wantWriteOnly, _ := container.ComposeCreateCommand(b, "web", "/srv/web", content, false)
	if out["command"] != wantWriteOnly || out["start"] != false {
		t.Fatalf("start=false plan = %v", out)
	}

	// confirm sends the whole line with RequireApproval.
	before := len(requests())
	if _, err := callWrite(t, writeTool(t, ep, "ssh_compose_create"),
		`{"host":"prod","backend":"docker","project":"web","dir":"/srv/web","content":`+mustJSON(content)+`,"confirm":true,"dry_run":false}`); err != nil {
		t.Fatalf("real compose create: %v", err)
	}
	rs = requests()[before:]
	if len(rs) != 2 {
		t.Fatalf("real compose create requests = %+v", rs)
	}
	last := rs[len(rs)-1]
	if !last.RequireApproval || last.Command[0] != want || last.Tool != "ssh_compose_create" {
		t.Fatalf("real compose create request = %+v", last)
	}

	// invalid project / dir / content are refused with no request.
	before = len(requests())
	for _, bad := range []string{
		`{"host":"prod","backend":"docker","project":"Bad Name","dir":"/srv/web","content":"a: b"}`,
		`{"host":"prod","backend":"docker","project":"web","dir":"","content":"a: b"}`,
		`{"host":"prod","backend":"docker","project":"web","dir":"/srv/web","content":""}`,
	} {
		if _, err := callWrite(t, writeTool(t, ep, "ssh_compose_create"), bad); err == nil {
			t.Errorf("invalid compose args accepted: %s", bad)
		}
	}
	if len(requests()) != before {
		t.Fatalf("refused compose calls sent requests: %+v", requests()[before:])
	}
}

// mustJSON quotes a string as JSON.
func mustJSON(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
