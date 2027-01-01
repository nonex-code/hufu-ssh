package proto

// ClusterInfo is one cluster as the agent reports it: the members resolved
// against the catalogue (the explicit ones first, in declaration order, then
// the hosts the selector matches, in catalogue order), with the declaration
// kept beside them so a client can tell the two apart.
type ClusterInfo struct {
	Name     string            `json:"name"`
	Members  []string          `json:"members"`            // resolved: explicit first, then selector matches
	Declared []string          `json:"declared,omitempty"` // explicit members as declared
	Tags     []string          `json:"tags,omitempty"`
	Group    string            `json:"group,omitempty"`
	Keyword  string            `json:"keyword,omitempty"`
	Roles    map[string]string `json:"roles,omitempty"`
	Notes    string            `json:"notes,omitempty"`
}
