package opstools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/nonex-code/hufu-ssh/internal/container"
	"github.com/nonex-code/hufu-ssh/internal/cronjobs"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

func writeValue(t *testing.T, res Result) map[string]any {
	t.Helper()
	if res.IsError {
		t.Fatalf("unexpected error result: %s", res.ErrText)
	}
	v, ok := res.Value.(map[string]any)
	if !ok {
		t.Fatalf("result value is %T, want map", res.Value)
	}
	return v
}

// Every shared operation has one description and one schema here, and both
// faces hand them out verbatim: a changing one says it is dry-run first and
// names the AI participation gate; a remote one says it changes the host.
func TestWriteOpsCatalog(t *testing.T) {
	names := WriteNames()
	if len(names) != 57 {
		t.Fatalf("WriteNames has %d operations, want 57 (35 remote + 5 script + 4 cluster + 4 misc + 9 catalogue)", len(names))
	}
	seen := map[string]bool{}
	for _, n := range names {
		if seen[n] {
			t.Fatalf("duplicate operation %q", n)
		}
		seen[n] = true
		if !KnownWrite(n) {
			t.Fatalf("%s is listed but KnownWrite says no", n)
		}
		desc, schema, ok := WriteSpec(n)
		if !ok {
			t.Fatalf("no spec for %q", n)
		}
		if schema["type"] != "object" {
			t.Errorf("%s schema type = %v", n, schema["type"])
		}
		if !WriteChanges(n) {
			continue
		}
		if strings.Contains(desc, "参与程度") == false {
			t.Errorf("%s description does not mention the participation gate", n)
		}
		if !strings.Contains(desc, "dry-run") || !strings.Contains(desc, "confirm=true") {
			t.Errorf("%s description does not explain dry-run/confirm", n)
		}
		if WriteExec(n) && !strings.Contains(desc, "会修改主机") && !strings.Contains(desc, "会写入本机文件") && !strings.Contains(desc, "会删除本机文件") {
			t.Errorf("%s description does not say it changes the host", n)
		}
		props, _ := schema["properties"].(map[string]any)
		for _, p := range []string{"confirm", "dry_run"} {
			pm, _ := props[p].(map[string]any)
			pd, _ := pm["description"].(string)
			if !strings.Contains(pd, "参与程度") {
				t.Errorf("%s %s property description does not mention the gate: %q", n, p, pd)
			}
		}
	}
	if known, _, ok := WriteSpec("ssh_not_a_write_op"); ok || known != "" {
		t.Fatal("WriteSpec accepted an unknown operation")
	}
	if r := WriteOp(context.Background(), Deps{}, "ssh_not_a_write_op", json.RawMessage(`{}`)); !r.IsError {
		t.Fatal("WriteOp accepted an unknown operation")
	}
}

// A call without confirm=true and dry_run=false builds the exact command (from
// the same exported builder the window uses) and sends nothing; under ask a
// real run is refused before anything is sent; under allow it goes out as an
// OpExec carrying RequireApproval and the tool label.
func TestWriteOpPlanFirstAndGate(t *testing.T) {
	installParticipation(t, "ask")
	ft := &fakeTransport{}
	d := ft.deps()

	res := WriteOp(context.Background(), d, "ssh_service_restart",
		json.RawMessage(`{"host":"prod","unit":"nginx.service"}`))
	v := writeValue(t, res)
	if v["dry_run"] != true || v["command"] != "systemctl restart 'nginx.service'" {
		t.Fatalf("dry restart = %v", v)
	}
	if v["approval_required"] != true || v["tool"] != "ssh_service_restart" {
		t.Fatalf("dry restart lost its plan fields: %v", v)
	}
	if len(ft.reqs) != 0 {
		t.Fatalf("a dry run sent requests: %+v", ft.reqs)
	}

	// ask (the default): confirm=true + dry_run=false is refused, and nothing
	// is sent.
	res = WriteOp(context.Background(), d, "ssh_service_restart",
		json.RawMessage(`{"host":"prod","unit":"nginx.service","confirm":true,"dry_run":false}`))
	if !res.IsError || !strings.Contains(res.ErrText, "ask") {
		t.Fatalf("ask refusal = %+v", res)
	}
	if len(ft.reqs) != 0 {
		t.Fatalf("ask refusal sent requests: %+v", ft.reqs)
	}

	// allow: the real run goes out with RequireApproval and the tool label.
	installParticipation(t, "allow")
	res = WriteOp(context.Background(), d, "ssh_service_restart",
		json.RawMessage(`{"host":"prod","unit":"nginx.service","confirm":true,"dry_run":false}`))
	v = writeValue(t, res)
	if v["dry_run"] != false {
		t.Fatalf("real restart = %v", v)
	}
	if len(ft.reqs) != 1 {
		t.Fatalf("real restart sent %d requests", len(ft.reqs))
	}
	req := ft.reqs[0]
	if !req.RequireApproval || req.Tool != "ssh_service_restart" || req.Source != proto.SourceAI ||
		len(req.Command) != 1 || req.Command[0] != "systemctl restart 'nginx.service'" {
		t.Fatalf("real restart request = %+v", req)
	}

	// Hard-coded deny: a critical system service is refused under allow too.
	res = WriteOp(context.Background(), d, "ssh_service_stop",
		json.RawMessage(`{"host":"prod","unit":"sshd.service","confirm":true,"dry_run":false}`))
	if !res.IsError || !strings.Contains(res.ErrText, "关键系统服务") {
		t.Fatalf("critical unit refusal = %+v", res)
	}
	if len(ft.reqs) != 1 {
		t.Fatalf("critical refusal sent requests: %+v", ft.reqs)
	}
}

