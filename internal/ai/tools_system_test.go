package ai

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/go-gocel/gocel/admission"

	"github.com/nonex-code/hufu-ssh/internal/cronjobs"
	"github.com/nonex-code/hufu-ssh/internal/firewall"
	"github.com/nonex-code/hufu-ssh/internal/ipc"
	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/systemd"
)

const (
	systemTimersFixture = `NEXT                        LEFT          LAST                        PASSED       UNIT                         ACTIVATES
Mon 2024-06-03 06:00:00 UTC 5h 12min      Mon 2024-06-03 00:00:00 UTC 42min ago    logrotate.timer              logrotate.service
Mon 2024-06-03 00:30:00 UTC 12min 10s left Sun 2024-06-02 00:30:00 UTC 5h 30min ago systemd-tmpfiles-clean.timer systemd-tmpfiles-clean.service
n/a                         n/a           n/a                         n/a          fstrim.timer                 fstrim.service

3 timers listed.
`
	systemListFixture = `ssh.service                loaded active running OpenBSD Secure Shell server
nginx.service              loaded failed failed  A high performance web server and a reverse proxy server
cron.service               loaded active running Regular background program processing daemon
dbus.socket                loaded active running D-Bus System Message Bus
`
	firewallUfwProbeFixture = `## hufu-fw:firewalld
installed=0
## hufu-fw:ufw
installed=1
rc=0
out=Status: active
service=active
## hufu-fw:nftables
installed=0
## hufu-fw:iptables
installed=1
rc=0
out=-P INPUT ACCEPT
rules=0
## hufu-fw:end
`
	firewallUfwRulesFixture = `Status: active
Default: deny (incoming), allow (outgoing), disabled (routed)
To                         Action      From
--                         ------      ----
22/tcp                     ALLOW IN    Anywhere
`
)

func TestSystemToolsAreRegisteredAndReadOnly(t *testing.T) {
	names := map[string]bool{}
	callables := systemToolProvider(ipc.Endpoint{})
	for _, c := range callables {
		names[c.Name()] = true
		// Every tool in this batch is a read: no write or exec effect is
		// allowed here, otherwise the model would be offered a change it
		// cannot make.
		effects := c.Meta().Effects
		if len(effects) != 1 || effects[0] != admission.EffectRead {
			t.Fatalf("%s effects = %v, want only [read]", c.Name(), effects)
		}
	}
	for _, want := range []string{
		"ssh_crontab", "ssh_timers", "ssh_firewall",
		"ssh_services", "ssh_service_show", "ssh_service_journal",
	} {
		if !names[want] {
			t.Fatalf("missing %s", want)
		}
	}
	if len(names) != 6 || len(callables) != 6 {
		t.Fatalf("system provider has %d names in %d callables: %v", len(names), len(callables), names)
	}
}

