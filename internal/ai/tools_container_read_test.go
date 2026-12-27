package ai

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/go-gocel/gocel/admission"

	"github.com/nonex-code/hufu-ssh/internal/container"
	"github.com/nonex-code/hufu-ssh/internal/ipc"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

const (
	aiDockerInfoFixture = `Server:
 Containers: 5
  Running: 2
  Paused: 1
  Stopped: 2
 Images: 12
 Server Version: 24.0.7
 Storage Driver: overlay2
 Cgroup Driver: systemd
 Cgroup Version: 2
 Operating System: Ubuntu 22.04.3 LTS
 CPUs: 4
 Total Memory: 7.672GiB
`
	aiDockerDFFixture = `TYPE            TOTAL     ACTIVE    SIZE      RECLAIMABLE
Images          12        3         2.5GB     1.2GB (48%)
Containers      5         2         120.5MB   60.2MB (50%)
Local Volumes   3         1         200.3MB   200.3MB (100%)
`
	aiImageSearchFixture = "nginx\tOfficial build of Nginx.\t20137\ttrue\nbitnami/nginx\tBitnami\t78\tfalse\n"
	aiNetworksFixture    = "net1\tbridge\tbridge\nnet2\twebnet\tbridge\n"
	aiVolumesFixture     = "vol1\tlocal\nvol2\tlocal\n"
	aiConfigsFixture     = "cfgid1\tmycfg\t2024-05-01T10:00:00Z\n"
	aiClusterInfoFixture = `Kubernetes control plane is running at https://10.0.0.11:6443
CoreDNS is running at https://10.0.0.11:6443/api/v1/namespaces/kube-system/services/kube-dns:dns/proxy
`
	aiNodesFixture = `NAME      STATUS    ROLES           AGE   VERSION
node-1    Ready     control-plane   30d   v1.28.3
node-2    Ready     worker          30d   v1.28.3
node-3    NotReady  worker          2d    v1.27.2
`
	aiPodsFixture = `NAMESPACE     NAME          READY   STATUS    RESTARTS   AGE
default       web-1         1/1     Running   0          3d
kube-system   coredns-1     1/1     Running   0          30d
payments      redis-0       0/1     Failed    0          9d
`
)

func TestContainerReadToolsAreRegisteredAndReadOnly(t *testing.T) {
	names := map[string]bool{}
	callables := containerReadToolProvider(ipc.Endpoint{})
	for _, c := range callables {
		names[c.Name()] = true
		effects := c.Meta().Effects
		if len(effects) != 1 || effects[0] != admission.EffectRead {
			t.Fatalf("%s effects = %v, want only [read]", c.Name(), effects)
		}
	}
	for _, want := range []string{
		"ssh_container_image_search", "ssh_container_networks", "ssh_container_volumes",
		"ssh_container_configs", "ssh_container_info", "ssh_k8s_cluster",
	} {
		if !names[want] {
			t.Fatalf("missing %s", want)
		}
	}
	if len(names) != 6 || len(callables) != 6 {
		t.Fatalf("container read provider has %d names in %d callables: %v", len(names), len(callables), names)
	}
}

