package container

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// The M2 cluster surface (#264 item 4): read-only logs and describe, and the
// three changing verbs that cover the everyday operations — scale, rollout
// restart and delete. Everything is still one kubectl argv built here, with
// the same rules as ssh_k8s_get: names are validated (never quoted into a
// flag), the kubeconfig is a path only, and secrets/configmaps stay out of
// every allowlist.

// K8sScalable, K8sRolloutable and K8sDeletable are the kinds each changing
// verb accepts, canonical and sorted. namespaces and nodes are not deletable
// through this tool on purpose: one wrong `kubectl delete namespace` takes a
// whole cluster's workload with it, and a node delete is an infrastructure
// action, not a container one.
var (
	K8sScalable    = []string{"deployments", "replicasets", "statefulsets"}
	K8sRolloutable = []string{"daemonsets", "deployments", "statefulsets"}
	K8sDeletable   = []string{"cronjobs", "daemonsets", "deployments", "jobs", "pods", "replicasets", "services", "statefulsets"}
)

// k8sLabelRe is the stricter DNS-1123 label a namespace or container name
// follows (no dots).
var k8sLabelRe = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`)

func validateK8sLabel(what, v string, max int) error {
	if len(v) > max {
		return fmt.Errorf("container: %s %q is longer than %d characters", what, v, max)
	}
	if !k8sLabelRe.MatchString(v) {
		return fmt.Errorf("container: refusing %s %q: a Kubernetes label is lower case letters, digits and '-', starting and ending with a letter or digit", what, v)
	}
	return nil
}

// k8sObjectName validates the one object a changing verb targets. An empty
// name is refused: without it kubectl would act on every object of the kind
// (or need --all/selectors, which this surface never passes).
func k8sObjectName(what, name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", fmt.Errorf("container: a %s name is required", what)
	}
	if err := validateK8sName(what, name, 253); err != nil {
		return "", err
	}
	return name, nil
}

// k8sNamespaceFlags appends the optional -n '<ns>' and --kubeconfig '<path>'
// to a kubectl command that operates on one namespace.
func k8sNamespaceFlags(cmd, namespace, kubeconfig string) (string, error) {
	if ns := strings.TrimSpace(namespace); ns != "" {
		if err := validateK8sLabel("namespace", ns, 63); err != nil {
			return "", err
		}
		cmd += " -n " + Quote(ns)
	}
	if kc := strings.TrimSpace(kubeconfig); kc != "" {
		if err := ValidateKubeconfig(kc); err != nil {
			return "", err
		}
		cmd += " --kubeconfig " + Quote(kc)
	}
	return cmd, nil
}

// K8sLogsCommand builds `kubectl logs <pod> [-n '<ns>'] [-c '<container>']
// --tail N [--kubeconfig '<path>']`. Read-only, like the container log read:
// the tail is kept because the newest lines are the ones a caller wants.
func K8sLogsCommand(pod, namespace, containerName string, tail int, kubeconfig string) (string, error) {
	pod = strings.TrimSpace(pod)
	if pod == "" {
		return "", fmt.Errorf("container: a pod name is required")
	}
	if err := validateK8sName("pod", pod, 253); err != nil {
		return "", err
	}
	cmd := "kubectl logs " + Quote(pod)
	if c := strings.TrimSpace(containerName); c != "" {
		if err := validateK8sLabel("container", c, 63); err != nil {
			return "", err
		}
		cmd += " -c " + Quote(c)
	}
	cmd += " --tail " + strconv.Itoa(NormalizeTail(tail))
	return k8sNamespaceFlags(cmd, namespace, kubeconfig)
}

// K8sDescribeCommand builds `kubectl describe <resource> <name> [-n '<ns>']
// [--kubeconfig '<path>']` for the kinds ssh_k8s_get can read.
func K8sDescribeCommand(resource, name, namespace, kubeconfig string) (string, error) {
	res, err := K8sResource(resource)
	if err != nil {
		return "", err
	}
	name, err = k8sObjectName("object", name)
	if err != nil {
		return "", err
	}
	return k8sNamespaceFlags("kubectl describe "+res+" "+Quote(name), namespace, kubeconfig)
}

