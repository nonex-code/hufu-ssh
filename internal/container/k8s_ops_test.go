package container_test

import (
	"strings"
	"testing"

	"github.com/nonex-code/hufu-ssh/internal/container"
	"github.com/nonex-code/hufu-ssh/internal/shellast"
)

func TestK8sLogsCommand(t *testing.T) {
	got, err := container.K8sLogsCommand("web-1", "", "", 0, "")
	if err != nil {
		t.Fatalf("K8sLogsCommand: %v", err)
	}
	if got != "kubectl logs 'web-1' --tail 200" {
		t.Fatalf("logs = %q", got)
	}
	got, err = container.K8sLogsCommand("web-1", "kube-system", "app", 50, "/root/.kube/config")
	if err != nil {
		t.Fatalf("K8sLogsCommand: %v", err)
	}
	if got != "kubectl logs 'web-1' -c 'app' --tail 50 -n 'kube-system' --kubeconfig '/root/.kube/config'" {
		t.Fatalf("logs = %q", got)
	}
	for _, bad := range []string{"", "web;id", "Web", "$(id)", "-p"} {
		if _, err := container.K8sLogsCommand(bad, "", "", 10, ""); err == nil {
			t.Errorf("pod %q must be refused", bad)
		}
	}
	if _, err := container.K8sLogsCommand("web", "ns", "app;id", 10, ""); err == nil {
		t.Error("a container name with shell syntax must be refused")
	}
	if _, err := container.K8sLogsCommand("web", "", "", 10, "apiVersion: v1"); err == nil {
		t.Error("kubeconfig content must be refused")
	}
}

func TestK8sDescribeCommand(t *testing.T) {
	got, err := container.K8sDescribeCommand("deploy", "web", "default", "")
	if err != nil {
		t.Fatalf("K8sDescribeCommand: %v", err)
	}
	if got != "kubectl describe deployments 'web' -n 'default'" {
		t.Fatalf("describe = %q", got)
	}
	if _, err := container.K8sDescribeCommand("pods", "", "", ""); err == nil {
		t.Error("describe needs an object name")
	}
	if _, err := container.K8sDescribeCommand("secrets", "s", "", ""); err == nil {
		t.Error("secrets must stay out of describe too")
	}
}

func TestK8sScaleCommand(t *testing.T) {
	got, err := container.K8sScaleCommand("deploy", "web", "default", 3, "")
	if err != nil {
		t.Fatalf("K8sScaleCommand: %v", err)
	}
	if got != "kubectl scale deployments/web --replicas=3 -n 'default'" {
		t.Fatalf("scale = %q", got)
	}
	// Zero is a legitimate scale-to-zero; negative and absurd values are not.
	if got, err := container.K8sScaleCommand("statefulset", "db", "", 0, ""); err != nil ||
		got != "kubectl scale statefulsets/db --replicas=0" {
		t.Fatalf("scale to zero = %q, %v", got, err)
	}
	if _, err := container.K8sScaleCommand("deployments", "web", "", -1, ""); err == nil {
		t.Error("negative replicas must be refused")
	}
	if _, err := container.K8sScaleCommand("deployments", "web", "", 100000, ""); err == nil {
		t.Error("absurd replicas must be refused")
	}
	if _, err := container.K8sScaleCommand("pods", "web", "", 3, ""); err == nil {
		t.Error("pods are not scalable")
	}
	if _, err := container.K8sScaleCommand("deployments", "", "", 3, ""); err == nil {
		t.Error("scale needs a name (never every deployment)")
	}
	if _, err := container.K8sScaleCommand("deployments", "web;id", "", 3, ""); err == nil {
		t.Error("a hostiled name must be refused")
	}
}

func TestK8sRolloutRestartCommand(t *testing.T) {
	got, err := container.K8sRolloutRestartCommand("deployment", "web", "prod", "/root/.kube/config")
	if err != nil {
		t.Fatalf("K8sRolloutRestartCommand: %v", err)
	}
	if got != "kubectl rollout restart deployments/web -n 'prod' --kubeconfig '/root/.kube/config'" {
		t.Fatalf("rollout restart = %q", got)
	}
	if _, err := container.K8sRolloutRestartCommand("pods", "web", "", ""); err == nil {
		t.Error("pods cannot be rollout-restarted")
	}
	if _, err := container.K8sRolloutRestartCommand("deployments", "", "", ""); err == nil {
		t.Error("rollout restart needs a name")
	}
}

