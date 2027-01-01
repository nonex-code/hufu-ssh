package config

import (
	"sort"
	"strings"
)

// Cluster is a named set of hosts: explicit Members plus every host the
// selector (Tags/Group/Keyword) matches.
//
// The selector is the same HostFilter that `exec --tag/--group` and the menu
// filter use (every field that is set must match, AND), so a cluster and a
// filtered exec agree on what "the production hosts" means.
//
// Roles maps an alias to a role name (primary, replica, …). It is free-form
// on purpose: a cluster with no roles is a perfectly good cluster, and a role
// for a host that the selector picks up later is not an error.
type Cluster struct {
	Members []string          `json:"members,omitempty"`
	Tags    []string          `json:"tags,omitempty"`
	Group   string            `json:"group,omitempty"`
	Keyword string            `json:"keyword,omitempty"`
	Roles   map[string]string `json:"roles,omitempty"` // alias -> role
	Notes   string            `json:"notes,omitempty"`
}

// ResolveClusterMembers resolves a cluster against the catalogue: the explicit
// Members come first in the order they were declared, then the hosts the
// selector matches in catalogue order, without duplicates.
//
// An explicit member that is not in the catalogue is kept: a cluster that
// names a host the catalogue no longer has still says so, and the member line
// of the monitor / CLI reports the failure instead of the host vanishing
// silently. The selector is applied only when at least one of its fields is
// set; a cluster with no members and no selector resolves to nothing.
func ResolveClusterMembers(c Cluster, hosts []HostMeta) []string {
	out := make([]string, 0, len(c.Members))
	seen := make(map[string]bool, len(c.Members))
	for _, m := range c.Members {
		m = strings.TrimSpace(m)
		if m == "" || seen[m] {
			continue
		}
		seen[m] = true
		out = append(out, m)
	}
	f := HostFilter{Tags: c.Tags, Group: c.Group, Keyword: c.Keyword}
	if !f.Active() {
		return out
	}
	for _, h := range hosts {
		if !f.Match(h) || seen[h.Alias] {
			continue
		}
		seen[h.Alias] = true
		out = append(out, h.Alias)
	}
	return out
}

// HostMetas is the catalogue in alias order, for the selector and for
// resolving a cluster's members. A nil or empty catalogue gives an empty
// slice, so a caller can range over it without a nil check.
func (c *Config) HostMetas() []HostMeta {
	if c == nil {
		return []HostMeta{}
	}
	metas := make([]HostMeta, 0, len(c.Hosts))
	for alias, h := range c.Hosts {
		if h == nil {
			continue
		}
		m := h.Meta()
		if m.Alias == "" {
			m.Alias = alias
		}
		metas = append(metas, m)
	}
	sort.Slice(metas, func(i, j int) bool { return metas[i].Alias < metas[j].Alias })
	return metas
}

// normalizeClusters is the one place a cluster is tidied, called from
// Config.prepare so every reader (daemon, CLI, GUI) sees the same shape:
//
//   - the cluster name is trimmed and a cluster whose name is empty is dropped
//     (a cluster with no name cannot be addressed); a cluster that keeps its
//     name but has no members and no selector is kept — it may get a selector
//     later, and it is still a valid empty cluster to list;
//   - Members are trimmed, empty entries dropped and exact duplicates removed,
//     keeping the order they were written in (host aliases are map keys in
//     Config.Hosts, so they are compared exactly, not case-insensitively); an
//     empty member list is normalized to nil;
//   - Tags go through NormalizeTags, the same normalization host tags get;
//   - Group, Keyword and Notes are trimmed;
//   - Roles keys and values are trimmed; an entry with an empty key or an
//     empty role is dropped. A role key is kept even when the host is not a
//     current member: the selector may add it, or the host may come back
//     later, and a role is not a member declaration;
//   - two keys that trim to the same name (" web " and "web") collide: the
//     exact key wins over a padded one, and two padded keys keep the first in
//     sorted key order — never the map's iteration order.
//
// An empty result is nil, so `omitempty` keeps the field out of the JSON.
func normalizeClusters(in map[string]Cluster) map[string]Cluster {
	if len(in) == 0 {
		return nil
	}
	// The keys are walked in sorted order so a trimmed-name collision resolves
	// the same way on every run (map iteration order is not stable).
	keys := make([]string, 0, len(in))
	for k := range in {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make(map[string]Cluster, len(in))
	for _, raw := range keys {
		cl := in[raw]
		name := strings.TrimSpace(raw)
		if name == "" {
			continue
		}
		if _, exists := out[name]; exists && raw != name {
			// A padded key lost to an entry under this name: the exact key
			// (raw == name) replaces it when it arrives, and a second padded
			// key (raw != name) never overwrites what is already there.
			continue
		}
		members := make([]string, 0, len(cl.Members))
		seen := make(map[string]bool, len(cl.Members))
		for _, m := range cl.Members {
			m = strings.TrimSpace(m)
			if m == "" || seen[m] {
				continue
			}
			seen[m] = true
			members = append(members, m)
		}
		cl.Members = members
		if len(cl.Members) == 0 {
			cl.Members = nil
		}
		cl.Tags = normalizeTags(cl.Tags)
		if len(cl.Tags) == 0 {
			cl.Tags = nil
		}
		cl.Group = strings.TrimSpace(cl.Group)
		cl.Keyword = strings.TrimSpace(cl.Keyword)
		cl.Notes = strings.TrimSpace(cl.Notes)
		if len(cl.Roles) > 0 {
			roles := make(map[string]string, len(cl.Roles))
			for alias, role := range cl.Roles {
				alias = strings.TrimSpace(alias)
				role = strings.TrimSpace(role)
				if alias == "" || role == "" {
					continue
				}
				roles[alias] = role
			}
			if len(roles) == 0 {
				roles = nil
			}
			cl.Roles = roles
		}
		out[name] = cl
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// ClusterNames is the cluster names in alphabetical order: the list order the
// daemon and the CLI report.
func (c *Config) ClusterNames() []string {
	if c == nil || len(c.Clusters) == 0 {
		return nil
	}
	names := make([]string, 0, len(c.Clusters))
	for name := range c.Clusters {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}