func TestContainerImageSearchUsesBuilderAndParses(t *testing.T) {
	ep, requests := containerAgent(t, func(req proto.Request) proto.Response {
		if req.Command[0] == container.ProbeCommand() {
			return execOK("have:docker\n")
		}
		return execOK(aiImageSearchFixture)
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	text, err := (&sshContainerImageSearchCallable{ep: ep}).Run(ctx, nil, `{"host":"web1","term":"nginx"}`)
	if err != nil {
		t.Fatalf("ssh_container_image_search: %v", err)
	}
	var got struct {
		OK      bool   `json:"ok"`
		Backend string `json:"backend"`
		Count   int    `json:"count"`
		Results []struct {
			Name     string `json:"name"`
			Stars    string `json:"stars"`
			Official bool   `json:"official"`
		} `json:"results"`
	}
	if err := json.Unmarshal([]byte(text), &got); err != nil {
		t.Fatalf("not JSON: %v (%s)", err, text)
	}
	if !got.OK || got.Backend != "docker" || got.Count != 2 || len(got.Results) != 2 {
		t.Fatalf("search = %+v (%s)", got, text)
	}
	if got.Results[0].Name != "nginx" || got.Results[0].Stars != "20137" || !got.Results[0].Official {
		t.Fatalf("first result = %+v", got.Results[0])
	}
	wantCmd, err := container.SearchImageCommand(container.BackendDocker, "nginx")
	if err != nil {
		t.Fatal(err)
	}
	reqs := requests()
	if len(reqs) != 2 {
		t.Fatalf("requests = %d, want probe + search", len(reqs))
	}
	if reqs[0].Command[0] != container.ProbeCommand() || reqs[1].Command[0] != wantCmd {
		t.Fatalf("commands = %q, %q; want probe, %q", reqs[0].Command[0], reqs[1].Command[0], wantCmd)
	}
	for _, r := range reqs {
		if r.RequireApproval {
			t.Fatalf("image search must not ask for approval: %+v", r)
		}
		if r.Source != proto.SourceAI || r.Tool != "ssh_container_image_search" {
			t.Fatalf("labels = %+v", r)
		}
	}

	// A shell metacharacter in the term is refused before any command is built.
	ep2, requests2 := containerAgent(t, func(req proto.Request) proto.Response {
		return execOK("have:docker\n")
	})
	if _, err := (&sshContainerImageSearchCallable{ep: ep2}).Run(ctx, nil, `{"host":"web1","term":"nginx; rm -rf /"}`); err == nil {
		t.Fatal("an injected search term was accepted")
	}
	for _, r := range requests2() {
		if len(r.Command) > 0 && r.Command[0] != container.ProbeCommand() {
			t.Fatalf("refused term still sent a search command: %q", r.Command[0])
		}
	}
}

func TestContainerNetworksVolumesConfigsBuildAndParse(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	ep, requests := containerAgent(t, func(req proto.Request) proto.Response {
		switch req.Command[0] {
		case container.ProbeCommand():
			return execOK("have:docker\n")
		default:
			switch req.Tool {
			case "ssh_container_networks":
				return execOK(aiNetworksFixture)
			case "ssh_container_volumes":
				return execOK(aiVolumesFixture)
			case "ssh_container_configs":
				return execOK(aiConfigsFixture)
			}
			return execOK("")
		}
	})
	text, err := (&sshContainerNetworksCallable{ep: ep}).Run(ctx, nil, `{"host":"web1"}`)
	if err != nil {
		t.Fatalf("ssh_container_networks: %v", err)
	}
	var nets struct {
		OK       bool `json:"ok"`
		Count    int  `json:"count"`
		Networks []struct {
			ID     string `json:"id"`
			Name   string `json:"name"`
			Driver string `json:"driver"`
		} `json:"networks"`
	}
	if err := json.Unmarshal([]byte(text), &nets); err != nil {
		t.Fatalf("not JSON: %v (%s)", err, text)
	}
	if !nets.OK || nets.Count != 2 || nets.Networks[1].Name != "webnet" {
		t.Fatalf("networks = %+v (%s)", nets, text)
	}

	text, err = (&sshContainerVolumesCallable{ep: ep}).Run(ctx, nil, `{"host":"web1"}`)
	if err != nil {
		t.Fatalf("ssh_container_volumes: %v", err)
	}
	var vols struct {
		OK      bool `json:"ok"`
		Count   int  `json:"count"`
		Volumes []struct {
			Name   string `json:"name"`
			Driver string `json:"driver"`
		} `json:"volumes"`
	}
	if err := json.Unmarshal([]byte(text), &vols); err != nil {
		t.Fatalf("not JSON: %v (%s)", err, text)
	}
	if !vols.OK || vols.Count != 2 || vols.Volumes[0].Name != "vol1" || vols.Volumes[0].Driver != "local" {
		t.Fatalf("volumes = %+v (%s)", vols, text)
	}

	text, err = (&sshContainerConfigsCallable{ep: ep}).Run(ctx, nil, `{"host":"web1"}`)
	if err != nil {
		t.Fatalf("ssh_container_configs: %v", err)
	}
	var cfgs struct {
		OK      bool `json:"ok"`
		Count   int  `json:"count"`
		Configs []struct {
			Name string `json:"name"`
		} `json:"configs"`
	}
	if err := json.Unmarshal([]byte(text), &cfgs); err != nil {
		t.Fatalf("not JSON: %v (%s)", err, text)
	}
	if !cfgs.OK || cfgs.Count != 1 || cfgs.Configs[0].Name != "mycfg" {
		t.Fatalf("configs = %+v (%s)", cfgs, text)
	}

	// Every command was the exported builder's, and none asked for approval.
	reqs := requests()
	wantCmds := map[string]string{}
	for _, want := range []func() (string, error){
		func() (string, error) { return container.NetworksCommand(container.BackendDocker) },
		func() (string, error) { return container.VolumesCommand(container.BackendDocker) },
		func() (string, error) { return container.ConfigsCommand(container.BackendDocker) },
	} {
		cmd, err := want()
		if err != nil {
			t.Fatal(err)
		}
		wantCmds[cmd] = cmd
	}
	seen := map[string]bool{}
	probes := 0
	for _, r := range reqs {
		if r.RequireApproval {
			t.Fatalf("resource reads must not ask for approval: %+v", r)
		}
		if r.Source != proto.SourceAI || r.Op != proto.OpExec {
			t.Fatalf("request = %+v", r)
		}
		if r.Command[0] == container.ProbeCommand() {
			probes++
			continue
		}
		if _, ok := wantCmds[r.Command[0]]; !ok {
			t.Fatalf("unexpected command %q", r.Command[0])
		}
		seen[r.Command[0]] = true
	}
	if probes != 3 {
		t.Fatalf("probes = %d, want one per call (3)", probes)
	}
	if len(seen) != 3 {
		t.Fatalf("built commands seen = %d, want 3: %v", len(seen), seen)
	}
}

func TestContainerInfoReadsInfoAndSystemDF(t *testing.T) {
	ep, requests := containerAgent(t, func(req proto.Request) proto.Response {
		switch req.Command[0] {
		case container.ProbeCommand():
			return execOK("have:docker\n")
		default:
			if cmds, _ := container.InfoCommand(container.BackendDocker); cmds == req.Command[0] {
				return execOK(aiDockerInfoFixture)
			}
			return execOK(aiDockerDFFixture)
		}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	text, err := (&sshContainerInfoCallable{ep: ep}).Run(ctx, nil, `{"host":"web1"}`)
	if err != nil {
		t.Fatalf("ssh_container_info: %v", err)
	}
	var got struct {
		OK        bool   `json:"ok"`
		Backend   string `json:"backend"`
		InfoEmpty bool   `json:"info_empty"`
		Info      struct {
			ServerVersion string `json:"ServerVersion"`
			StorageDriver string `json:"StorageDriver"`
			OS            string `json:"OS"`
		} `json:"info"`
		DiskUsage []struct {
			Type      string `json:"Type"`
			Total     string `json:"Total"`
			Size      string `json:"Size"`
			Percent   string `json:"Percent"`
			Reclaimed string `json:"Reclaimable"`
		} `json:"disk_usage"`
	}
	if err := json.Unmarshal([]byte(text), &got); err != nil {
		t.Fatalf("not JSON: %v (%s)", err, text)
	}
	if !got.OK || got.Backend != "docker" || got.InfoEmpty {
		t.Fatalf("info = %+v (%s)", got, text)
	}
	if got.Info.ServerVersion != "24.0.7" || got.Info.StorageDriver != "overlay2" ||
		got.Info.OS != "Ubuntu 22.04.3 LTS" {
		t.Fatalf("info fields = %+v", got.Info)
	}
	if len(got.DiskUsage) != 3 || got.DiskUsage[0].Type != "Images" || got.DiskUsage[0].Percent != "48%" {
		t.Fatalf("disk usage = %+v", got.DiskUsage)
	}
	infoCmd, _ := container.InfoCommand(container.BackendDocker)
	dfCmd, _ := container.SystemDFCommand(container.BackendDocker)
	var sawInfo, sawDF bool
	for _, r := range requests() {
		if r.RequireApproval {
			t.Fatalf("container info must not ask for approval: %+v", r)
		}
		if r.Source != proto.SourceAI {
			t.Fatalf("source = %q", r.Source)
		}
		switch r.Command[0] {
		case infoCmd:
			sawInfo = true
		case dfCmd:
			sawDF = true
		}
	}
	if !sawInfo || !sawDF {
		t.Fatalf("info=%v df=%v, want both built commands sent", sawInfo, sawDF)
	}
}

func TestK8sClusterReadsOverviewAndExplainsMissingKubectl(t *testing.T) {
	ep, requests := containerAgent(t, func(req proto.Request) proto.Response {
		switch req.Command[0] {
		case container.ProbeCommand():
			return execOK("have:kubectl\n")
		case container.ClusterInfoCommand:
			return execOK(aiClusterInfoFixture)
		case container.NodesCommand:
			return execOK(aiNodesFixture)
		case container.PodsAllCommand:
			return execOK(aiPodsFixture)
		}
		return execOK("")
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	text, err := (&sshK8sClusterCallable{ep: ep}).Run(ctx, nil, `{"host":"web1"}`)
	if err != nil {
		t.Fatalf("ssh_k8s_cluster: %v", err)
	}
	var got struct {
		OK           bool   `json:"ok"`
		Kubectl      bool   `json:"kubectl"`
		Reachable    bool   `json:"reachable"`
		ControlPlane string `json:"control_plane"`
		Nodes        struct {
			Total    int `json:"Total"`
			Ready    int `json:"Ready"`
			NotReady int `json:"NotReady"`
		} `json:"nodes"`
		Pods struct {
			Total   int `json:"Total"`
			Running int `json:"Running"`
			Failed  int `json:"Failed"`
		} `json:"pods"`
	}
	if err := json.Unmarshal([]byte(text), &got); err != nil {
		t.Fatalf("not JSON: %v (%s)", err, text)
	}
	if !got.OK || !got.Kubectl || !got.Reachable || got.ControlPlane != "https://10.0.0.11:6443" {
		t.Fatalf("cluster = %+v (%s)", got, text)
	}
	if got.Nodes.Total != 3 || got.Nodes.Ready != 2 || got.Nodes.NotReady != 1 {
		t.Fatalf("nodes = %+v", got.Nodes)
	}
	if got.Pods.Total != 3 || got.Pods.Running != 2 || got.Pods.Failed != 1 {
		t.Fatalf("pods = %+v", got.Pods)
	}
	cmds := map[string]bool{}
	for _, r := range requests() {
		if r.RequireApproval {
			t.Fatalf("k8s cluster read must not ask for approval: %+v", r)
		}
		if r.Source != proto.SourceAI || r.Tool != "ssh_k8s_cluster" {
			t.Fatalf("labels = %+v", r)
		}
		cmds[r.Command[0]] = true
	}
	for _, want := range []string{
		container.ProbeCommand(), container.ClusterInfoCommand,
		container.NodesCommand, container.PodsAllCommand,
	} {
		if !cmds[want] {
			t.Fatalf("command %q was not sent: %v", want, cmds)
		}
	}

	// No kubectl: a note, and nothing after the probe is sent.
	ep2, requests2 := containerAgent(t, func(req proto.Request) proto.Response {
		return execOK("have:docker\n")
	})
	text, err = (&sshK8sClusterCallable{ep: ep2}).Run(ctx, nil, `{"host":"web1"}`)
	if err != nil {
		t.Fatalf("k8s cluster without kubectl: %v", err)
	}
	var noKubectl struct {
		OK      bool   `json:"ok"`
		Kubectl bool   `json:"kubectl"`
		Note    string `json:"note"`
	}
	if err := json.Unmarshal([]byte(text), &noKubectl); err != nil {
		t.Fatalf("not JSON: %v (%s)", err, text)
	}
	if !noKubectl.OK || noKubectl.Kubectl || noKubectl.Note == "" {
		t.Fatalf("no-kubectl answer = %+v (%s)", noKubectl, text)
	}
	if n := len(requests2()); n != 1 {
		t.Fatalf("without kubectl %d requests were sent, want only the probe", n)
	}
}