func TestK8sDeleteCommand(t *testing.T) {
	got, err := container.K8sDeleteCommand("pod", "web-1", "default", "")
	if err != nil {
		t.Fatalf("K8sDeleteCommand: %v", err)
	}
	if got != "kubectl delete pods/web-1 -n 'default'" {
		t.Fatalf("delete = %q", got)
	}
	for _, flag := range []string{"--force", "--all", "-l", "--selector", "--grace-period"} {
		if strings.Contains(got, flag) {
			t.Fatalf("delete must not carry %s: %q", flag, got)
		}
	}
	// Deleting a namespace or a node is not a container action.
	if _, err := container.K8sDeleteCommand("namespaces", "prod", "", ""); err == nil {
		t.Error("namespaces must not be deletable")
	}
	if _, err := container.K8sDeleteCommand("nodes", "node-1", "", ""); err == nil {
		t.Error("nodes must not be deletable")
	}
	if _, err := container.K8sDeleteCommand("secrets", "s", "", ""); err == nil {
		t.Error("secrets must stay out of delete too")
	}
	if _, err := container.K8sDeleteCommand("pods", "", "", ""); err == nil {
		t.Error("delete needs a name (never every pod)")
	}
}

func TestK8sWritePlan(t *testing.T) {
	lines := container.K8sWritePlan("scale", "kubectl scale deployments/web --replicas=3", true, true)
	joined := strings.Join(lines, "\n")
	if lines[0] != "kubectl scale deployments/web --replicas=3" || !strings.Contains(joined, "对象存在") || !strings.Contains(joined, "人工审批") {
		t.Fatalf("plan = %v", lines)
	}
	missing := strings.Join(container.K8sWritePlan("delete", "kubectl delete pods/web", true, false), "\n")
	if !strings.Contains(missing, "不存在") {
		t.Fatalf("plan must say the guard found nothing: %q", missing)
	}
	unchecked := strings.Join(container.K8sWritePlan("rollout_restart", "kubectl rollout restart deployments/web", false, false), "\n")
	if strings.Contains(unchecked, "对象存在") || strings.Contains(unchecked, "不存在") {
		t.Fatalf("an unchecked plan must not claim a verdict: %q", unchecked)
	}
}

// Every kubectl command this package builds for the write verbs has to pass
// the same shellast check the container write commands do.
func TestK8sWriteCommandsPassShellast(t *testing.T) {
	cmds := []string{}
	for _, res := range container.K8sScalable {
		cmd, err := container.K8sScaleCommand(res, "web", "prod", 2, "/root/.kube/config")
		if err != nil {
			t.Fatalf("scale %s: %v", res, err)
		}
		cmds = append(cmds, cmd)
	}
	for _, res := range container.K8sRolloutable {
		cmd, err := container.K8sRolloutRestartCommand(res, "web", "", "")
		if err != nil {
			t.Fatalf("rollout %s: %v", res, err)
		}
		cmds = append(cmds, cmd)
	}
	for _, res := range container.K8sDeletable {
		cmd, err := container.K8sDeleteCommand(res, "obj-1", "default", "")
		if err != nil {
			t.Fatalf("delete %s: %v", res, err)
		}
		cmds = append(cmds, cmd)
	}
	logsCmd, err := container.K8sLogsCommand("web-1", "default", "app", 100, "/root/.kube/config")
	if err != nil {
		t.Fatal(err)
	}
	describeCmd, err := container.K8sDescribeCommand("pods", "web-1", "", "")
	if err != nil {
		t.Fatal(err)
	}
	cmds = append(cmds, logsCmd, describeCmd)
	for _, cmd := range cmds {
		if strings.ContainsAny(cmd, "$`") {
			t.Fatalf("%q contains a shell expansion", cmd)
		}
		if v, blocks, reviews := shellast.Decide(cmd, testPolicy); v != shellast.VerdictAllow {
			t.Fatalf("%q must not be flagged: %v blocks=%v reviews=%v", cmd, v, blocks, reviews)
		}
	}
}
