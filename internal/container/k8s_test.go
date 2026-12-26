package container_test

import (
	"strings"
	"testing"

	"github.com/nonex-code/hufu-ssh/internal/container"
	"github.com/nonex-code/hufu-ssh/internal/shellast"
)

func TestK8sGetCommand(t *testing.T) {
	cases := []struct {
		name                    string
		resource, ns, obj, kube string
		want                    string
	}{
		{"pods every namespace", "pods", "", "", "", "kubectl get pods -A"},
		{"all is every namespace", "pods", "all", "", "", "kubectl get pods -A"},
		{"alias po", "po", "", "", "", "kubectl get pods -A"},
		{"alias svc", "svc", "default", "", "", "kubectl get services -n 'default'"},
		{"alias nodes", "node", "", "", "", "kubectl get nodes -A"},
		{"one namespace", "pods", "kube-system", "", "", "kubectl get pods -n 'kube-system'"},
		{"one object in a namespace", "pods", "default", "web-1", "", "kubectl get pods -n 'default' 'web-1'"},
		{"one object in the context namespace", "pods", "", "web-1", "", "kubectl get pods 'web-1'"},
		{"deployment", "deploy", "", "", "", "kubectl get deployments -A"},
		{"kubeconfig path", "pods", "", "", "/root/.kube/config", "kubectl get pods -A --kubeconfig '/root/.kube/config'"},
		{"kubeconfig with a space", "nodes", "", "", "/home/my user/.kube/config", "kubectl get nodes -A --kubeconfig '/home/my user/.kube/config'"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := container.K8sGetCommand(tc.resource, tc.ns, tc.obj, tc.kube)
			if err != nil {
				t.Fatalf("K8sGetCommand: %v", err)
			}
			if got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

// Only the read-only kinds are allowed, and secrets/configmaps are absent on
// purpose: hufu-ssh is not a way to dump cluster credentials.
func TestK8sResourcesAllowlist(t *testing.T) {
	list := strings.Join(container.K8sResources, ",")
	for _, want := range []string{"pods", "services", "nodes", "deployments", "namespaces", "events"} {
		if !strings.Contains(list, want) {
			t.Fatalf("K8sResources %q misses %q", list, want)
		}
	}
	if _, err := container.K8sResource("secrets"); err == nil {
		t.Fatal("secrets must not be readable through this tool")
	}
	if _, err := container.K8sResource("configmaps"); err == nil {
		t.Fatal("configmaps must not be readable through this tool")
	}
	for _, bad := range []string{"", "pods;id", "pods -o jsonpath={.items}", "$(id)", "delete"} {
		if _, err := container.K8sResource(bad); err == nil {
			t.Errorf("K8sResource(%q) must fail", bad)
		}
		if _, err := container.K8sGetCommand(bad, "", "", ""); err == nil {
			t.Errorf("K8sGetCommand with resource %q must fail", bad)
		}
	}
	// The list is sorted, so two hosts of the same build describe it alike.
	if sorted := append([]string(nil), container.K8sResources...); !isSorted(sorted) {
		t.Fatalf("K8sResources is not sorted: %v", container.K8sResources)
	}
}

func isSorted(in []string) bool {
	for i := 1; i < len(in); i++ {
		if in[i-1] > in[i] {
			return false
		}
	}
	return true
}

// A namespace or object name is a Kubernetes name, not shell syntax: anything
// else is refused rather than quoted away.
func TestK8sGetCommandRefusesBadNames(t *testing.T) {
	badNamespaces := []string{"../..", "Default", "a b", "ns;id", "$(id)", "-A", strings.Repeat("a", 64), "a..b-"}
	for _, ns := range badNamespaces {
		if _, err := container.K8sGetCommand("pods", ns, "", ""); err == nil {
			t.Errorf("namespace %q must be refused", ns)
		}
	}
	badNames := []string{"../etc", "Web", "a b", "x;id", "$(id)", "--all-namespaces", strings.Repeat("a", 254)}
	for _, name := range badNames {
		if _, err := container.K8sGetCommand("pods", "default", name, ""); err == nil {
			t.Errorf("name %q must be refused", name)
		}
	}
}

// The kubeconfig is a path and nothing else: content is refused, and a path
// is quoted so it stays one argument.
func TestKubeconfigIsAPathOnly(t *testing.T) {
	content := "apiVersion: v1\nkind: Config\nclusters:\n- name: c\n  cluster:\n    server: https://10.0.0.1:6443\n"
	if err := container.ValidateKubeconfig(content); err == nil {
		t.Fatal("kubeconfig content must be refused")
	}
	if _, err := container.K8sGetCommand("pods", "", "", content); err == nil {
		t.Fatal("K8sGetCommand must refuse kubeconfig content")
	}
	for _, bad := range []string{"/root/.kube/config\nrm -rf /", "/root/.kube/config\r\nx", "a\x00b", "apiVersion: v1", "kind: Config", "clusters: []"} {
		if err := container.ValidateKubeconfig(bad); err == nil {
			t.Errorf("ValidateKubeconfig(%q) must fail", bad)
		}
	}
	if err := container.ValidateKubeconfig(""); err != nil {
		t.Fatalf("an empty path means the remote default: %v", err)
	}
	if err := container.ValidateKubeconfig("/root/.kube/config"); err != nil {
		t.Fatalf("a plain path must be accepted: %v", err)
	}
	// A quote in a path is escaped by Quote, so the value stays one argument
	// instead of ending its own quoting.
	got, err := container.K8sGetCommand("pods", "", "", "/tmp/a'b")
	if err != nil {
		t.Fatalf("K8sGetCommand: %v", err)
	}
	if !strings.Contains(got, `'\''`) {
		t.Fatalf("the quote was not escaped: %q", got)
	}
	if v, blocks, reviews := shellast.Decide(got, testPolicy); v != shellast.VerdictAllow {
		t.Fatalf("escaped kubeconfig path flagged: %v blocks=%v reviews=%v (%q)", v, blocks, reviews, got)
	}
}

func TestK8sCommandsPassShellast(t *testing.T) {
	cmds := []string{}
	for _, res := range container.K8sResources {
		cmd, err := container.K8sGetCommand(res, "", "", "")
		if err != nil {
			t.Fatalf("%s: %v", res, err)
		}
		cmds = append(cmds, cmd)
	}
	withPath, err := container.K8sGetCommand("pods", "kube-system", "coredns-1", "/root/.kube/config")
	if err != nil {
		t.Fatal(err)
	}
	cmds = append(cmds, withPath)
	for _, cmd := range cmds {
		if strings.ContainsAny(cmd, "$`") {
			t.Fatalf("%q contains a shell expansion", cmd)
		}
		if v, blocks, reviews := shellast.Decide(cmd, testPolicy); v != shellast.VerdictAllow {
			t.Fatalf("%q must not be flagged: %v blocks=%v reviews=%v", cmd, v, blocks, reviews)
		}
	}
}