// k8sVerbResource checks that a changing verb applies to the kind. An unknown
// kind gets the full allowlist in the message so a model can correct itself.
func k8sVerbResource(resource string, allowed []string, verb string) (string, error) {
	res, err := K8sResource(resource)
	if err != nil {
		return "", err
	}
	for _, a := range allowed {
		if a == res {
			return res, nil
		}
	}
	return "", fmt.Errorf("container: %s does not apply to %q (allowed: %s)", verb, resource, strings.Join(allowed, ", "))
}

// K8sScaleCommand builds `kubectl scale <resource>/<name> --replicas=N
// [-n '<ns>'] [--kubeconfig '<path>']`. The name is validated DNS-1123, so
// <resource>/<name> is one safe argv word without further quoting.
func K8sScaleCommand(resource, name, namespace string, replicas int, kubeconfig string) (string, error) {
	if replicas < 0 || replicas > 1000 {
		return "", fmt.Errorf("container: replicas must be between 0 and 1000 (got %d)", replicas)
	}
	res, err := k8sVerbResource(resource, K8sScalable, "scale")
	if err != nil {
		return "", err
	}
	name, err = k8sObjectName("object", name)
	if err != nil {
		return "", err
	}
	cmd := "kubectl scale " + res + "/" + name + " --replicas=" + strconv.Itoa(replicas)
	return k8sNamespaceFlags(cmd, namespace, kubeconfig)
}

// K8sRolloutRestartCommand builds `kubectl rollout restart
// <resource>/<name> [-n '<ns>'] [--kubeconfig '<path>']`.
func K8sRolloutRestartCommand(resource, name, namespace, kubeconfig string) (string, error) {
	res, err := k8sVerbResource(resource, K8sRolloutable, "rollout restart")
	if err != nil {
		return "", err
	}
	name, err = k8sObjectName("object", name)
	if err != nil {
		return "", err
	}
	return k8sNamespaceFlags("kubectl rollout restart "+res+"/"+name, namespace, kubeconfig)
}

// K8sDeleteCommand builds `kubectl delete <resource>/<name> [-n '<ns>']
// [--kubeconfig '<path>']`. One object per call, by name, with no --force, no
// --all and no selector: the tool cannot be pointed at a set of objects.
func K8sDeleteCommand(resource, name, namespace, kubeconfig string) (string, error) {
	res, err := k8sVerbResource(resource, K8sDeletable, "delete")
	if err != nil {
		return "", err
	}
	name, err = k8sObjectName("object", name)
	if err != nil {
		return "", err
	}
	return k8sNamespaceFlags("kubectl delete "+res+"/"+name, namespace, kubeconfig)
}

// K8sWritePlan is the plan the AI tool, the MCP tool and the CLI show before a
// changing kubectl verb runs. checked says whether the read-only get guard ran
// and found says what it saw.
func K8sWritePlan(action, cmd string, checked, found bool) []string {
	lines := []string{cmd}
	switch strings.ToLower(strings.TrimSpace(action)) {
	case "scale":
		lines = append(lines, "只读检查：先确认对象存在（kubectl get）；执行需要人工审批，副本数由控制器收敛")
	case "rollout_restart":
		lines = append(lines, "滚动重启：控制器逐个替换 Pod，不删除 PVC；执行需要人工审批")
	case "delete":
		lines = append(lines, "只删除这一个对象（不带 --force / --all / 选择器）；执行需要人工审批")
	default:
		lines = append(lines, "只读检查：先确认对象存在；执行需要人工审批")
	}
	if checked {
		if found {
			lines = append(lines, "只读检查：对象存在")
		} else {
			lines = append(lines, "只读检查：对象不存在或无法读取（kubectl get 非 0）")
		}
	}
	return lines
}

// K8sWriteActions are the three changing cluster verbs M2 exposes.
var K8sWriteActions = []string{"scale", "rollout_restart", "delete"}
