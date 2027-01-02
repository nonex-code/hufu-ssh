package ai

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/config"
	"github.com/nonex-code/hufu-ssh/internal/ipc"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// stubDaemon answers every callAI with handler's reply, so a test can make the
// daemon refuse a host the way it does when「允许 AI 操作」is off or a human says
// no to the approval dialog.
func stubDaemon(t *testing.T, handler func(proto.Request) proto.Response) ipc.Endpoint {
	t.Helper()
	unique := fmt.Sprintf("%d-%d", os.Getpid(), time.Now().UnixNano())
	var addr string
	if runtime.GOOS == "windows" {
		addr = `\\.\pipe\hufu-ssh-ai-hostpolicy-` + unique
	} else {
		addr = filepath.Join(t.TempDir(), "agent.sock")
	}
	ep := ipc.FromAddr(addr)
	ln, err := ep.Listen()
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				_ = c.SetDeadline(time.Now().Add(10 * time.Second))
				var req proto.Request
				if err := json.NewDecoder(c).Decode(&req); err != nil {
					return
				}
				_ = json.NewEncoder(c).Encode(handler(req))
			}(conn)
		}
	}()
	return ep
}

// The ssh_hosts description must not promise every configured host: the daemon
// filters the list by「允许 AI 操作」, so a host that is missing is out of reach.
func TestSSHHostsDescriptionSaysOnlyAllowedHosts(t *testing.T) {
	desc := (&sshListHostsCallable{}).Description()
	if desc != sshHostsDescription {
		t.Fatalf("ssh_hosts description drifted from sshHostsDescription: %q", desc)
	}
	if strings.Contains(desc, "所有 SSH 主机别名") || strings.Contains(desc, "所有配置的主机") {
		t.Fatalf("ssh_hosts description still promises every host: %q", desc)
	}
	for _, want := range []string{"AI 被允许操作", "temporary", "不可见", "拒绝"} {
		if !strings.Contains(desc, want) {
			t.Fatalf("ssh_hosts description is missing %q: %q", want, desc)
		}
	}
	// The system prompt has to tell the model the same thing.
	if prompt := buildSystemPrompt(config.AIConfig{}); !strings.Contains(prompt, "AI 被允许操作") ||
		strings.Contains(prompt, "列出所有配置的主机") {
		t.Fatalf("system prompt still describes ssh_hosts as every configured host")
	}
}

// ssh_hosts prints what the daemon returned — no local host table is consulted,
// so a host the daemon left out never reaches the model.
func TestSSHHostsPrintsOnlyTheDaemonsList(t *testing.T) {
	ep := stubDaemon(t, func(req proto.Request) proto.Response {
		if req.Op != proto.OpHosts {
			t.Fatalf("ssh_hosts sent op %q, want %q", req.Op, proto.OpHosts)
		}
		return proto.Response{OK: true, Hosts: []proto.HostInfo{
			{Alias: "dev", User: "deploy", Addr: "10.0.0.5:22"},
			{Alias: "jump", User: "ops", Addr: "10.0.0.9:22", Temporary: true},
		}}
	})
	out, err := (&sshListHostsCallable{ep: ep}).Run(context.Background(), nil, `{}`)
	if err != nil {
		t.Fatalf("ssh_hosts: %v", err)
	}
	if !strings.Contains(out, "dev (deploy@10.0.0.5:22)") {
		t.Fatalf("dev missing from ssh_hosts output: %q", out)
	}
	if !strings.Contains(out, "jump (ops@10.0.0.9:22) [temporary, not saved]") {
		t.Fatalf("temporary mark missing from ssh_hosts output: %q", out)
	}
	if strings.Contains(out, "prod") {
		t.Fatalf("ssh_hosts invented a host the daemon did not return: %q", out)
	}
}

// A daemon refusal must reach the model word for word: the human sees「AI 不允许
// 操作主机 …」in the settings, and the model has to read the same sentence
// instead of a generic failure it might retry around.
func TestDaemonHostRefusalReachesTheModel(t *testing.T) {
	const refused = "AI 不允许操作主机 prod（服务器管理里「允许 AI 操作」已关闭）"
	ep := stubDaemon(t, func(req proto.Request) proto.Response {
		return proto.Response{OK: false, Error: &proto.Error{
			Code:    proto.ErrBlocked,
			Message: refused,
			Host:    req.Host,
		}}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	calls := []struct {
		name string
		run  func() error
	}{
		{"ssh_exec", func() error {
			_, err := (&sshExecCallable{ep: ep}).Run(ctx, nil, `{"host":"prod","command":["rm","-rf","/srv/data"]}`)
			return err
		}},
		{"ssh_upload", func() error {
			_, err := (&sshUploadCallable{ep: ep}).Run(ctx, nil, `{"host":"prod","local":"/tmp/a","remote":"/tmp/b"}`)
			return err
		}},
		{"ssh_download", func() error {
			_, err := (&sshDownloadCallable{ep: ep}).Run(ctx, nil, `{"host":"prod","remote":"/tmp/a","local":"/tmp/b"}`)
			return err
		}},
		{"ssh_ping", func() error {
			_, err := (&sshPingCallable{ep: ep}).Run(ctx, nil, `{"host":"prod"}`)
			return err
		}},
		{"ssh_hosts", func() error {
			_, err := (&sshListHostsCallable{ep: ep}).Run(ctx, nil, `{}`)
			return err
		}},
		{"ssh_read", func() error {
			_, err := (&sshReadFileCallable{ep: ep}).Run(ctx, nil, `{"host":"prod","path":"/etc/shadow"}`)
			return err
		}},
		{"ssh_health", func() error {
			_, err := (&sshHealthCallable{ep: ep}).Run(ctx, nil, `{"host":"prod"}`)
			return err
		}},
	}
	for _, c := range calls {
		err := c.run()
		if err == nil {
			t.Fatalf("%s: expected an error for a refused host", c.name)
		}
		if !strings.Contains(err.Error(), refused) {
			t.Fatalf("%s swallowed the daemon's refusal: got %q, want it to contain %q", c.name, err.Error(), refused)
		}
	}
}

// An approval the human denied comes through as the daemon wrote it too, so the
// model can tell "the user said no" from "it did not run".
func TestApprovalDenialReachesTheModel(t *testing.T) {
	const denied = "用户 denied：AI 连接需要确认"
	ep := stubDaemon(t, func(req proto.Request) proto.Response {
		return proto.Response{OK: false, Error: &proto.Error{Code: proto.ErrApprovalDenied, Message: denied}}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	_, err := (&sshExecCallable{ep: ep}).Run(ctx, nil, `{"host":"prod","command":["systemctl","restart","app"]}`)
	if err == nil {
		t.Fatal("ssh_exec: expected an error when the approval is denied")
	}
	if !strings.Contains(err.Error(), denied) {
		t.Fatalf("ssh_exec swallowed the approval denial: got %q, want it to contain %q", err.Error(), denied)
	}
}
