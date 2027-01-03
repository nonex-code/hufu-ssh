package gui

import (
	"fmt"
	"os"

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

// importSSHConfig merges ~/.ssh/config into the catalogue. Existing aliases are
// left alone. The file is read on this machine and each new host becomes one
// host_save.
//
// TODO(G2/G5): the server-side action host_import_sshconfig (one atomic edit,
// reading the server's own ~/.ssh/config) is pending; on this tree the hosts
// are saved one by one and their host_key (known_hosts) cannot travel in
// host_save yet, so an imported host starts on TOFU.
func (a *App) importSSHConfig() {
	cfg := a.config()
	if cfg == nil {
		a.flash = tr("agent 未就绪")
		a.flashStyle = flashWarning
		a.invalidate()
		return
	}

	entries, err := sshconfig.Load(sshconfig.DefaultPath())
	if err != nil {
		a.flash = tr("读取 ~/.ssh/config 失败：") + err.Error()
		a.flashStyle = flashWarning
		a.invalidate()
		return
	}
	if len(entries) == 0 {
		a.flash = tr("~/.ssh/config 里没有可导入的主机")
		a.flashStyle = flashWarning
		a.invalidate()
		return
	}

	a.flash = tr("正在导入…")
	a.flashStyle = flashInfo
	a.invalidate()

	work := &config.Config{Hosts: map[string]*config.Host{}}
	for k, v := range cfg.Hosts {
		work.Hosts[k] = v
	}
	added, skipped := mergeSSHConfig(work, entries)
	var fresh []string
	for alias := range work.Hosts {
		if cfg.Hosts[alias] == nil {
			fresh = append(fresh, alias)
		}
	}

	go func() {
		var err error
		for _, alias := range fresh {
			h := work.Hosts[alias]
			if err = a.configEdit(proto.ConfigEdit{
				Action: proto.ConfigHostSave, Alias: alias, Host: hostEditOf(h),
			}); err != nil {
				break
			}
		}
		a.onMain(func() {
			if err != nil {
				a.flash = tr("导入失败：") + err.Error()
				a.flashStyle = flashWarning
				a.invalidate()
				return
			}
			if added == 0 {
				a.flash = fmt.Sprintf(tr("没有新主机（%d 个已存在）"), skipped)
				a.flashStyle = flashWarning
			} else {
				a.flash = fmt.Sprintf(tr("导入了 %d 个主机，跳过 %d 个已存在的"), added, skipped)
				a.flashStyle = flashSuccess
			}
			a.refreshHosts()
			a.invalidate()
		})
	}()
}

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
