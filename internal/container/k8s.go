package container

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// k8sAliases maps what a caller types to the canonical kubectl resource name.
// Only the kinds in K8sResources are accepted: a read tool that takes an
// arbitrary resource string would also read `secrets`, and hufu-ssh should not
// be a way to dump cluster credentials (plan-12 §4.2).
var k8sAliases = map[string]string{
	"pod": "pods", "pods": "pods", "po": "pods",
	"svc": "services", "service": "services", "services": "services",
	"node": "nodes", "nodes": "nodes", "no": "nodes",
	"deploy": "deployments", "deployment": "deployments", "deployments": "deployments",
	"statefulset": "statefulsets", "statefulsets": "statefulsets",
	"daemonset": "daemonsets", "daemonsets": "daemonsets",
	"job": "jobs", "jobs": "jobs",
	"cronjob": "cronjobs", "cronjobs": "cronjobs",
	"namespace": "namespaces", "namespaces": "namespaces", "ns": "namespaces",
	"event": "events", "events": "events", "ev": "events",
	"replicaset": "replicasets", "replicasets": "replicasets", "rs": "replicasets",
}

// K8sResources lists the resources ssh_k8s_get reads, canonical and sorted.
// Deliberately absent: secrets, configmaps (both print values that are often
// credentials) and anything that writes.
var K8sResources = func() []string {
	out := make([]string, 0, len(k8sAliases))
	seen := map[string]bool{}
	for _, v := range k8sAliases {
		if !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	sort.Strings(out)
	return out
}()

// K8sResource maps a typed or aliased resource to its canonical kubectl name.
func K8sResource(resource string) (string, error) {
	key := strings.ToLower(strings.TrimSpace(resource))
	if key == "" {
		return "", fmt.Errorf("container: resource is required (one of: %s)", strings.Join(K8sResources, ", "))
	}
	if canonical, ok := k8sAliases[key]; ok {
		return canonical, nil
	}
	return "", fmt.Errorf("container: resource %q is not read by this tool (allowed: %s)", resource, strings.Join(K8sResources, ", "))
}

// k8sNameRe is the DNS-1123 shape of a namespace or object name. Anything
// else is refused instead of quoted, so `kubectl get pods -n ../..` and
// `--all-namespaces` spelled as a namespace never reach the command line.
var k8sNameRe = regexp.MustCompile(`^[a-z0-9]([-a-z0-9.]*[a-z0-9])?$`)

func validateK8sName(what, v string, max int) error {
	if len(v) > max {
		return fmt.Errorf("container: %s %q is longer than %d characters", what, v, max)
	}
	if !k8sNameRe.MatchString(v) {
		return fmt.Errorf("container: refusing %s %q: a Kubernetes name is lower case letters, digits, '-' and '.', starting and ending with a letter or digit", what, v)
	}
	return nil
}

// ValidateKubeconfig checks the one thing hufu-ssh may carry for a cluster: a
// path. hufu-ssh never reads, stores, caches or sends a kubeconfig's content —
// the remote kubectl opens its own file — so a value that looks like content
// (a newline, a NUL, a YAML "key: value" line, apiVersion/kind) is refused
// here and the string only ever reaches argv.
func ValidateKubeconfig(path string) error {
	path = strings.TrimSpace(path)
	if path == "" {
		return nil
	}
	if len(path) > 4096 {
		return fmt.Errorf("container: kubeconfig path is longer than 4096 characters")
	}
	if strings.ContainsAny(path, "\x00\r\n") {
		return fmt.Errorf("container: kubeconfig must be a path; a kubeconfig content (newline or NUL) is never accepted")
	}
	lower := strings.ToLower(path)
	for _, content := range []string{": ", "apiVersion:", "kind:", "clusters:", "users:", "contexts:"} {
		if strings.Contains(lower, strings.ToLower(content)) {
			return fmt.Errorf("container: kubeconfig must be a path, not a content (found %q)", content)
		}
	}
	return nil
}

// K8sGetCommand builds the one read-only cluster command M2 offers:
//
//	kubectl get <resource> [-A | -n '<namespace>'] ['<name>'] [--kubeconfig '<path>']
//
// An empty namespace (or "all") asks for every namespace with -A, except when
// a single object name is given: `kubectl get pods -A <name>` is not valid,
// so a named object uses the context's namespace unless one was given.
func K8sGetCommand(resource, namespace, name, kubeconfig string) (string, error) {
	res, err := K8sResource(resource)
	if err != nil {
		return "", err
	}
	// A Kubernetes namespace is lower case by definition: no lower-casing
	// here, so "Default" is refused instead of silently reading "default".
	ns := strings.TrimSpace(namespace)
	name = strings.TrimSpace(name)
	if name != "" {
		if err := validateK8sName("name", name, 253); err != nil {
			return "", err
		}
	}
	cmd := "kubectl get " + res
	allNS := ns == "" || ns == "all" || ns == "*"
	switch {
	case allNS && name == "":
		cmd += " -A"
	case !allNS:
		if err := validateK8sLabel("namespace", ns, 63); err != nil {
			return "", err
		}
		cmd += " -n " + Quote(ns)
	}
	if name != "" {
		cmd += " " + Quote(name)
	}
	if kubeconfig = strings.TrimSpace(kubeconfig); kubeconfig != "" {
		if err := ValidateKubeconfig(kubeconfig); err != nil {
			return "", err
		}
		cmd += " --kubeconfig " + Quote(kubeconfig)
	}
	return cmd, nil
}