func TestSSHCrontabReadsAndParses(t *testing.T) {
	ep, requests := containerAgent(t, func(req proto.Request) proto.Response {
		return execOK("SHELL=/bin/bash\n0 3 * * * /usr/local/bin/backup.sh\n*/5 * * * * /usr/bin/echo hi\n")
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	text, err := (&sshCrontabCallable{ep: ep}).Run(ctx, nil, `{"host":"web1"}`)
	if err != nil {
		t.Fatalf("ssh_crontab: %v", err)
	}
	var got struct {
		OK      bool `json:"ok"`
		None    bool `json:"none"`
		Count   int  `json:"count"`
		Entries []struct {
			Line    int    `json:"line"`
			Minute  string `json:"minute"`
			Hour    string `json:"hour"`
			Command string `json:"command"`
		} `json:"entries"`
		Lines []string `json:"lines"`
	}
	if err := json.Unmarshal([]byte(text), &got); err != nil {
		t.Fatalf("ssh_crontab is not JSON: %v (%s)", err, text)
	}
	if !got.OK || got.None || got.Count != 2 || len(got.Entries) != 2 {
		t.Fatalf("crontab = %+v (%s)", got, text)
	}
	if got.Entries[0].Minute != "0" || got.Entries[0].Hour != "3" ||
		got.Entries[0].Command != "/usr/local/bin/backup.sh" {
		t.Fatalf("first entry = %+v", got.Entries[0])
	}
	if len(got.Lines) != 3 {
		t.Fatalf("lines = %d, want 3", len(got.Lines))
	}
	reqs := requests()
	if len(reqs) != 1 {
		t.Fatalf("requests = %d, want 1", len(reqs))
	}
	req := reqs[0]
	if len(req.Command) != 1 || req.Command[0] != cronjobs.ListCrontabCommand {
		t.Fatalf("command = %q, want %q", req.Command, cronjobs.ListCrontabCommand)
	}
	if req.Source != proto.SourceAI || req.Tool != "ssh_crontab" || req.Op != proto.OpExec {
		t.Fatalf("request = %+v", req)
	}
	if req.RequireApproval {
		t.Fatalf("a crontab read must not ask for approval: %+v", req)
	}
}

func TestSSHCrontabNoCrontabIsEmptyNotAFailure(t *testing.T) {
	one := 1
	ep, _ := containerAgent(t, func(req proto.Request) proto.Response {
		return proto.Response{OK: true, Action: req.Op, Host: req.Host, ExitCode: &one,
			Stderr: "no crontab for deploy\n"}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	text, err := (&sshCrontabCallable{ep: ep}).Run(ctx, nil, `{"host":"web1"}`)
	if err != nil {
		t.Fatalf("no crontab must be an empty answer, got %v", err)
	}
	var got struct {
		OK    bool `json:"ok"`
		None  bool `json:"none"`
		Count int  `json:"count"`
	}
	if err := json.Unmarshal([]byte(text), &got); err != nil {
		t.Fatalf("not JSON: %v (%s)", err, text)
	}
	if !got.OK || !got.None || got.Count != 0 {
		t.Fatalf("no-crontab answer = %+v (%s)", got, text)
	}
}

func TestSSHTimersListsAndExplainsNoSystemd(t *testing.T) {
	ep, requests := containerAgent(t, func(req proto.Request) proto.Response {
		return execOK(systemTimersFixture)
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	text, err := (&sshTimersCallable{ep: ep}).Run(ctx, nil, `{"host":"web1"}`)
	if err != nil {
		t.Fatalf("ssh_timers: %v", err)
	}
	var got struct {
		OK     bool `json:"ok"`
		Count  int  `json:"count"`
		Timers []struct {
			Unit      string `json:"unit"`
			Activates string `json:"activates"`
		} `json:"timers"`
	}
	if err := json.Unmarshal([]byte(text), &got); err != nil {
		t.Fatalf("ssh_timers is not JSON: %v (%s)", err, text)
	}
	if !got.OK || got.Count != 3 || len(got.Timers) != 3 {
		t.Fatalf("timers = %+v (%s)", got, text)
	}
	if got.Timers[0].Unit != "logrotate.timer" || got.Timers[0].Activates != "logrotate.service" {
		t.Fatalf("first timer = %+v", got.Timers[0])
	}
	reqs := requests()
	if len(reqs) != 1 || reqs[0].Command[0] != cronjobs.ListTimersCommand {
		t.Fatalf("requests = %+v, want the ListTimersCommand", reqs)
	}
	if reqs[0].RequireApproval {
		t.Fatalf("a timers read must not ask for approval: %+v", reqs[0])
	}

	// A host without systemd is explained, not failed.
	ep2, _ := containerAgent(t, func(req proto.Request) proto.Response {
		return execOK("System has not been booted with systemd as init system (PID 1). Can't operate.\n")
	})
	text, err = (&sshTimersCallable{ep: ep2}).Run(ctx, nil, `{"host":"web1"}`)
	if err != nil {
		t.Fatalf("no-systemd timers: %v", err)
	}
	var note struct {
		OK    bool   `json:"ok"`
		Count int    `json:"count"`
		Note  string `json:"note"`
	}
	if err := json.Unmarshal([]byte(text), &note); err != nil {
		t.Fatalf("not JSON: %v (%s)", err, text)
	}
	if !note.OK || note.Count != 0 || note.Note == "" {
		t.Fatalf("no-systemd answer = %+v (%s)", note, text)
	}
}

func TestSSHFirewallProbesThenReadsSelectedBackend(t *testing.T) {
	ep, requests := containerAgent(t, func(req proto.Request) proto.Response {
		switch req.Command[0] {
		case firewall.ProbeCommand:
			return execOK(firewallUfwProbeFixture)
		case firewall.ReadCommand(firewall.Ufw):
			return execOK(firewallUfwRulesFixture)
		default:
			return execOK("")
		}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	text, err := (&sshFirewallCallable{ep: ep}).Run(ctx, nil, `{"host":"web1"}`)
	if err != nil {
		t.Fatalf("ssh_firewall: %v", err)
	}
	var got struct {
		OK      bool   `json:"ok"`
		Backend string `json:"backend"`
		Probed  bool   `json:"probed"`
		Rules   struct {
			Backend  string `json:"Backend"`
			Parsed   bool   `json:"Parsed"`
			Status   string `json:"Status"`
			UfwRules []struct {
				To     string `json:"To"`
				Action string `json:"Action"`
			} `json:"UfwRules"`
		} `json:"rules"`
	}
	if err := json.Unmarshal([]byte(text), &got); err != nil {
		t.Fatalf("ssh_firewall is not JSON: %v (%s)", err, text)
	}
	if !got.OK || got.Backend != firewall.Ufw || !got.Probed {
		t.Fatalf("firewall answer = %+v (%s)", got, text)
	}
	if !got.Rules.Parsed || got.Rules.Status != "active" || len(got.Rules.UfwRules) != 1 {
		t.Fatalf("rules = %+v", got.Rules)
	}
	reqs := requests()
	if len(reqs) != 2 {
		t.Fatalf("requests = %d, want probe then read", len(reqs))
	}
	if reqs[0].Command[0] != firewall.ProbeCommand {
		t.Fatalf("first command = %q, want ProbeCommand", reqs[0].Command[0])
	}
	if reqs[1].Command[0] != firewall.ReadCommand(firewall.Ufw) {
		t.Fatalf("second command = %q, want %q", reqs[1].Command[0], firewall.ReadCommand(firewall.Ufw))
	}
	for _, r := range reqs {
		if r.RequireApproval {
			t.Fatalf("a firewall read must not ask for approval: %+v", r)
		}
		if r.Source != proto.SourceAI || r.Tool != "ssh_firewall" {
			t.Fatalf("request labels = %+v", r)
		}
	}
}

func TestSSHFirewallExplicitBackendSkipsProbeAndRefusesUnknown(t *testing.T) {
	ep, requests := containerAgent(t, func(req proto.Request) proto.Response {
		return execOK("Status: inactive\n")
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if _, err := (&sshFirewallCallable{ep: ep}).Run(ctx, nil, `{"host":"web1","backend":"ufw"}`); err != nil {
		t.Fatalf("explicit backend: %v", err)
	}
	reqs := requests()
	if len(reqs) != 1 || reqs[0].Command[0] != firewall.ReadCommand(firewall.Ufw) {
		t.Fatalf("explicit backend requests = %+v", reqs)
	}

	// An unknown backend is refused before anything is sent.
	ep2, requests2 := containerAgent(t, func(req proto.Request) proto.Response {
		return execOK("")
	})
	if _, err := (&sshFirewallCallable{ep: ep2}).Run(ctx, nil, `{"host":"web1","backend":"pf"}`); err == nil {
		t.Fatal("unknown firewall backend was accepted")
	}
	if n := len(requests2()); n != 0 {
		t.Fatalf("unknown backend sent %d requests, want 0", n)
	}
}

func TestSSHServicesListsFailedFirstAndFilters(t *testing.T) {
	ep, requests := containerAgent(t, func(req proto.Request) proto.Response {
		return execOK(systemListFixture)
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	text, err := (&sshServicesCallable{ep: ep}).Run(ctx, nil, `{"host":"web1"}`)
	if err != nil {
		t.Fatalf("ssh_services: %v", err)
	}
	var got struct {
		OK       bool `json:"ok"`
		Count    int  `json:"count"`
		Failed   int  `json:"failed"`
		Services []struct {
			Unit   string `json:"unit"`
			Active string `json:"active"`
			Failed bool   `json:"failed"`
		} `json:"services"`
	}
	if err := json.Unmarshal([]byte(text), &got); err != nil {
		t.Fatalf("ssh_services is not JSON: %v (%s)", err, text)
	}
	if !got.OK || got.Count != 4 || got.Failed != 1 {
		t.Fatalf("services = %+v (%s)", got, text)
	}
	if got.Services[0].Unit != "nginx.service" || !got.Services[0].Failed {
		t.Fatalf("failed unit must sort first: %+v", got.Services)
	}
	reqs := requests()
	if len(reqs) != 1 || reqs[0].Command[0] != systemd.ListCommand {
		t.Fatalf("requests = %+v, want ListCommand", reqs)
	}
	if reqs[0].RequireApproval {
		t.Fatalf("listing services must not ask for approval: %+v", reqs[0])
	}

	// The query filter keeps only matching units.
	ep2, _ := containerAgent(t, func(req proto.Request) proto.Response {
		return execOK(systemListFixture)
	})
	text, err = (&sshServicesCallable{ep: ep2}).Run(ctx, nil, `{"host":"web1","query":"NGINX"}`)
	if err != nil {
		t.Fatalf("filtered ssh_services: %v", err)
	}
	if err := json.Unmarshal([]byte(text), &got); err != nil {
		t.Fatalf("not JSON: %v (%s)", err, text)
	}
	if got.Count != 1 || got.Services[0].Unit != "nginx.service" {
		t.Fatalf("filtered = %+v (%s)", got, text)
	}
}

func TestSSHServiceShowAndJournalUseSystemdBuilders(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	showCmd, err := systemd.ShowCommand("nginx.service")
	if err != nil {
		t.Fatal(err)
	}
	ep, requests := containerAgent(t, func(req proto.Request) proto.Response {
		switch req.Command[0] {
		case showCmd:
			return execOK("Id=nginx.service\nActiveState=failed\nSubState=failed\nMainPID=0\nUnitFileState=enabled\n")
		default:
			return execOK("Jun 03 06:00:00 host nginx[1]: started\n")
		}
	})
	text, err := (&sshServiceShowCallable{ep: ep}).Run(ctx, nil, `{"host":"web1","unit":"nginx.service"}`)
	if err != nil {
		t.Fatalf("ssh_service_show: %v", err)
	}
	var show struct {
		OK         bool              `json:"ok"`
		Unit       string            `json:"unit"`
		Properties map[string]string `json:"properties"`
	}
	if err := json.Unmarshal([]byte(text), &show); err != nil {
		t.Fatalf("ssh_service_show is not JSON: %v (%s)", err, text)
	}
	if !show.OK || show.Unit != "nginx.service" || show.Properties["ActiveState"] != "failed" ||
		show.Properties["MainPID"] != "0" {
		t.Fatalf("show = %+v (%s)", show, text)
	}

	out, err := (&sshServiceJournalCallable{ep: ep}).Run(ctx, nil, `{"host":"web1","unit":"nginx.service"}`)
	if err != nil {
		t.Fatalf("ssh_service_journal: %v", err)
	}
	if !strings.Contains(out, "nginx[1]: started") {
		t.Fatalf("journal = %q", out)
	}
	reqs := requests()
	if len(reqs) != 2 {
		t.Fatalf("requests = %d, want show then journal", len(reqs))
	}
	if reqs[0].Command[0] != showCmd {
		t.Fatalf("show command = %q", reqs[0].Command[0])
	}
	journalCmd, err := systemd.JournalCommand("nginx.service")
	if err != nil {
		t.Fatal(err)
	}
	if reqs[1].Command[0] != journalCmd {
		t.Fatalf("journal command = %q, want %q", reqs[1].Command[0], journalCmd)
	}
	for _, r := range reqs {
		if r.RequireApproval {
			t.Fatalf("service reads must not ask for approval: %+v", r)
		}
		if r.Source != proto.SourceAI {
			t.Fatalf("source = %q", r.Source)
		}
	}

	// A unit name outside systemd's whitelist is refused before any command.
	ep2, requests2 := containerAgent(t, func(req proto.Request) proto.Response { return execOK("") })
	if _, err := (&sshServiceShowCallable{ep: ep2}).Run(ctx, nil, `{"host":"web1","unit":"nginx.service; rm -rf /"}`); err == nil {
		t.Fatal("an injected unit name was accepted")
	}
	if _, err := (&sshServiceJournalCallable{ep: ep2}).Run(ctx, nil, `{"host":"web1","unit":"nginx.service; rm -rf /"}`); err == nil {
		t.Fatal("an injected unit name was accepted by the journal tool")
	}
	if n := len(requests2()); n != 0 {
		t.Fatalf("refused unit names sent %d requests, want 0", n)
	}
}
