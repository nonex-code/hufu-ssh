package config

// Asset metadata: the tags and the short note that turn the host catalogue into
// something a human can search. Everything here is optional and additive, so a
// vault written before tags existed still parses without a migration.

import (
	"sort"
	"strings"
)

// normalizeTags is the shared entry point the core catalogue calls while
// loading. It delegates so the editor and the load path agree on duplicates.
func normalizeTags(in []string) []string { return NormalizeTags(in) }

// NormalizeTags trims every tag, drops empty ones and removes duplicates while
// keeping the order the user wrote. Duplicates are detected case-insensitively
// so "Prod" and "prod" cannot both appear in the editor.
func NormalizeTags(in []string) []string {
	out := make([]string, 0, len(in))
	seen := make(map[string]bool, len(in))
	for _, tag := range in {
		tag = strings.TrimSpace(tag)
		if tag == "" {
			continue
		}
		key := strings.ToLower(tag)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, tag)
	}
	return out
}

// ParseTags splits a comma or whitespace separated tag list, as typed in the
// connection form or passed to the CLI.
func ParseTags(v string) []string {
	fields := strings.FieldsFunc(v, func(r rune) bool {
		return r == ',' || r == ';' || r == ' ' || r == '\t' || r == '\n'
	})
	return NormalizeTags(fields)
}

// TagMatches reports whether one host tag satisfies the wanted tag. A bare
// value ("prod") matches the tag "prod" as well as the value of a key/value
// tag ("env=prod"); a key/value filter ("env=prod") must match exactly. The
// comparison ignores case.
func TagMatches(hostTag, want string) bool {
	hostTag = strings.TrimSpace(hostTag)
	want = strings.TrimSpace(want)
	if hostTag == "" || want == "" {
		return false
	}
	if strings.EqualFold(hostTag, want) {
		return true
	}
	if strings.Contains(want, "=") {
		return false
	}
	if i := strings.IndexByte(hostTag, '='); i >= 0 {
		return strings.EqualFold(hostTag[i+1:], want)
	}
	return false
}

// HasTag reports whether the host carries any tag matching want.
func (h *Host) HasTag(want string) bool {
	if h == nil {
		return false
	}
	for _, tag := range h.Tags {
		if TagMatches(tag, want) {
			return true
		}
	}
	return false
}

// HostMeta is the searchable, non-secret view of a host. It is shared by the
// config and the GUI (which only has proto.HostInfo) so both filter the same
// way.
type HostMeta struct {
	Alias string
	Addr  string
	User  string
	Group string
	Notes string
	Tags  []string
}

// Meta renders one configured host for filtering.
func (h *Host) Meta() HostMeta {
	if h == nil {
		return HostMeta{}
	}
	return HostMeta{
		Alias: h.Alias,
		Addr:  h.Addr,
		User:  h.User,
		Group: h.Group,
		Notes: h.Notes,
		Tags:  h.Tags,
	}
}

// HostFilter is the catalogue search: free text plus zero or more tags and an
// optional group. Every field that is set must match (AND).
type HostFilter struct {
	Keyword string
	Tags    []string
	Group   string
}

// Active reports whether the filter restricts anything.
func (f HostFilter) Active() bool {
	return strings.TrimSpace(f.Keyword) != "" || len(f.Tags) > 0 || strings.TrimSpace(f.Group) != ""
}

// Match reports whether a host passes the filter.
func (f HostFilter) Match(m HostMeta) bool {
	if g := strings.TrimSpace(f.Group); g != "" && !strings.EqualFold(m.Group, g) {
		return false
	}
	for _, want := range f.Tags {
		ok := false
		for _, tag := range m.Tags {
			if TagMatches(tag, want) {
				ok = true
				break
			}
		}
		if !ok {
			return false
		}
	}
	q := strings.ToLower(strings.TrimSpace(f.Keyword))
	if q == "" {
		return true
	}
	haystack := []string{
		m.Alias,
		m.User + "@" + m.Addr,
		m.Addr,
		m.User,
		m.Group,
		m.Notes,
		strings.Join(m.Tags, " "),
	}
	for _, s := range haystack {
		if strings.Contains(strings.ToLower(s), q) {
			return true
		}
	}
	return false
}

// FilterHosts returns the hosts that pass the filter, sorted by alias so the
// result is stable across map iteration.
func FilterHosts(hosts map[string]*Host, f HostFilter) []*Host {
	out := make([]*Host, 0, len(hosts))
	for _, h := range hosts {
		if h != nil && f.Match(h.Meta()) {
			out = append(out, h)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Alias < out[j].Alias })
	return out
}
