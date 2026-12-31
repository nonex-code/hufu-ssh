package gui

import (
	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/runbook"
)

// serverData is what the window read from one server: its host catalogue, the
// audit trail path its catalogue named and the tail read from that file, and
// the user runbooks its script library holds. Every field is that server's own
// — a connection's loadCatalogue lands in its own entry (rc.ownerID()), never
// in whichever server happens to be in front — so switching servers shows the
// other server's data instead of keeping the last one's.
//
// It is guarded by a.mu: connections load it from their own goroutines and the
// audit ticker reads the files.
type serverData struct {
	hosts        []proto.HostInfo
	auditPath    string
	activity     []auditEntry
	userRunbooks []runbook.Entry
}

// dropServerData forgets everything the window read from one server (its
// hosts, its audit trail and its user runbooks): a server that is no longer
// paired can never be shown again, and pairing the same address anew must not
// show the old catalogue in the meantime.
func (a *App) dropServerData(serverID string) {
	a.mu.Lock()
	delete(a.data, serverID)
	a.mu.Unlock()
}

// dataLocked is one server's entry, created on first use. Caller holds a.mu.
func (a *App) dataLocked(serverID string) *serverData {
	if a.data == nil {
		a.data = map[string]*serverData{}
	}
	d := a.data[serverID]
	if d == nil {
		d = &serverData{}
		a.data[serverID] = d
	}
	return d
}

// hostsOf is the host catalogue the window holds for one server (a copy).
func (a *App) hostsOf(serverID string) []proto.HostInfo {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.hostsLocked(serverID)
}

func (a *App) hostsLocked(serverID string) []proto.HostInfo {
	if a.data == nil || a.data[serverID] == nil {
		return nil
	}
	return append([]proto.HostInfo(nil), a.data[serverID].hosts...)
}

// setHostsFor lands one server's host list. Temporary connections stay out of
// it: they are the tab strip's own, and editing or deleting a host that is not
// in the catalogue would be wrong.
func (a *App) setHostsFor(serverID string, list []proto.HostInfo) {
	kept := make([]proto.HostInfo, 0, len(list))
	for _, h := range list {
		if !h.Temporary {
			kept = append(kept, h)
		}
	}
	a.mu.Lock()
	a.dataLocked(serverID).hosts = kept
	a.mu.Unlock()
}

// setHosts lands the host list of the server in front: the host manager's own
// edits (a save, a delete) change the catalogue of the server they were made
// on, which is the one in front.
func (a *App) setHosts(list []proto.HostInfo) {
	a.setHostsFor(a.curServerID(), list)
}

// dropHost removes one alias from the host list of the server in front: the
// delete already went through (host_delete) and the manager must not wait for
// the next hosts op to stop showing the row.
func (a *App) dropHost(alias string) {
	id := a.curServerID()
	a.mu.Lock()
	defer a.mu.Unlock()
	d := a.dataLocked(id)
	kept := make([]proto.HostInfo, 0, len(d.hosts))
	for _, h := range d.hosts {
		if h.Alias != alias {
			kept = append(kept, h)
		}
	}
	d.hosts = kept
}

// auditPathOf is the audit trail the window tails for one server ("" when that
// server named none and has none of its own).
func (a *App) auditPathOf(serverID string) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.auditPathLocked(serverID)
}

func (a *App) auditPathLocked(serverID string) string {
	if a.data == nil || a.data[serverID] == nil {
		return ""
	}
	return a.data[serverID].auditPath
}

// setAuditPathFor records the audit trail of one server. It is set every time,
// empty included: switching to a server with no trail of its own must not keep
// showing another's.
func (a *App) setAuditPathFor(serverID, path string) {
	a.mu.Lock()
	a.dataLocked(serverID).auditPath = path
	a.mu.Unlock()
}

// setAuditPath records the audit trail of the server in front.
func (a *App) setAuditPath(path string) {
	a.setAuditPathFor(a.curServerID(), path)
}

// activityOf is the audit tail read for one server (a copy).
func (a *App) activityOf(serverID string) []auditEntry {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.activityLocked(serverID)
}

func (a *App) activityLocked(serverID string) []auditEntry {
	if a.data == nil || a.data[serverID] == nil {
		return nil
	}
	return append([]auditEntry(nil), a.data[serverID].activity...)
}

// setActivity lands the audit tail of one server.
func (a *App) setActivity(serverID string, entries []auditEntry) {
	a.mu.Lock()
	a.dataLocked(serverID).activity = entries
	a.mu.Unlock()
}

// setActivityForCurrent lands the audit tail of the server in front (a test, or
// the page's own note).
func (a *App) setActivityForCurrent(entries []auditEntry) {
	a.setActivity(a.curServerID(), entries)
}

// cachedUserRunbooksFor is the user runbook list of one server, as the last
// script_list read it (a copy).
func (a *App) cachedUserRunbooksFor(serverID string) []runbook.Entry {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.data == nil || a.data[serverID] == nil {
		return nil
	}
	return append([]runbook.Entry(nil), a.data[serverID].userRunbooks...)
}

// setUserRunbooksFor lands the user runbook list of one server.
func (a *App) setUserRunbooksFor(serverID string, list []runbook.Entry) {
	a.mu.Lock()
	a.dataLocked(serverID).userRunbooks = list
	a.mu.Unlock()
}
