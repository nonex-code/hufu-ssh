package gui

import (
	"fmt"
	"os"
	"regexp"
	"strconv"

	"github.com/egoist/mygo/ui"

	"github.com/nonex-code/hufu-ssh/internal/config"
	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/sshconfig"
)

// favoriteOrder puts the starred connections first, then follows the saved
// bookmark order, then whatever is left in catalogue order.
func favoriteOrder(hosts []proto.HostInfo, order []string) []proto.HostInfo {
	byAlias := map[string]proto.HostInfo{}
	for _, h := range hosts {
		byAlias[h.Alias] = h
	}

	var sorted []proto.HostInfo
	seen := map[string]bool{}
	for _, alias := range order {
		if h, ok := byAlias[alias]; ok && !seen[alias] {
			sorted = append(sorted, h)
			seen[alias] = true
		}
	}
	for _, h := range hosts {
		if !seen[h.Alias] {
			sorted = append(sorted, h)
		}
	}

	out := make([]proto.HostInfo, 0, len(sorted))
	for _, h := range sorted {
		if h.Favorite {
			out = append(out, h)
		}
	}
	for _, h := range sorted {
		if !h.Favorite {
			out = append(out, h)
		}
	}
	return out
}

// bookmarkOrder is the saved bar order.
func (a *App) bookmarkOrder() []string {
	cfg := a.config()
	if cfg == nil {
		return nil
	}
	return cfg.Defaults.Bookmarks
}

func osUser() string {
	if v := os.Getenv("USER"); v != "" {
		return v
	}
	if v := os.Getenv("USERNAME"); v != "" {
		return v
	}
	return "root"
}

// importSSHConfig merges the server machine's ~/.ssh/config into the catalogue
// (the host_import_sshconfig action, G5): one config_edit that reads the file
// on the server, leaves an alias the catalogue already has alone, and reports
// how many it added and skipped.
func (a *App) importSSHConfig() {
	if a.client() == nil {
		a.flash = tr("agent 未就绪")
		a.flashStyle = flashWarning
		a.invalidate()
		return
	}

	a.flash = tr("正在导入…")
	a.flashStyle = flashInfo
	a.invalidate()

	go func() {
		summary, err := a.configEditResult(proto.ConfigEdit{Action: proto.ConfigHostImportSSHConfig})
		a.onMain(func() {
			if err != nil {
				a.flash = tr("导入失败：") + err.Error()
				a.flashStyle = flashWarning
				a.invalidate()
				return
			}
			added, skipped := sshConfigImportCounts(summary)
			switch {
			case added == 0 && skipped == 0:
				a.flash = tr("~/.ssh/config 里没有可导入的主机")
				a.flashStyle = flashWarning
			case added == 0:
				a.flash = fmt.Sprintf(tr("没有新主机（%d 个已存在）"), skipped)
				a.flashStyle = flashWarning
			default:
				a.flash = fmt.Sprintf(tr("导入了 %d 个主机，跳过 %d 个已存在的"), added, skipped)
				a.flashStyle = flashSuccess
			}
			a.refreshHosts()
			a.invalidate()
		})
	}()
}

// sshConfigImportCounts reads the counts out of the action's summary
// ("imported N host(s) from ssh config (skipped M existing)", or "no hosts in
// ssh config").
func sshConfigImportCounts(summary string) (added, skipped int) {
	if m := sshConfigImportRe.FindStringSubmatch(summary); m != nil {
		added, _ = strconv.Atoi(m[1])
		skipped, _ = strconv.Atoi(m[2])
	}
	return added, skipped
}

var sshConfigImportRe = regexp.MustCompile(`imported (\d+) host\(s\) from ssh config \(skipped (\d+) existing\)`)

// mergeSSHConfig adds the entries the catalogue does not already have.
func mergeSSHConfig(cfg *config.Config, entries []sshconfig.Entry) (added, skipped int) {
	for _, e := range entries {
		if _, exists := cfg.Hosts[e.Alias]; exists {
			skipped++
			continue
		}
		key := e.IdentityFile
		if key == "" {
			key = "~/.ssh/id_ed25519"
		}
		cfg.Hosts[e.Alias] = &config.Host{
			Addr: e.Address(),
			User: e.User,
			Auth: config.Auth{Type: "key", Key: key},
			// Hosts coming from ~/.ssh/config usually already have a known_hosts
			// entry, so verifying against it avoids a prompt. When the file is
			// missing the daemon falls back to first use anyway.
			HostKey: config.HostKeyKnownHosts,
			Group:   "ssh-config",
		}
		added++
	}
	return added, skipped
}

func (a *App) flashLine(c *ui.Context, t *ui.Theme) {
	if a.flash == "" {
		return
	}
	color := t.TextMuted
	switch a.flashStyle {
	case flashWarning:
		color = t.Warning
	case flashSuccess:
		color = t.Success
	}
	ui.Text(c, a.flash).FontSize(fontSmall).TextColor(color)
}
