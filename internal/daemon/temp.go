package daemon

import (
	"fmt"
	"sort"
	"strings"
	"sync"

	"github.com/nonex-code/hufu-ssh/internal/config"
)

// tempHosts are the connections the window opened without saving them: the
// human typed an address on the start page and connected. They live in this
// process only — never in the catalogue, never in the vault — and are ordinary
// hosts everywhere else, so the window and the AI's tools reach them through
// the same paths as a saved one. The last session that used one forgets it.
type tempHosts struct {
	mu sync.RWMutex
	m  map[string]*config.Host
}

// RegisterTempHost records a host the window wants to dial without saving it.
// alias is the readable name the human typed (user@host:port); when the
// catalogue or another temporary connection already uses it, a suffix is added
// and the returned alias is the one to use from then on. The host is prepared
// here, so it gets what a saved host gets: port 22 for a bare address, TOFU for
// an empty host_key, env:/file: secrets resolved.
func (s *Server) RegisterTempHost(alias string, h *config.Host) (string, error) {
	if h == nil {
		return "", fmt.Errorf("temporary connection needs a host")
	}
	alias = strings.TrimSpace(alias)
	if alias == "" {
		return "", fmt.Errorf("temporary connection needs a name")
	}
	prepared, err := s.config().PrepareHost(h)
	if err != nil {
		return "", err
	}

	s.temp.mu.Lock()
	defer s.temp.mu.Unlock()
	if s.temp.m == nil {
		s.temp.m = make(map[string]*config.Host)
	}
	cat := s.config()
	name := alias
	for i := 2; ; i++ {
		_, inCatalogue := cat.Hosts[name]
		_, inTemp := s.temp.m[name]
		if !inCatalogue && !inTemp {
			break
		}
		name = fmt.Sprintf("%s-%d", alias, i)
	}
	prepared.Alias = name
	s.temp.m[name] = prepared
	return name, nil
}

// ForgetTempHost drops a temporary connection. Afterwards its alias is unknown,
// exactly like a saved host that was deleted.
func (s *Server) ForgetTempHost(alias string) {
	s.temp.mu.Lock()
	delete(s.temp.m, alias)
	s.temp.mu.Unlock()
}

// TrustTempHostKey pins a fingerprint on a temporary connection. The pin lasts
// as long as the connection: nothing is written to the catalogue and nothing to
// known_hosts. The record is replaced rather than mutated, so a dial holding
// the old pointer never reads a field that is being written.
func (s *Server) TrustTempHostKey(alias, fingerprint string) error {
	s.temp.mu.Lock()
	defer s.temp.mu.Unlock()
	h, ok := s.temp.m[alias]
	if !ok {
		return fmt.Errorf("unknown host %q", alias)
	}
	pinned := *h
	pinned.HostKey = fingerprint
	s.temp.m[alias] = &pinned
	return nil
}

// SetTempHostPassword changes what a temporary connection authenticates with:
// the named password replaces whatever the record had (a key that was refused,
// or a password that was wrong). It lives in this process only, like the rest
// of the record, and the updated record is returned so the window can hold the
// same one. The record is replaced rather than mutated, so a dial holding the
// old pointer never reads a field that is being written.
func (s *Server) SetTempHostPassword(alias, pw string) (*config.Host, error) {
	s.temp.mu.Lock()
	defer s.temp.mu.Unlock()
	h, ok := s.temp.m[alias]
	if !ok {
		return nil, fmt.Errorf("unknown host %q", alias)
	}
	next := *h
	next.Auth = config.Auth{Type: "password"}
	next.Auth.SetPassword(pw)
	s.temp.m[alias] = &next
	return &next, nil
}

// tempHost is the temporary record behind an alias, or nil.
func (s *Server) tempHost(alias string) *config.Host {
	s.temp.mu.RLock()
	defer s.temp.mu.RUnlock()
	return s.temp.m[alias]
}

// TempHostSpec is the temporary record behind an alias, or nil.
func (s *Server) TempHostSpec(alias string) *config.Host {
	return s.tempHost(alias)
}

// tempAliases is every temporary alias, in the order the hosts list shows them.
func (s *Server) tempAliases() []string {
	s.temp.mu.RLock()
	defer s.temp.mu.RUnlock()
	out := make([]string, 0, len(s.temp.m))
	for alias := range s.temp.m {
		out = append(out, alias)
	}
	sort.Strings(out)
	return out
}

// hostFor resolves an alias to a host, saved or temporary. Everything that
// dials goes through it, which is what lets the AI's tools and the window's
// panes work on a temporary connection the same way they work on a saved one.
func (s *Server) hostFor(alias string) (*config.Host, error) {
	if h := s.tempHost(alias); h != nil {
		return h, nil
	}
	return s.config().Host(alias)
}
