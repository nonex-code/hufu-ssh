package mcp

import (
	"context"
	"encoding/json"
	"sort"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// Guardrail from the 方案 B contract: the default tools/list is exactly these
// five tools. A sixth top-level tool is not allowed — new capability goes
// into the hufu_op catalog (tools_op.go).
func TestToolDefsDefaultFive(t *testing.T) {
	defs := toolDefs()
	if len(defs) != 5 {
		names := make([]string, 0, len(defs))
		for _, d := range defs {
			names = append(names, d.Name)
		}
		t.Fatalf("toolDefs returned %d tools, want exactly 5: %v", len(defs), names)
	}
	got := map[string]bool{}
	for _, d := range defs {
		got[d.Name] = true
		if d.Description == "" {
			t.Fatalf("%s has no description", d.Name)
		}
		schema, ok := d.InputSchema.(map[string]any)
		if !ok || schema["type"] != "object" {
			t.Fatalf("%s schema = %v", d.Name, d.InputSchema)
		}
	}
	want := []string{"ssh_hosts", "ssh_exec", "ssh_transfer", "ssh_ping", "hufu_op"}
	for _, n := range want {
		if !got[n] {
			t.Fatalf("toolDefs is missing %q: %v", n, got)
		}
	}
	if len(got) != len(want) {
		t.Fatalf("toolDefs names = %v, want %v", got, want)
	}
	for _, n := range []string{"ssh_upload", "ssh_download"} {
		if got[n] {
			t.Fatalf("the default surface must not expose %q any more: it lives in ssh_transfer", n)
		}
	}
}

// --flat-tools restores the old flat list: the five top-level file/command
// tools with ssh_upload / ssh_download still separate, plus the 108 catalog
// operations as top-level tools (113 in total).
func TestFlatToolDefsIsLegacyFortyEight(t *testing.T) {
	defs := flatToolDefs()
	if len(defs) != 113 {
		t.Fatalf("flatToolDefs returned %d tools, want 113", len(defs))
	}
	got := map[string]bool{}
	for _, d := range defs {
		if got[d.Name] {
			t.Fatalf("duplicate tool %q in the flat list", d.Name)
		}
		got[d.Name] = true
	}
	for _, n := range []string{"ssh_hosts", "ssh_exec", "ssh_upload", "ssh_download", "ssh_ping"} {
		if !got[n] {
			t.Fatalf("flat list is missing %q", n)
		}
	}
	for _, n := range []string{"ssh_transfer", "hufu_op"} {
		if got[n] {
			t.Fatalf("the flat list must not carry the new %q tool", n)
		}
	}
	// The 43 catalog ops are the rest.
	for _, e := range opDirectory() {
		if !got[e.Name] {
			t.Fatalf("flat list is missing catalog op %q", e.Name)
		}
	}
}

func TestListToolsHonoursFlatFlag(t *testing.T) {
	if n := len(New(Config{}).listTools()); n != 5 {
		t.Fatalf("default listTools = %d, want 5", n)
	}
	if n := len(New(Config{FlatTools: true}).listTools()); n != 113 {
		t.Fatalf("flat listTools = %d, want 113", n)
	}
}

// The catalog is assembled from the *ToolDefs() builders: 78 ops, no
// name missing, no name added, every op labelled with a known group.
func TestOpDirectoryMatchesToolDefs(t *testing.T) {
	defs := opCatalogDefs()
	entries := opDirectory()
	if len(defs) != 108 {
		t.Fatalf("catalog has %d definitions, want 108", len(defs))
	}
	if len(entries) != len(defs) {
		t.Fatalf("opDirectory has %d entries, catalog has %d definitions", len(entries), len(defs))
	}
	byName := map[string]tool{}
	for _, d := range defs {
		byName[d.Name] = d
	}
	groups := map[string]int{}
	for _, e := range entries {
		if _, ok := byName[e.Name]; !ok {
			t.Fatalf("opDirectory entry %q has no definition", e.Name)
		}
		if !validOpGroup(e.Group) {
			t.Fatalf("op %q has group %q, not one of %v", e.Name, e.Group, opGroupOrder)
		}
		groups[e.Group]++
		want := opGroups[e.Name]
		if want != e.Group {
			t.Fatalf("op %q group = %q, want %q", e.Name, e.Group, want)
		}
		if e.Summary == "" {
			t.Fatalf("op %q has an empty summary", e.Name)
		}
		if n := utf8.RuneCountInString(e.Summary); n > opSummaryMax {
			t.Fatalf("op %q summary is %d characters, want <= %d", e.Name, n, opSummaryMax)
		}
		if !strings.HasPrefix(byName[e.Name].Description, firstRunes(e.Summary, opSummaryMax-1)) {
			t.Fatalf("op %q summary is not the description's first sentence: %q", e.Name, e.Summary)
		}
	}
	if !sort.SliceIsSorted(entries, func(i, j int) bool { return entries[i].Name < entries[j].Name }) {
		t.Fatal("opDirectory is not sorted by name")
	}
	if got := len(opGroups); got != len(defs) {
		t.Fatalf("opGroups has %d entries, the catalog has %d tools: the two drifted apart", got, len(defs))
	}
	wantCounts := map[string]int{
		"health": 2, "monitor": 2, "safe": 16, "ops": 5, "script": 5, "cluster": 6, "host": 5, "forward": 2, "file": 2, "batch": 1,
		"completer": 4, "settings": 2, "ai": 2,
		"system": 12, "firewall": 1, "container": 20, "image": 8, "k8s": 6, "compose": 7,
	}
	for g, want := range wantCounts {
		if groups[g] != want {
			t.Fatalf("group %q has %d ops, want %d", g, groups[g], want)
		}
	}
}

func firstRunes(s string, max int) string {
	r := []rune(s)
	if len(r) > max {
		return string(r[:max])
	}
	return s
}

// --- driving tools/call directly (the JSON-RPC envelope is covered in
// mcp_test.go) -------------------------------------------------------------

func opResult(t *testing.T, content any) (map[string]any, bool) {
	t.Helper()
	res, ok := content.(map[string]any)
	if !ok {
		t.Fatalf("unexpected tool result %T", content)
	}
	isErr, _ := res["isError"].(bool)
	items, _ := res["content"].([]map[string]any)
	if len(items) == 0 {
		t.Fatal("tool result has no content")
	}
	text, _ := items[0]["text"].(string)
	var body map[string]any
	if err := json.Unmarshal([]byte(text), &body); err != nil {
		t.Fatalf("result is not JSON: %v (%s)", err, text)
	}
	return body, isErr
}

func rawToolText(t *testing.T, content any) (string, bool) {
	t.Helper()
	res, ok := content.(map[string]any)
	if !ok {
		t.Fatalf("unexpected tool result %T", content)
	}
	isErr, _ := res["isError"].(bool)
	items, _ := res["content"].([]map[string]any)
	if len(items) == 0 {
		t.Fatal("tool result has no content")
	}
	text, _ := items[0]["text"].(string)
	return text, isErr
}

func callOpArgs(t *testing.T, s *Server, args string) (string, bool) {
	t.Helper()
	content, rerr := s.callTool(context.Background(), json.RawMessage(`{"name":"hufu_op","arguments":`+args+`}`))
	if rerr != nil {
		t.Fatalf("hufu_op returned a JSON-RPC error: %+v", rerr)
	}
	return rawToolText(t, content)
}

func callNamed(t *testing.T, s *Server, name, args string) (string, bool) {
	t.Helper()
	content, rerr := s.callTool(context.Background(), json.RawMessage(`{"name":"`+name+`","arguments":`+args+`}`))
	if rerr != nil {
		t.Fatalf("%s returned a JSON-RPC error: %+v", name, rerr)
	}
	return rawToolText(t, content)
}

// op "" / "list" returns {count, ops:[{name, group, summary}]} sorted by name,
// and args.group filters it.
func TestOpListAndGroupFilter(t *testing.T) {
	s := New(Config{})

	// op omitted entirely: the empty arguments object lists everything.
	text, isErr := callOpArgs(t, s, `{}`)
	if isErr {
		t.Fatalf("list failed: %s", text)
	}
	var listed struct {
		Count int       `json:"count"`
		Ops   []opEntry `json:"ops"`
	}
	if err := json.Unmarshal([]byte(text), &listed); err != nil {
		t.Fatalf("list is not JSON: %v (%s)", err, text)
	}
	if listed.Count != 108 || len(listed.Ops) != 108 {
		t.Fatalf("list count = %d (%d ops), want 108", listed.Count, len(listed.Ops))
	}
	if !sort.SliceIsSorted(listed.Ops, func(i, j int) bool { return listed.Ops[i].Name < listed.Ops[j].Name }) {
		t.Fatal("ops are not sorted by name")
	}
	for _, e := range listed.Ops {
		if e.Name == "" || e.Group == "" || e.Summary == "" {
			t.Fatalf("incomplete catalog entry: %+v", e)
		}
		if n := utf8.RuneCountInString(e.Summary); n > opSummaryMax {
			t.Fatalf("%s summary is %d characters", e.Name, n)
		}
	}

	// Explicit op "list" is the same answer.
	explicit, _ := callOpArgs(t, s, `{"op":"list"}`)
	if explicit != text {
		t.Fatal(`op "list" and an omitted op must return the same catalog`)
	}

	// args.group filters and keeps the name order.
	text, isErr = callOpArgs(t, s, `{"op":"list","args":{"group":"safe"}}`)
	if isErr {
		t.Fatalf("filtered list failed: %s", text)
	}
	var safeList struct {
		Count int       `json:"count"`
		Ops   []opEntry `json:"ops"`
	}
	if err := json.Unmarshal([]byte(text), &safeList); err != nil {
		t.Fatalf("filtered list is not JSON: %v", err)
	}
	if safeList.Count != 16 || len(safeList.Ops) != 16 {
		t.Fatalf("safe group count = %d (%d ops), want 16", safeList.Count, len(safeList.Ops))
	}
	for _, e := range safeList.Ops {
		if e.Group != "safe" || !strings.HasPrefix(e.Name, "ssh_safe_") {
			t.Fatalf("filtered entry is not a safe op: %+v", e)
		}
	}

	// One filter per group, to keep the vocabulary honest.
	for _, g := range opGroupOrder {
		text, isErr := callOpArgs(t, s, `{"op":"list","args":{"group":"`+g+`"}}`)
		if isErr {
			t.Fatalf("group %q filter failed: %s", g, text)
		}
		var body struct {
			Count int       `json:"count"`
			Ops   []opEntry `json:"ops"`
		}
		if err := json.Unmarshal([]byte(text), &body); err != nil {
			t.Fatalf("group %q list is not JSON: %v", g, err)
		}
		if body.Count == 0 || body.Count != len(body.Ops) {
			t.Fatalf("group %q returned count=%d ops=%d", g, body.Count, len(body.Ops))
		}
		for _, e := range body.Ops {
			if e.Group != g {
				t.Fatalf("group %q filter returned %s in group %q", g, e.Name, e.Group)
			}
		}
	}

	// An unknown group is a usage error naming the allowed values.
	text, isErr = callOpArgs(t, s, `{"op":"list","args":{"group":"helm"}}`)
	if !isErr {
		t.Fatalf("unknown group must fail: %s", text)
	}
	if !strings.Contains(text, "health") || !strings.Contains(text, "compose") {
		t.Fatalf("unknown-group error does not name the groups: %s", text)
	}
}

// op "help" returns {name, description, input_schema}: the original definition
// with its whole description and schema, not the summary.
func TestOpHelpReturnsOriginalDefinition(t *testing.T) {
	s := New(Config{})

	for _, name := range []string{"ssh_health", "ssh_safe_chmod", "ssh_container_list", "ssh_k8s_scale", "ssh_compose_up", "runbook_run"} {
		def, ok := opDefByName(name)
		if !ok {
			t.Fatalf("%s vanished from the catalog", name)
		}
		text, isErr := callOpArgs(t, s, `{"op":"help","args":{"name":"`+name+`"}}`)
		if isErr {
			t.Fatalf("help %s failed: %s", name, text)
		}
		var help struct {
			Name        string         `json:"name"`
			Description string         `json:"description"`
			InputSchema map[string]any `json:"input_schema"`
		}
		if err := json.Unmarshal([]byte(text), &help); err != nil {
			t.Fatalf("help %s is not JSON: %v (%s)", name, err, text)
		}
		if help.Name != def.Name {
			t.Fatalf("help name = %q, want %q", help.Name, def.Name)
		}
		if help.Description != def.Description {
			t.Fatalf("help %s description differs from the tool definition", name)
		}
		schema, ok := def.InputSchema.(map[string]any)
		if !ok || help.InputSchema["type"] != schema["type"] {
			t.Fatalf("help %s input_schema = %v, want %v", name, help.InputSchema, def.InputSchema)
		}
		props, _ := help.InputSchema["properties"].(map[string]any)
		wantProps, _ := schema["properties"].(map[string]any)
		if len(props) != len(wantProps) {
			t.Fatalf("help %s has %d properties, the definition has %d", name, len(props), len(wantProps))
		}
		if utf8.RuneCountInString(help.Description) <= utf8.RuneCountInString(opSummary(def.Description)) &&
			utf8.RuneCountInString(def.Description) > opSummaryMax {
			t.Fatalf("help %s returned a summary instead of the full description", name)
		}
	}

	// help without a name is a clear usage error.
	text, isErr := callOpArgs(t, s, `{"op":"help"}`)
	if !isErr || !strings.Contains(text, "args.name") {
		t.Fatalf("help without a name must be a usage error naming args.name: isErr=%v %s", isErr, text)
	}
	// help for an unknown op points at the list.
	text, isErr = callOpArgs(t, s, `{"op":"help","args":{"name":"ssh_nope"}}`)
	if !isErr {
		t.Fatalf("help for an unknown op must fail: %s", text)
	}
	if !strings.Contains(text, "list") {
		t.Fatalf("unknown help error does not point at hufu_op list: %s", text)
	}
}

// An unknown op is a usage error that points at hufu_op op "list".
func TestOpUnknownPointsAtList(t *testing.T) {
	s := New(Config{})
	text, isErr := callOpArgs(t, s, `{"op":"ssh_reboot","args":{}}`)
	if !isErr {
		t.Fatalf("unknown op must be an error result: %s", text)
	}
	var body struct {
		OK    bool `json:"ok"`
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(text), &body); err != nil {
		t.Fatalf("error is not JSON: %v (%s)", err, text)
	}
	if body.OK || body.Error.Code != proto.ErrUsage {
		t.Fatalf("error code = %+v, want %s", body.Error, proto.ErrUsage)
	}
	if !strings.Contains(body.Error.Message, "hufu_op") || !strings.Contains(body.Error.Message, "list") {
		t.Fatalf("error does not point at hufu_op list: %q", body.Error.Message)
	}
}

// Calling a catalog op through hufu_op returns exactly what the standalone
// tool returned: same handler, same text, same isError.
func TestOpCallMatchesDirectCall(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	ep, _ := startHealthAgent(t, func(req proto.Request) proto.Response {
		code := 0
		out := "NAME STATUS\nproj running\n"
		if req.Op == proto.OpExec && strings.Contains(strings.Join(req.Command, " "), "ps -a") {
			out = mcpContainerFixture
		}
		return proto.Response{OK: true, Action: req.Op, Host: req.Host, ExitCode: &code, Stdout: out}
	})
	s := New(Config{Endpoint: ep})

	cases := []struct {
		op   string
		args string
	}{
		// health
		{"ssh_health", `{"host":"prod"}`},
		// operations platform
		{"runbook_list", `{}`},
		// a safe wrapper (plan-first, dry-run default)
		{"ssh_safe_chmod", `{"host":"prod","path":"/tmp/app.conf","mode":"0644"}`},
		// a container tool
		{"ssh_container_list", `{"host":"prod","backend":"docker"}`},
		// a compose tool
		{"ssh_compose_ls", `{"host":"prod","backend":"docker"}`},
	}
	for _, c := range cases {
		direct, directErr := callNamed(t, s, c.op, c.args)
		viaOp, opErr := callOpArgs(t, s, `{"op":"`+c.op+`","args":`+c.args+`}`)
		if viaOp != direct {
			t.Fatalf("%s: hufu_op result differs from the direct call:\nvia op: %s\ndirect: %s", c.op, viaOp, direct)
		}
		if opErr != directErr {
			t.Fatalf("%s: hufu_op isError=%v, direct isError=%v", c.op, opErr, directErr)
		}
		if opErr {
			t.Fatalf("%s: unexpected error: %s", c.op, viaOp)
		}
	}

	// The safe wrapper still defaults to dry-run through hufu_op, and the
	// audit label on the wire is still the tool's own name.
	text, isErr := callOpArgs(t, s, `{"op":"ssh_safe_chmod","args":{"host":"prod","path":"/tmp/app.conf","mode":"0644"}}`)
	if isErr {
		t.Fatalf("ssh_safe_chmod failed: %s", text)
	}
	var safe map[string]any
	if err := json.Unmarshal([]byte(text), &safe); err != nil {
		t.Fatalf("safe result is not JSON: %v", err)
	}
	if safe["dry_run"] != true || safe["tool"] != "ssh_safe_chmod" {
		t.Fatalf("safe op lost its dry-run default or tool label: %v", safe)
	}

	// runbook_list via hufu_op is the same JSON object the direct call
	// returns, with the runbooks listed.
	text, isErr = callOpArgs(t, s, `{"op":"runbook_list","args":{}}`)
	if isErr {
		t.Fatalf("runbook_list failed: %s", text)
	}
	var rb map[string]any
	if err := json.Unmarshal([]byte(text), &rb); err != nil {
		t.Fatalf("runbook_list is not JSON: %v", err)
	}
	if rb["ok"] != true {
		t.Fatalf("runbook_list = %v", rb)
	}
}

// The catalog op still reaches its handler by its old name too: a client built
// against the flat list keeps working, it is just no longer advertised.
func TestLegacyNameStillReachesHandler(t *testing.T) {
	s := New(Config{})
	text, isErr := callNamed(t, s, "runbook_list", `{}`)
	if isErr {
		t.Fatalf("direct runbook_list failed: %s", text)
	}
	var rb map[string]any
	if err := json.Unmarshal([]byte(text), &rb); err != nil || rb["ok"] != true {
		t.Fatalf("direct runbook_list = %v (err=%v)", rb, err)
	}
}
