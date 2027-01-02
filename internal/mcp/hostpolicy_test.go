package mcp_test

import (
	"strings"
	"testing"

	"github.com/nonex-code/hufu-ssh/internal/mcp"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// The ssh_hosts tool description must not read as "every configured server":
// the agent filters the list by each host's「允许 AI 操作」, so a server missing
// from it is refused rather than merely unlisted.
func TestSSHHostsDescriptionMentionsAiDisabledHosts(t *testing.T) {
	lines := run(t, mcp.Config{}, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`+"\n")
	tools := lines[0]["result"].(map[string]any)["tools"].([]any)
	for _, raw := range tools {
		tool := raw.(map[string]any)
		if tool["name"] != "ssh_hosts" {
			continue
		}
		desc := strings.ToLower(tool["description"].(string))
		for _, want := range []string{"not listed", "refused"} {
			if !strings.Contains(desc, want) {
				t.Fatalf("ssh_hosts description is missing %q: %s", want, tool["description"])
			}
		}
		if !strings.Contains(desc, "turned off for ai") {
			t.Fatalf("ssh_hosts description does not say the host was turned off for AI: %s", tool["description"])
		}
		return
	}
	t.Fatal("tools/list did not include ssh_hosts")
}

// The initialize instructions carry the same warning, so an external client
// learns it before its first call.
func TestInstructionsWarnThatUnlistedHostsAreRefused(t *testing.T) {
	lines := run(t, mcp.Config{}, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05"}}`+"\n")
	instructions, _ := lines[0]["result"].(map[string]any)["instructions"].(string)
	if !strings.Contains(instructions, "only the hosts it lists are reachable") {
		t.Fatalf("initialize instructions do not say only listed hosts are reachable: %s", instructions)
	}
	if !strings.Contains(instructions, "turned off for AI") {
		t.Fatalf("initialize instructions do not mention hosts turned off for AI: %s", instructions)
	}
}

// The agent's refusal text is passed on verbatim in the error object, so an
// external model reads the same sentence the user sees.
func TestDaemonHostPolicyErrorIsPassedThrough(t *testing.T) {
	const refused = "AI 不允许操作主机 prod（服务器管理里「允许 AI 操作」已关闭）"
	fa := startFakeAgent(t, func(req proto.Request) proto.Response {
		if req.Op == proto.OpHosts {
			return proto.Response{OK: true, Hosts: []proto.HostInfo{{Alias: "dev", User: "deploy"}}}
		}
		return proto.Response{OK: false, Error: &proto.Error{Code: proto.ErrBlocked, Message: refused, Host: req.Host}}
	})

	list := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"ssh_hosts","arguments":{}}}` + "\n"
	listText := textOf(t, run(t, mcp.Config{Endpoint: fa.ep}, list)[0])
	if !strings.Contains(listText, `"dev"`) {
		t.Fatalf("ssh_hosts did not print the host the agent returned: %s", listText)
	}
	if strings.Contains(listText, "prod") {
		t.Fatalf("ssh_hosts invented a host the agent did not return: %s", listText)
	}

	execCall := `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"ssh_exec","arguments":{"host":"prod","command":"rm -rf /srv/data"}}}` + "\n"
	resp := run(t, mcp.Config{Endpoint: fa.ep}, execCall)[0]
	if !isError(t, resp) {
		t.Fatal("expected isError for a host the agent refuses")
	}
	if text := textOf(t, resp); !strings.Contains(text, refused) {
		t.Fatalf("ssh_exec swallowed the agent's refusal: got %s", text)
	}
}

// A denied approval comes back with its own code and message, not folded into a
// generic failure.
func TestApprovalDenialIsPassedThrough(t *testing.T) {
	const denied = "用户 denied"
	fa := startFakeAgent(t, func(req proto.Request) proto.Response {
		return proto.Response{OK: false, Error: &proto.Error{Code: proto.ErrApprovalDenied, Message: denied}}
	})
	call := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"ssh_exec","arguments":{"host":"prod","command":"systemctl restart app"}}}` + "\n"
	resp := run(t, mcp.Config{Endpoint: fa.ep}, call)[0]
	if !isError(t, resp) {
		t.Fatal("expected isError when the approval is denied")
	}
	text := textOf(t, resp)
	if !strings.Contains(text, denied) || !strings.Contains(text, proto.ErrApprovalDenied) {
		t.Fatalf("approval denial was not passed through: %s", text)
	}
}
