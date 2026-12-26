package ai

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/ipc"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

func TestK8sLogsTool(t *testing.T) {
	ep, requests := containerAgent(t, func(req proto.Request) proto.Response {
		code := 0
		return proto.Response{OK: true, Action: proto.OpExec, Stdout: "line a\nline b\n", ExitCode: &code}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	text, err := (&sshK8sLogsCallable{ep: ep}).Run(ctx, nil,
		`{"host":"prod","pod":"web-1","namespace":"default","container":"app","tail":50,"kubeconfig":"/root/.kube/config"}`)
	if err != nil {
		t.Fatalf("ssh_k8s_logs: %v", err)
	}
	if text != "line a\nline b\n" {
		t.Fatalf("logs = %q", text)
	}
	reqs := requests()
	if len(reqs) != 1 {
		t.Fatalf("requests = %+v", reqs)
	}
	r := reqs[0]
	want := "kubectl logs 'web-1' -c 'app' --tail 50 -n 'default' --kubeconfig '/root/.kube/config'"
	if r.Command[0] != want {
		t.Fatalf("command = %q, want %q", r.Command[0], want)
	}
	if !r.Tail || r.MaxBytes != containerLogMaxBytes {
		t.Fatalf("log read must keep the tail: tail=%v max=%d", r.Tail, r.MaxBytes)
	}
	if r.RequireApproval || r.Tool != "ssh_k8s_logs" || r.Source != proto.SourceAI {
		t.Fatalf("labels = %+v", r)
	}
}

func TestK8sLogsRejectsBadNames(t *testing.T) {
	ep, requests := containerAgent(t, func(req proto.Request) proto.Response {
		t.Fatalf("no request may be sent: %+v", req)
		return execOK("")
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for _, args := range []string{
		`{"host":"prod","pod":"web;id"}`,
		`{"host":"prod","pod":"Web"}`,
		`{"host":"prod","pod":"web","container":"a b"}`,
		`{"host":"prod","pod":"web","namespace":"../.."}`,
		`{"host":"prod","pod":"web","kubeconfig":"apiVersion: v1"}`,
		`{"pod":"web"}`,
	} {
		if _, err := (&sshK8sLogsCallable{ep: ep}).Run(ctx, nil, args); err == nil {
			t.Errorf("%s must be refused", args)
		}
	}
	if reqs := requests(); len(reqs) != 0 {
		t.Fatalf("requests = %+v", reqs)
	}
}

func TestK8sDescribeTool(t *testing.T) {
	ep, requests := containerAgent(t, func(req proto.Request) proto.Response {
		return execOK("Name: web-1\nNamespace: default\n")
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	text, err := (&sshK8sDescribeCallable{ep: ep}).Run(ctx, nil,
		`{"host":"prod","resource":"pods","name":"web-1","namespace":"default"}`)
	if err != nil {
		t.Fatalf("ssh_k8s_describe: %v", err)
	}
	if !strings.Contains(text, "Name: web-1") {
		t.Fatalf("output = %q", text)
	}
	reqs := requests()
	if len(reqs) != 1 || reqs[0].Command[0] != "kubectl describe pods 'web-1' -n 'default'" {
		t.Fatalf("requests = %+v", reqs)
	}
	if reqs[0].RequireApproval || reqs[0].Tool != "ssh_k8s_describe" {
		t.Fatalf("labels = %+v", reqs[0])
	}
	if _, err := (&sshK8sDescribeCallable{ep: ep}).Run(ctx, nil, `{"host":"prod","resource":"secrets","name":"s"}`); err == nil {
		t.Fatal("secrets must not be describable")
	}
}

// A k8s write without confirm is a plan: one read-only kubectl get guard, no
// approval asked, and the changing command never sent.
func TestK8sScaleDryRunIsPlanOnly(t *testing.T) {
	ep, requests := containerAgent(t, func(req proto.Request) proto.Response {
		return execOK("NAME   READY   UP-TO-DATE\nweb    2/2     2\n")
	})
	w := &k8sWriteCallable{ep: ep, name: "ssh_k8s_scale", action: "scale"}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	text, err := w.Run(ctx, nil, `{"host":"prod","resource":"deployments","name":"web","namespace":"default","replicas":3,"dry_run":false}`)
	if err != nil {
		t.Fatalf("dry run: %v", err)
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		t.Fatalf("not JSON: %v (%s)", err, text)
	}
	if out["dry_run"] != true || out["found"] != true || out["ok"] != true {
		t.Fatalf("result = %v", out)
	}
	if out["command"] != "kubectl scale deployments/web --replicas=3 -n 'default'" {
		t.Fatalf("command = %v", out["command"])
	}
	reqs := requests()
	if len(reqs) != 1 {
		t.Fatalf("requests = %+v (the guard only)", reqs)
	}
	r := reqs[0]
	if r.RequireApproval {
		t.Fatal("a plan must not force an approval")
	}
	if r.Command[0] != "kubectl get deployments -n 'default' 'web'" {
		t.Fatalf("guard command = %q", r.Command[0])
	}
	if r.Tool != "ssh_k8s_scale" {
		t.Fatalf("tool = %q", r.Tool)
	}
}

// A guard that exits non-zero (object missing, no permission) is an answer
// (found=false), not a tool error.
func TestK8sWriteGuardFailureIsAnAnswer(t *testing.T) {
	ep, _ := containerAgent(t, func(req proto.Request) proto.Response {
		code := 1
		return proto.Response{OK: true, Action: proto.OpExec, ExitCode: &code,
			Stderr: `Error from server (NotFound): deployments.apps "ghost" not found`}
	})
	w := &k8sWriteCallable{ep: ep, name: "ssh_k8s_delete", action: "delete"}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	text, err := w.Run(ctx, nil, `{"host":"prod","resource":"deployments","name":"ghost","namespace":"default"}`)
	if err != nil {
		t.Fatalf("dry run must not fail on a missing object: %v", err)
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		t.Fatal(err)
	}
	if out["found"] != false || out["dry_run"] != true {
		t.Fatalf("result = %v", out)
	}
	if !strings.Contains(text, "NotFound") {
		t.Fatalf("the guard output must be carried: %s", text)
	}
	plan, _ := json.Marshal(out["plan"])
	if !strings.Contains(string(plan), "不存在") {
		t.Fatalf("plan = %s", plan)
	}
}

func TestK8sWriteExecuteCarriesRequireApproval(t *testing.T) {
	ep, requests := containerAgent(t, func(req proto.Request) proto.Response {
		code := 0
		return proto.Response{OK: true, Action: proto.OpExec, Stdout: "deployment.apps/web scaled\n", ExitCode: &code, Approval: "approved"}
	})
	w := &k8sWriteCallable{ep: ep, name: "ssh_k8s_scale", action: "scale"}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	text, err := w.Run(ctx, nil, `{"host":"prod","resource":"deployments","name":"web","replicas":3,"confirm":true,"dry_run":false}`)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		t.Fatal(err)
	}
	if out["dry_run"] != false || out["approval"] != "approved" {
		t.Fatalf("result = %v", out)
	}
	reqs := requests()
	if len(reqs) != 1 {
		t.Fatalf("requests = %+v", reqs)
	}
	r := reqs[0]
	if !r.RequireApproval {
		t.Fatal("a real cluster write must carry RequireApproval")
	}
	if r.Command[0] != "kubectl scale deployments/web --replicas=3" {
		t.Fatalf("command = %q", r.Command[0])
	}
	if r.Tool != "ssh_k8s_scale" || r.Source != proto.SourceAI {
		t.Fatalf("labels = %+v", r)
	}
}

func TestK8sWriteNeedsBothConfirmAndDryRunFalse(t *testing.T) {
	for _, args := range []string{
		`{"host":"prod","resource":"deployments","name":"web","replicas":1,"confirm":true}`,
		`{"host":"prod","resource":"deployments","name":"web","replicas":1,"confirm":true,"dry_run":true}`,
		`{"host":"prod","resource":"deployments","name":"web","replicas":1,"dry_run":false}`,
		`{"host":"prod","resource":"deployments","name":"web","replicas":1}`,
	} {
		ep, requests := containerAgent(t, func(req proto.Request) proto.Response {
			return execOK("NAME   READY\nweb    1/1\n")
		})
		w := &k8sWriteCallable{ep: ep, name: "ssh_k8s_rollout_restart", action: "rollout_restart"}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		text, err := w.Run(ctx, nil, args)
		cancel()
		if err != nil {
			t.Fatalf("%s: %v", args, err)
		}
		var out map[string]any
		if err := json.Unmarshal([]byte(text), &out); err != nil {
			t.Fatal(err)
		}
		if out["dry_run"] != true {
			t.Fatalf("%s: dry_run = %v, want true", args, out["dry_run"])
		}
		for _, r := range requests() {
			if r.RequireApproval || strings.Contains(r.Command[0], "rollout") {
				t.Fatalf("%s: a plan must not run the verb: %+v", args, r)
			}
		}
	}
}

func TestK8sWriteRefusesDangerousTargets(t *testing.T) {
	ep, requests := containerAgent(t, func(req proto.Request) proto.Response {
		t.Fatalf("no request may be sent: %+v", req)
		return execOK("")
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	del := &k8sWriteCallable{ep: ep, name: "ssh_k8s_delete", action: "delete"}
	for _, args := range []string{
		`{"host":"prod","resource":"namespaces","name":"prod","confirm":true,"dry_run":false}`,
		`{"host":"prod","resource":"nodes","name":"node-1","confirm":true,"dry_run":false}`,
		`{"host":"prod","resource":"secrets","name":"s","confirm":true,"dry_run":false}`,
		`{"host":"prod","resource":"pods","name":"","confirm":true,"dry_run":false}`,
		`{"host":"prod","resource":"pods","name":"web;id","confirm":true,"dry_run":false}`,
	} {
		if _, err := del.Run(ctx, nil, args); err == nil {
			t.Errorf("%s must be refused", args)
		}
	}
	scale := &k8sWriteCallable{ep: ep, name: "ssh_k8s_scale", action: "scale"}
	for _, args := range []string{
		`{"host":"prod","resource":"pods","name":"web","replicas":2,"confirm":true,"dry_run":false}`,
		`{"host":"prod","resource":"deployments","name":"web","replicas":-1,"confirm":true,"dry_run":false}`,
	} {
		if _, err := scale.Run(ctx, nil, args); err == nil {
			t.Errorf("%s must be refused", args)
		}
	}
	if reqs := requests(); len(reqs) != 0 {
		t.Fatalf("requests = %+v", reqs)
	}
}

func TestK8sWriteDescriptionsSayWhoApproves(t *testing.T) {
	ep := ipc.Endpoint{}
	for _, c := range containerToolProvider(ep) {
		w, ok := c.(*k8sWriteCallable)
		if !ok {
			continue
		}
		d := w.Description()
		for _, want := range []string{"confirm=true", "dry_run=false", "审批"} {
			if !strings.Contains(d, want) {
				t.Errorf("%s description misses %q: %s", w.Name(), want, d)
			}
		}
		if strings.HasPrefix(w.Name(), "ssh_safe_") {
			t.Errorf("tool %q must not use the ssh_safe_ prefix", w.Name())
		}
	}
}
