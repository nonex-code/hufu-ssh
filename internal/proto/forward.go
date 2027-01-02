package proto

import "time"

// ForwardInfo is one server-held port forward, answered by forward_start,
// forward_stop and forward_list (design W3-A4). The listener lives on the
// server machine and its credentials stay there; the client only sees this.
type ForwardInfo struct {
	ID      string    `json:"id"`
	Host    string    `json:"host"`
	Kind    string    `json:"kind"`
	Listen  string    `json:"listen"`
	Target  string    `json:"target,omitempty"`
	State   string    `json:"state"` // started | stopped | error
	Started time.Time `json:"started"`
	Error   string    `json:"error,omitempty"`
}