func TestWriteOpDenyRefusesEverything(t *testing.T) {
	installParticipation(t, "deny")
	ft := &fakeTransport{}
	res := WriteOp(context.Background(), ft.deps(), "ssh_timer_stop",
		json.RawMessage(`{"host":"prod","unit":"logrotate.timer"}`))
	if !res.IsError || !strings.Contains(res.ErrText, "deny") {
		t.Fatalf("deny refusal (dry run) = %+v", res)
	}
	if len(ft.reqs) != 0 {
		t.Fatalf("deny sent requests: %+v", ft.reqs)
	}
}

// The commands are the builders' own: a quoting or validation change in the
// shared packages cannot pass unnoticed.
func TestWriteOpsBuildTheSameCommands(t *testing.T) {
	installParticipation(t, "ask")
	ft := &fakeTransport{}
	d := ft.deps()
	b := container.BackendDocker

	cmdOf := func(t *testing.T, name, args string) string {
		t.Helper()
		res := WriteOp(context.Background(), d, name, json.RawMessage(args))
		v := writeValue(t, res)
		s, _ := v["command"].(string)
		return s
	}
	want := func(f func() (string, error)) string {
		t.Helper()
		s, err := f()
		if err != nil {
			t.Fatalf("builder: %v", err)
		}
		return s
	}

	if got, w := cmdOf(t, "ssh_timer_stop", `{"host":"prod","unit":"logrotate.timer"}`),
		"systemctl stop 'logrotate.timer'"; got != w {
		t.Fatalf("timer stop command = %q, want %q", got, w)
	}
	text := "SHELL=/bin/bash\n0 3 * * * /usr/local/bin/backup.sh\n"
	args, _ := json.Marshal(map[string]any{"host": "prod", "content": text})
	if got := cmdOf(t, "ssh_crontab_write", string(args)); got != cronjobs.WriteCommand(text) {
		t.Fatalf("crontab command is not cronjobs.WriteCommand: %q", got)
	}
	if got, w := cmdOf(t, "ssh_firewall_write",
		`{"host":"prod","backend":"ufw","action":"open","port":"8080"}`), "ufw allow '8080/tcp'"; got != w {
		t.Fatalf("firewall command = %q, want %q", got, w)
	}
	if got, w := cmdOf(t, "ssh_image_pull", `{"host":"prod","backend":"docker","ref":"nginx:1.25"}`),
		want(func() (string, error) { return container.PullImageCommand(b, "nginx:1.25") }); got != w {
		t.Fatalf("image pull command = %q, want %q", got, w)
	}
	if got, w := cmdOf(t, "ssh_container_volume_create", `{"host":"prod","backend":"docker","name":"data"}`),
		want(func() (string, error) { return container.VolumeCreateCommand(b, "data", "") }); got != w {
		t.Fatalf("volume create command = %q, want %q", got, w)
	}
	if got, w := cmdOf(t, "ssh_container_network_create",
		`{"host":"prod","backend":"docker","name":"appnet","subnet":"172.30.0.0/16"}`),
		want(func() (string, error) { return container.NetworkCreateCommand(b, "appnet", "", "172.30.0.0/16") }); got != w {
		t.Fatalf("network create command = %q, want %q", got, w)
	}
	if len(ft.reqs) != 0 {
		t.Fatalf("dry plans sent requests: %+v", ft.reqs)
	}

	// An invalid firewall port / protocol / action is refused before anything
	// is sent.
	for _, bad := range []string{
		`{"host":"prod","backend":"ufw","action":"open","port":"99999"}`,
		`{"host":"prod","backend":"ufw","action":"open","port":"8080","proto":"icmp"}`,
		`{"host":"prod","backend":"ufw","action":"toggle","port":"8080"}`,
		`{"host":"prod","backend":"nftables","action":"open","port":"8080"}`,
	} {
		if res := WriteOp(context.Background(), d, "ssh_firewall_write", json.RawMessage(bad)); !res.IsError {
			t.Errorf("bad firewall args accepted: %s", bad)
		}
	}
	// A missing content is a usage error, not an empty crontab.
	if res := WriteOp(context.Background(), d, "ssh_crontab_write", json.RawMessage(`{"host":"prod"}`)); !res.IsError {
		t.Fatal("missing content was accepted")
	}
}
