// Package config loads the host catalogue that lives inside the vault. Nothing
// in here is ever serialised back to the client: the client sees aliases only.
//
// The package is split by domain: this file holds the core catalogue, while
// config_ai.go, config_assets.go, config_health.go and config_mcp.go hold the
// settings each feature owns.
package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Approval modes.
const (
	ApprovalAuto    = "auto"    // never ask
	ApprovalElevate = "elevate" // ask only for privileged commands
	ApprovalAlways  = "always"  // ask for every action
)

// Host key verification modes. A host may also pin one or more SHA256
// fingerprints, comma separated.
const (
	// HostKeyTOFU trusts a host on first use: the fingerprint is shown, and if
	// a human agrees it is pinned into the host's own host_key field. It needs
	// no local file, so it works on a fresh machine and on every OS.
	HostKeyTOFU = "tofu"
	// HostKeyKnownHosts verifies against defaults.known_hosts. A missing file
	// is an empty catalogue, not an error: the connection falls back to TOFU.
	HostKeyKnownHosts = "known_hosts"
	// HostKeyInsecure disables verification. Dangerous; tests only.
	HostKeyInsecure = "insecure"
)

// fingerprintRe matches what ssh.FingerprintSHA256 produces: the prefix plus
// the unpadded base64 of a 32 byte digest.
var fingerprintRe = regexp.MustCompile(`^SHA256:[A-Za-z0-9+/]{43}={0,2}$`)

// validateHostKey checks a host_key value: a mode keyword, a comma separated
// list of SHA256 pins, or a path to an OpenSSH known_hosts file.
func validateHostKey(v string) error {
	switch v {
	case HostKeyTOFU, HostKeyKnownHosts, HostKeyInsecure:
		return nil
	}
	if strings.HasPrefix(v, "SHA256:") {
		for _, pin := range strings.Split(v, ",") {
			pin = strings.TrimSpace(pin)
			if !fingerprintRe.MatchString(pin) {
				return fmt.Errorf("host_key: %q is not a SHA256:... fingerprint (ssh-keygen -l -E sha256 prints one)", pin)
			}
		}
		return nil
	}
	if strings.TrimSpace(v) == "" {
		return fmt.Errorf("host_key is empty")
	}
	return nil // a known_hosts path
}

// isHostKeyPath reports whether a host_key value is a known_hosts path rather
// than a mode keyword or a fingerprint list. Paths are expanded like every
// other path in the catalogue.
func isHostKeyPath(v string) bool {
	switch v {
	case HostKeyTOFU, HostKeyKnownHosts, HostKeyInsecure:
		return false
	}
	return !strings.HasPrefix(v, "SHA256:")
}

// Defaults applied when the config does not say otherwise.
const (
	DefaultTimeout         = 60 * time.Second
	DefaultConnectTimeout  = 10 * time.Second
	DefaultMaxOutput       = 256 * 1024
	DefaultIdleLock        = 30 * time.Minute
	DefaultApprovalTimeout = 120 * time.Second

	// Connection reliability defaults. connect_timeout is kept as the legacy
	// fallback for dial_timeout and handshake_timeout.
	DefaultDialTimeout       = 10 * time.Second
	DefaultHandshakeTimeout  = 10 * time.Second
	DefaultAuthTimeout       = 10 * time.Second
	DefaultKeepAlive         = 30 * time.Second
	DefaultReconnectAttempts = 3
	DefaultReconnectBackoff  = 500 * time.Millisecond
	DefaultMaxConcurrent     = 4
	DefaultMaxConcurrentHost = 2
)

func validateApproval(field, mode string) error {
	switch mode {
	case ApprovalAuto, ApprovalElevate, ApprovalAlways:
		return nil
	}
	return fmt.Errorf("%s must be auto, elevate or always (got %q)", field, mode)
}

// Duration is a time.Duration that unmarshals from "60s" or from plain seconds.
type Duration time.Duration

func (d *Duration) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if len(b) == 0 || bytes.Equal(b, []byte("null")) {
		return nil
	}
	if b[0] != '"' {
		var secs int64
		if err := json.Unmarshal(b, &secs); err != nil {
			return fmt.Errorf("invalid duration %s: %w", b, err)
		}
		*d = Duration(time.Duration(secs) * time.Second)
		return nil
	}
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return err
	}
	if strings.TrimSpace(s) == "" {
		return nil
	}
	v, err := time.ParseDuration(s)
	if err != nil {
		return fmt.Errorf("invalid duration %q: %w", s, err)
	}
	*d = Duration(v)
	return nil
}

// MarshalJSON always writes time.Duration's string form ("1m30s"), so saving the
// config back to the vault does not turn it into 90000000000.
func (d Duration) MarshalJSON() ([]byte, error) {
	return json.Marshal(time.Duration(d).String())
}

func (d Duration) Or(def time.Duration) time.Duration {
	if d == 0 {
		return def
	}
	return time.Duration(d)
}

// Auth describes how the daemon authenticates to the remote host.
type Auth struct {
	Type       string `json:"type"` // key | password
	Key        string `json:"key"`
	Cert       string `json:"cert"`
	Passphrase string `json:"passphrase"`
	Password   string `json:"password"`
	Username   string `json:"username"`

	// rawPassphrase and rawPassword keep "env:NAME" / "file:PATH" so saving the
	// catalogue back to the vault does not bake the resolved secret into it.
	rawPassphrase string
	rawPassword   string
}

// PasswordRef is the form the user wrote: "env:NAME" instead of the secret.
func (a Auth) PasswordRef() string {
	if a.rawPassword != "" {
		return a.rawPassword
	}
	return a.Password
}

// SetPassword stores a literal password, dropping any env:/file: reference so
// what the human just typed is what gets saved. Cert and Username are left
// alone: this replaces the secret, not the whole method.
func (a *Auth) SetPassword(pw string) {
	a.Password = pw
	a.rawPassword = ""
}

// SetPassphrase stores a literal key passphrase, dropping any env:/file:
// reference the old value was written as, for the same reason SetPassword
// exists: what the human just typed is what gets saved.
func (a *Auth) SetPassphrase(pp string) {
	a.Passphrase = pp
	a.rawPassphrase = ""
}

// SetPassword stores a literal elevate password (the sudo/su one), dropping
// any env:/file: reference the old value was written as.
func (e *Elevate) SetPassword(pw string) {
	e.Password = pw
	e.rawPassword = ""
}

// PassphraseRef is the form the user wrote for the key passphrase.
func (a Auth) PassphraseRef() string {
	if a.rawPassphrase != "" {
		return a.rawPassphrase
	}
	return a.Passphrase
}

// PasswordRef is the form the user wrote for the sudo password.
func (e Elevate) PasswordRef() string {
	if e.rawPassword != "" {
		return e.rawPassword
	}
	return e.Password
}

// MarshalJSON restores the indirection when the secret was written that way.
func (a Auth) MarshalJSON() ([]byte, error) {
	type plain Auth
	out := plain(a)
	if a.rawPassphrase != "" {
		out.Passphrase = a.rawPassphrase
	}
	if a.rawPassword != "" {
		out.Password = a.rawPassword
	}
	return json.Marshal(out)
}

// Forward is a tunnel started with a session (listen and target are
// host:port, as in ssh -L).
type Forward struct {
	Kind   string `json:"kind"` // local | remote | dynamic
	Listen string `json:"listen"`
	Target string `json:"target,omitempty"`
}

// Elevate describes how the daemon may run a command as another user (usually
// root). The credential lives in the vault and is handed to sudo on stdin, so
// it never appears in the command line, the output or the audit log.
type Elevate struct {
	Mode      string `json:"mode"`       // none | sudo | su
	User      string `json:"user"`       // target user; empty = root
	Password  string `json:"password"`   // env:/file:/literal
	Nopasswd  bool   `json:"nopasswd"`   // sudoers already allows it without a password
	WrapShell bool   `json:"wrap_shell"` // run via `sh -c` (needed for root-side redirections)
	PTY       string `json:"pty"`        // auto | always | never
	Always    bool   `json:"always"`     // elevate every command, no --sudo flag needed

	rawPassword string
}

// MarshalJSON restores the indirection when the password was written that way.
func (e Elevate) MarshalJSON() ([]byte, error) {
	type plain Elevate
	out := plain(e)
	if e.rawPassword != "" {
		out.Password = e.rawPassword
	}
	return json.Marshal(out)
}

// JumpList is a ProxyJump chain. It accepts the OpenSSH-ish shorthand
// "jump: bastion", a comma separated chain "jump: a,b", or an explicit array.
type JumpList []string

// UnmarshalJSON accepts a string, a comma separated string or an array.
func (j *JumpList) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if len(b) == 0 || bytes.Equal(b, []byte("null")) {
		*j = nil
		return nil
	}
	if b[0] == '"' {
		var v string
		if err := json.Unmarshal(b, &v); err != nil {
			return err
		}
		*j = splitJumpList(v)
		return nil
	}
	var arr []string
	if err := json.Unmarshal(b, &arr); err != nil {
		return fmt.Errorf("jump must be a string or an array of aliases: %w", err)
	}
	*j = normalizeJumpList(arr)
	return nil
}

// MarshalJSON writes a single alias as a string so the vault stays readable.
func (j JumpList) MarshalJSON() ([]byte, error) {
	switch len(j) {
	case 0:
		return []byte("null"), nil
	case 1:
		return json.Marshal(j[0])
	default:
		return json.Marshal([]string(j))
	}
}

// String is the comma separated form, mainly for logs and approvals.
func (j JumpList) String() string { return strings.Join(j, ",") }

func splitJumpList(v string) JumpList {
	return normalizeJumpList(strings.Split(v, ","))
}

func normalizeJumpList(in []string) JumpList {
	out := make(JumpList, 0, len(in))
	for _, j := range in {
		if j = strings.TrimSpace(j); j != "" {
			out = append(out, j)
		}
	}
	return out
}

// Host is one configured remote server.
type Host struct {
	Alias string `json:"-"`
	Addr  string `json:"addr"`
	Port  int    `json:"port"`
	User  string `json:"user"`
	Group string `json:"group,omitempty"`
	// Tags are free-form labels for filtering; Notes is a short remark.
	Tags  []string `json:"tags,omitempty"`
	Notes string   `json:"notes,omitempty"`
	// Jump is the ProxyJump chain ("bastion" or ["a", "b"]). The last hop
	// connects to Addr.
	Jump JumpList `json:"jump,omitempty"`
	// Favorite keeps a host at the front of the bookmarks bar. The order
	// inside the bar lives in defaults.bookmarks.
	Favorite bool `json:"favorite,omitempty"`
	// Forwards are tunnels opened with the session.
	Forwards []Forward `json:"forwards,omitempty"`
	Auth     Auth      `json:"auth"`
	HostKey  string    `json:"host_key"` // "tofu" (default) | "known_hosts" | path | "insecure" | "SHA256:...[,SHA256:...]"
	Workdir  string    `json:"workdir"`
	Timeout  Duration  `json:"timeout"`
	Elevate  *Elevate  `json:"elevate,omitempty"`
	// Approval overrides defaults.approval for this host.
	Approval string `json:"approval,omitempty"`
	// AI is this host's「允许 AI 操作」switch: "" or "allow" (default) lets
	// the AI copilot and MCP work on it; "deny" hides it from their host
	// list and refuses every request naming it. AIConfirm asks a human once
	// per confirmation window before the AI may connect; AIConfirmWindow
	// overrides ai.policy.confirm_window (zero inherits).
	AI              string   `json:"ai,omitempty"`
	AIConfirm       bool     `json:"ai_confirm,omitempty"`
	AIConfirmWindow Duration `json:"ai_confirm_window,omitempty"`

	// Per-host connection overrides. Zero means "inherit the default".
	DialTimeout      Duration `json:"dial_timeout,omitempty"`
	HandshakeTimeout Duration `json:"handshake_timeout,omitempty"`
	AuthTimeout      Duration `json:"auth_timeout,omitempty"`
	KeepAlive        Duration `json:"keepalive,omitempty"`

	// Health overrides defaults.health for this host (sampling interval,
	// thresholds, retained samples).
	Health *HealthSettings `json:"health,omitempty"`
}

// Defaults are the global settings.
type Defaults struct {
	Timeout        Duration `json:"timeout"`
	ConnectTimeout Duration `json:"connect_timeout"`
	MaxOutput      int64    `json:"max_output"`
	IdleLock       Duration `json:"idle_lock"`
	// KnownHosts is read only by hosts whose host_key is "known_hosts".
	KnownHosts    string   `json:"known_hosts"`
	UploadRoots   []string `json:"upload_roots"`
	DownloadRoots []string `json:"download_roots"`
	AuditLog      string   `json:"audit_log"`
	// Approval decides when a human must confirm an AI action:
	// auto (never), elevate (only privileged), always.
	// Bookmarks is the order of the bookmarks bar; aliases not listed follow
	// in catalogue order.
	Bookmarks []string `json:"bookmarks,omitempty"`
	// Groups is the order of the server groups in the manager and the new-tab
	// menu. Groups that only exist on a host (an imported config, say) are
	// appended when the catalogue is parsed, and a group with no hosts still
	// shows, so it can be filled later.
	Groups []string `json:"groups,omitempty"`

	Approval        string   `json:"approval"`
	ApprovalTimeout Duration `json:"approval_timeout"`

	// Connection reliability knobs. Dial, handshake/auth and command execution
	// have separate budgets; a zero value inherits the legacy connect timeout
	// or the built-in default.
	DialTimeout      Duration  `json:"dial_timeout"`
	HandshakeTimeout Duration  `json:"handshake_timeout"`
	AuthTimeout      Duration  `json:"auth_timeout"`
	KeepAlive        Duration  `json:"keepalive"`
	Reconnect        Reconnect `json:"reconnect,omitempty"`
	// MaxConcurrent caps simultaneous socket operations (and queued requests).
	MaxConcurrent int `json:"max_concurrent,omitempty"`
	// MaxConcurrentPerHost caps handshakes per target host.
	MaxConcurrentPerHost int `json:"max_concurrent_per_host,omitempty"`

	// Policy is the global shell command policy applied to all hosts.
	Policy *Policy `json:"policy,omitempty"`

	// Health configures session sampling: interval, thresholds, retention.
	Health HealthDefaults `json:"health"`
}

// Reconnect controls automatic redial after a dropped connection. Enabled is a
// pointer so an explicit false can be told apart from "not set" (default true).
type Reconnect struct {
	Enabled  *bool    `json:"enabled,omitempty"`
	Attempts int      `json:"attempts,omitempty"`
	Backoff  Duration `json:"backoff,omitempty"`
}

// IsEnabled reports whether reconnect attempts are wanted.
func (r Reconnect) IsEnabled() bool { return r.Enabled == nil || *r.Enabled }

// AttemptCount is the number of retries after the first failed attempt.
func (r Reconnect) AttemptCount() int {
	if r.Attempts <= 0 {
		return DefaultReconnectAttempts
	}
	return r.Attempts
}

// BackoffOr is the delay between reconnect attempts.
func (r Reconnect) BackoffOr(def time.Duration) time.Duration {
	if r.Backoff == 0 {
		return def
	}
	return time.Duration(r.Backoff)
}

// Policy mirrors shellast.Policy in the config wire format.
//
// Enabled selects built-in command policies by their stable id (see
// BuiltinPolicies). It has no omitempty on purpose so an unset value (nil,
// marshalled as null) stays distinguishable from an explicit empty list
// (marshalled as []): nil means "use the default set", [] turns every
// built-in policy off. Block and Review are user-defined rules on top.
type Policy struct {
	Enabled []string     `json:"enabled"`
	Block   []PolicyRule `json:"block,omitempty"`
	Review  []PolicyRule `json:"review,omitempty"`
}

// PolicyRule is one entry in the block or review list.
type PolicyRule struct {
	Cmd  string `json:"cmd"`
	Arg  string `json:"arg,omitempty"`
	Path string `json:"path,omitempty"`
}

// validate checks that every rule can match at least one thing.
// An all-empty rule would match every command.
func (p *Policy) validate() error {
	if p.Enabled != nil {
		for i, id := range p.Enabled {
			if _, ok := BuiltinPolicyByID(id); !ok {
				return fmt.Errorf("defaults.policy.enabled[%d]: unknown built-in policy %q", i, id)
			}
		}
	}
	for i, r := range p.Block {
		if r.Cmd == "" && r.Arg == "" && r.Path == "" {
			return fmt.Errorf("defaults.policy.block[%d]: rule is empty and would match every command", i)
		}
	}
	for i, r := range p.Review {
		if r.Cmd == "" && r.Arg == "" && r.Path == "" {
			return fmt.Errorf("defaults.policy.review[%d]: rule is empty and would match every command", i)
		}
	}
	return nil
}

// Config is the whole vault payload.
type Config struct {
	Defaults Defaults         `json:"defaults"`
	Hosts    map[string]*Host `json:"hosts"`
	// ConfigRev is the catalogue revision: absent (0) in an older vault, and
	// moved by one on every successful server-side save. A client sends back
	// the rev it read as if_rev with a config edit; a mismatch is refused
	// with config_stale instead of silently overwriting the other writer.
	ConfigRev int64 `json:"config_rev,omitempty"`
	// Clusters are named sets of hosts (explicit members plus a selector),
	// normalized in prepare() — see config/cluster.go.
	Clusters map[string]Cluster `json:"clusters,omitempty"`
	AI       *AIConfig          `json:"ai,omitempty"`
	MCP      MCPConfig          `json:"mcp,omitempty"`
	// Notify is the outbound notification policy (the minimal webhook). It is
	// admin configuration: only an admin operation (config_edit notify_save)
	// may write it, which a paired ai/mcp device never holds, and the route is
	// the approval gate and the audit trail like every other catalogue edit.
	Notify *NotifyConfig `json:"notify,omitempty"`

	// Derived, never marshalled.
	Dir     string `json:"-"`
	secrets []string
}

// Parse is Load for an in-memory JSON payload.
func Parse(data []byte, dir string) (*Config, error) {
	var c Config
	if err := json.Unmarshal(data, &c); err != nil {
		return nil, fmt.Errorf("parse config (JSON): %w", err)
	}
	c.Dir = dir
	if err := c.prepare(); err != nil {
		return nil, err
	}
	// AI defaults: fill in when absent to avoid nil checks everywhere.
	if c.AI == nil {
		c.AI = &AIConfig{}
	}
	if err := c.prepareAI(); err != nil {
		return nil, err
	}
	if err := c.prepareHealth(); err != nil {
		return nil, err
	}
	if err := c.prepareMCP(); err != nil {
		return nil, err
	}
	if err := c.prepareNotify(); err != nil {
		return nil, err
	}
	return &c, nil
}

// Marshal renders the config as the JSON payload that goes inside the vault.
func (c *Config) Marshal() ([]byte, error) {
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}

// EmptyPayloadJSON is what a freshly created vault holds: the defaults spelled
// out, so `hufu-ssh config edit` shows every knob, and no hosts yet. The GUI's
// connection form or `config edit` adds the first one. The memory path is a
// placeholder; EmptyPayload fills it from appdir.
const EmptyPayloadJSON = `{
  "defaults": {
    "groups": [],
    "timeout": "60s",
    "connect_timeout": "10s",
    "max_output": 262144,
    "idle_lock": "30m",
    "known_hosts": "~/.ssh/known_hosts",
    "upload_roots": [],
    "download_roots": [],
    "audit_log": "",
    "approval": "auto",
    "approval_timeout": "120s",
    "dial_timeout": "10s",
    "handshake_timeout": "10s",
    "auth_timeout": "10s",
    "keepalive": "30s",
    "reconnect": {
      "enabled": true,
      "attempts": 3,
      "backoff": "500ms"
    },
    "max_concurrent": 4,
    "max_concurrent_per_host": 2
  },
  "hosts": {},
  "ai": {
    "enabled": false,
    "provider": {
      "endpoint": "https://api.openai.com/v1",
      "api_key": "",
      "model": "gpt-4o",
      "temperature": 0.3,
      "max_tokens": 4096,
      "timeout": "120s"
    },
    "policy": {
      "approval": "auto",
      "max_concurrent": 5
    },
    "context": {
      "include_server_info": true,
      "include_health": true
    },
    "memory": {
      "enabled": true,
      "path": "__HUFU_MEMORY_PATH__"
    }
  }
}
`

// EmptyPayload validates and returns EmptyPayloadJSON with the memory file
// path filled in from appdir.
func EmptyPayload() ([]byte, error) {
	quoted, err := json.Marshal(defaultMemoryPath())
	if err != nil {
		return nil, fmt.Errorf("encode default memory path: %w", err)
	}
	plain := bytes.ReplaceAll([]byte(EmptyPayloadJSON), []byte(memoryPathPlaceholder), quoted)
	if _, err := Parse(plain, ""); err != nil {
		return nil, fmt.Errorf("built-in empty config is invalid: %w", err)
	}
	return plain, nil
}

// HostCount reports how many hosts a vault payload declares, without resolving
// secrets or validating the rest of the catalogue. It is used to avoid
// clobbering an existing catalogue by accident.
func HostCount(plain []byte) int {
	var probe struct {
		Hosts map[string]json.RawMessage `json:"hosts"`
	}
	if err := json.Unmarshal(plain, &probe); err != nil {
		return 0
	}
	return len(probe.Hosts)
}

// Redacted returns a copy that is safe to print: literal secrets become
// "***", while env:/file: references are kept so the user can still see where
// the secret comes from.
func (c *Config) Redacted() *Config {
	out := &Config{Defaults: c.Defaults, Dir: c.Dir, Hosts: make(map[string]*Host, len(c.Hosts))}
	for alias, h := range c.Hosts {
		if h == nil {
			continue
		}
		hc := *h
		if hc.Auth.rawPassword == "" && hc.Auth.Password != "" {
			hc.Auth.Password = "***"
		}
		if hc.Auth.rawPassphrase == "" && hc.Auth.Passphrase != "" {
			hc.Auth.Passphrase = "***"
		}
		if h.Elevate != nil {
			e := *h.Elevate
			if e.rawPassword == "" && e.Password != "" {
				e.Password = "***"
			}
			hc.Elevate = &e
		}
		out.Hosts[alias] = &hc
	}
	if c.AI != nil {
		out.AI = &AIConfig{
			Endpoint:    c.AI.Endpoint,
			APIKey:      c.AI.APIKey,
			Timeout:     c.AI.Timeout,
			Models:      c.AI.Models,
			ActiveModel: c.AI.ActiveModel,
			Policy:      c.AI.Policy,
			Context:     c.AI.Context,
			Memory:      c.AI.Memory,
			Enabled:     c.AI.Enabled,
		}
		if c.AI.rawAPIKey == "" && c.AI.APIKey != "" {
			out.AI.APIKey = "***"
		}
	}
	if c.Notify != nil && c.Notify.Webhook != nil {
		w := *c.Notify.Webhook
		if w.URL != "" && !hasSecretRef(w.URL) {
			// A literal webhook URL usually carries a token in its query
			// string; env:/file: references stay visible.
			w.URL = "***"
		}
		out.Notify = &NotifyConfig{Webhook: &w}
	}
	return out
}

func (c *Config) prepare() error {
	if c.Hosts == nil {
		c.Hosts = map[string]*Host{}
	}
	if c.Defaults.Timeout == 0 {
		c.Defaults.Timeout = Duration(DefaultTimeout)
	}
	if c.Defaults.ConnectTimeout == 0 {
		c.Defaults.ConnectTimeout = Duration(DefaultConnectTimeout)
	}
	if c.Defaults.DialTimeout == 0 {
		c.Defaults.DialTimeout = c.Defaults.ConnectTimeout
	}
	if c.Defaults.HandshakeTimeout == 0 {
		c.Defaults.HandshakeTimeout = c.Defaults.ConnectTimeout
	}
	if c.Defaults.AuthTimeout == 0 {
		c.Defaults.AuthTimeout = c.Defaults.ConnectTimeout
	}
	if c.Defaults.KeepAlive == 0 {
		c.Defaults.KeepAlive = Duration(DefaultKeepAlive)
	}
	if c.Defaults.MaxConcurrent <= 0 {
		c.Defaults.MaxConcurrent = DefaultMaxConcurrent
	}
	if c.Defaults.MaxConcurrentPerHost <= 0 {
		c.Defaults.MaxConcurrentPerHost = DefaultMaxConcurrentHost
	}
	if c.Defaults.MaxOutput <= 0 {
		c.Defaults.MaxOutput = DefaultMaxOutput
	}
	if c.Defaults.IdleLock == 0 {
		c.Defaults.IdleLock = Duration(DefaultIdleLock)
	}
	if c.Defaults.Approval == "" {
		c.Defaults.Approval = ApprovalAuto
	}
	if c.Defaults.ApprovalTimeout == 0 {
		c.Defaults.ApprovalTimeout = Duration(DefaultApprovalTimeout)
	}
	if err := validateApproval("defaults.approval", c.Defaults.Approval); err != nil {
		return err
	}
	if c.Defaults.Policy != nil {
		if err := c.Defaults.Policy.validate(); err != nil {
			return err
		}
	}
	if err := c.prepareHealth(); err != nil {
		return err
	}
	if c.Defaults.KnownHosts == "" {
		c.Defaults.KnownHosts = "~/.ssh/known_hosts"
	}
	c.Defaults.KnownHosts = c.expand(c.Defaults.KnownHosts)
	c.Defaults.AuditLog = c.expand(c.Defaults.AuditLog)
	c.Defaults.UploadRoots = c.expandAll(c.Defaults.UploadRoots)
	c.Defaults.DownloadRoots = c.expandAll(c.Defaults.DownloadRoots)

	for alias, h := range c.Hosts {
		if h == nil {
			return fmt.Errorf("host %q is empty", alias)
		}
		h.Alias = alias
		if err := c.prepareHost(h); err != nil {
			return fmt.Errorf("host %q: %w", alias, err)
		}
	}

	if err := c.validateJumps(); err != nil {
		return err
	}

	// Keep the group order explicit, and fold in groups that only exist on a
	// host (an imported config) so the manager and the menu can show them.
	c.Defaults.Groups = normalizeGroupNames(c.Defaults.Groups)
	var derived []string
	for _, h := range c.Hosts {
		if h.Group != "" && !c.hasGroup(h.Group) {
			derived = append(derived, h.Group)
		}
	}
	sort.Strings(derived)
	c.Defaults.Groups = append(c.Defaults.Groups, normalizeGroupNames(derived)...)

	// Clusters are normalized last: members are trimmed and deduped, tags go
	// through the same normalization host tags get, and a cluster whose name
	// is empty is dropped; an empty member list is normalized to nil (see
	// config/cluster.go for the exact choices).
	c.Clusters = normalizeClusters(c.Clusters)
	return nil
}

// normalizeGroupNames trims, drops empty names and removes exact duplicates,
// keeping the order the user chose.
func normalizeGroupNames(in []string) []string {
	out := make([]string, 0, len(in))
	seen := map[string]bool{}
	for _, g := range in {
		g = strings.TrimSpace(g)
		if g == "" || seen[g] {
			continue
		}
		seen[g] = true
		out = append(out, g)
	}
	return out
}

// hasGroup reports whether name is already in the group order (exact match).
func (c *Config) hasGroup(name string) bool {
	for _, g := range c.Defaults.Groups {
		if g == name {
			return true
		}
	}
	return false
}

// GroupExists reports whether a group with name (ignoring case) exists.
func (c *Config) GroupExists(name string) bool {
	name = strings.TrimSpace(name)
	if name == "" {
		return false
	}
	for _, g := range c.Defaults.Groups {
		if strings.EqualFold(g, name) {
			return true
		}
	}
	return false
}

// AddGroup records name at the end of the group order and reports whether it
// was new.
func (c *Config) AddGroup(name string) bool {
	name = strings.TrimSpace(name)
	if name == "" || c.hasGroup(name) {
		return false
	}
	c.Defaults.Groups = append(c.Defaults.Groups, name)
	return true
}

// RenameGroup renames a group in the order and on every host that uses it. A
// name that differs only in case from an existing group is refused, so the
// manager cannot end up with two sections that look the same.
func (c *Config) RenameGroup(old, next string) error {
	old, next = strings.TrimSpace(old), strings.TrimSpace(next)
	if next == "" {
		return fmt.Errorf("group name is required")
	}
	if old == next {
		return nil
	}
	for _, g := range c.Defaults.Groups {
		if g != old && strings.EqualFold(g, next) {
			return fmt.Errorf("group %q already exists", next)
		}
	}
	found := false
	for i, g := range c.Defaults.Groups {
		if g == old {
			c.Defaults.Groups[i] = next
			found = true
		}
	}
	if !found {
		c.AddGroup(next)
	}
	for _, h := range c.Hosts {
		if h.Group == old {
			h.Group = next
		}
	}
	return nil
}

// DeleteGroup forgets a group and leaves its hosts ungrouped; the servers are
// never deleted with it.
func (c *Config) DeleteGroup(name string) {
	name = strings.TrimSpace(name)
	if name == "" {
		return
	}
	kept := c.Defaults.Groups[:0]
	for _, g := range c.Defaults.Groups {
		if g != name {
			kept = append(kept, g)
		}
	}
	c.Defaults.Groups = kept
	for _, h := range c.Hosts {
		if h.Group == name {
			h.Group = ""
		}
	}
}

// defaultPort fills in the port an address leaves out: 22 unless the host
// names one, so typing "10.0.0.5" for a default sshd is enough. A bare IPv6
// literal is bracketed the way net.JoinHostPort wants it; anything else that
// still does not split ("host:22:22") is left alone so validation reports it.
func defaultPort(addr string, port int) string {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return addr
	}
	if _, p, err := net.SplitHostPort(addr); err == nil && p != "" {
		return addr
	}
	host := strings.TrimSuffix(addr, ":") // "10.0.0.5:" is 10.0.0.5
	host = strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
	if host == "" {
		return addr
	}
	if strings.Contains(host, ":") && net.ParseIP(host) == nil {
		return addr
	}
	if port <= 0 {
		port = 22
	}
	return net.JoinHostPort(host, strconv.Itoa(port))
}

// PrepareHost validates and completes a host the way a saved one is prepared:
// a bare address gets port 22, an empty host_key becomes TOFU, env:/file:
// secrets are resolved. It is for hosts that are not in the catalogue (a
// temporary connection the window opened), and it does not write to c: the
// scratch copy keeps prepareHost's secret bookkeeping off the live catalogue,
// which other goroutines read.
func (c *Config) PrepareHost(h *Host) (*Host, error) {
	if h == nil {
		return nil, errors.New("host is nil")
	}
	cp := *c
	cp.Hosts = map[string]*Host{"t": h}
	cp.secrets = nil
	if err := cp.prepareHost(h); err != nil {
		return nil, err
	}
	return h, nil
}

func (c *Config) prepareHost(h *Host) error {
	if h.Addr == "" {
		return fmt.Errorf("addr is required")
	}
	h.Addr = defaultPort(h.Addr, h.Port)
	if _, _, err := net.SplitHostPort(h.Addr); err != nil {
		return fmt.Errorf("addr %q must be host:port: %w", h.Addr, err)
	}
	if h.User == "" {
		return fmt.Errorf("user is required")
	}
	if h.HostKey == "" {
		h.HostKey = HostKeyTOFU
	}
	if err := validateHostKey(h.HostKey); err != nil {
		return err
	}
	if isHostKeyPath(h.HostKey) {
		h.HostKey = c.expand(h.HostKey)
	}
	if h.Approval != "" {
		if err := validateApproval(fmt.Sprintf("host %q approval", h.Alias), h.Approval); err != nil {
			return err
		}
	}
	if err := validateHostAIFields(h); err != nil {
		return err
	}
	// Workdir is a *remote* path: never resolve it against the local FS.
	h.Workdir = strings.TrimSpace(h.Workdir)
	h.Group = strings.TrimSpace(h.Group)
	h.Tags = normalizeTags(h.Tags)
	h.Notes = strings.TrimSpace(h.Notes)
	h.Jump = normalizeJumpList(h.Jump)

	// Keep the indirection (env:/file:) so saving the catalogue back to the
	// vault does not bake the resolved secret into it. A literal secret needs no
	// indirection: Marshal writes the value as it is.
	h.Auth.rawPassphrase = refOnly(h.Auth.Passphrase)
	h.Auth.rawPassword = refOnly(h.Auth.Password)

	switch h.Auth.Type {
	case "key":
		if h.Auth.Key == "" {
			return fmt.Errorf("auth.key is required for auth.type=key")
		}
		h.Auth.Key = c.expand(h.Auth.Key)
		h.Auth.Cert = c.expand(h.Auth.Cert)
	case "password", "keyboard-interactive":
		pw, err := c.resolve(h.Auth.Password)
		if err != nil {
			return fmt.Errorf("auth.password: %w", err)
		}
		h.Auth.Password = pw
		if pw != "" {
			c.addSecret(pw)
		}
	case "":
		return fmt.Errorf("auth.type is required (key or password)")
	default:
		return fmt.Errorf("unknown auth.type %q", h.Auth.Type)
	}

	if h.Auth.Passphrase != "" {
		pp, err := c.resolve(h.Auth.Passphrase)
		if err != nil {
			return fmt.Errorf("auth.passphrase: %w", err)
		}
		h.Auth.Passphrase = pp
		c.addSecret(pp)
	}

	if h.Elevate != nil {
		if err := c.prepareElevate(h); err != nil {
			return err
		}
	}
	for i := range h.Forwards {
		fw := &h.Forwards[i]
		switch fw.Kind {
		case "local", "remote", "dynamic":
		case "":
			fw.Kind = "local"
		default:
			return fmt.Errorf("forwards[%d]: kind must be local, remote or dynamic", i)
		}
		if fw.Listen == "" {
			return fmt.Errorf("forwards[%d]: listen is required", i)
		}
		if fw.Kind != "dynamic" && fw.Target == "" {
			return fmt.Errorf("forwards[%d]: target is required for a %s forward", i, fw.Kind)
		}
	}
	return nil
}

var userNameRe = regexp.MustCompile(`^[a-zA-Z0-9._-]+$`)

func (c *Config) prepareElevate(h *Host) error {
	e := h.Elevate
	if e.Mode == "" || e.Mode == "none" {
		return nil
	}
	switch e.Mode {
	case "sudo", "su":
	default:
		return fmt.Errorf("elevate.mode must be sudo, su or none (got %q)", e.Mode)
	}
	if e.User != "" && !userNameRe.MatchString(e.User) {
		return fmt.Errorf("elevate.user %q is not a valid user name", e.User)
	}
	e.rawPassword = refOnly(e.Password)
	if e.Password != "" {
		pw, err := c.resolve(e.Password)
		if err != nil {
			return fmt.Errorf("elevate.password: %w", err)
		}
		e.Password = pw
		c.addSecret(pw)
	}
	if e.Mode == "su" && e.Password == "" {
		return fmt.Errorf("elevate.mode=su requires elevate.password (su always prompts)")
	}
	if e.PTY == "" {
		if e.Mode == "su" {
			e.PTY = "always"
		} else {
			e.PTY = "auto"
		}
	}
	switch e.PTY {
	case "auto", "always", "never":
	default:
		return fmt.Errorf("elevate.pty must be auto, always or never (got %q)", e.PTY)
	}
	return nil
}

// validateJumps rejects unknown aliases and cycles in the ProxyJump graph.
func (c *Config) validateJumps() error {
	var walk func(alias string, path map[string]bool) error
	walk = func(alias string, path map[string]bool) error {
		h, ok := c.Hosts[alias]
		if !ok || h == nil {
			return fmt.Errorf("jump host %q is not configured", alias)
		}
		for _, j := range h.Jump {
			if path[j] {
				return fmt.Errorf("host %q: jump cycle through %q", alias, j)
			}
			path[j] = true
			if err := walk(j, path); err != nil {
				return err
			}
			delete(path, j)
		}
		return nil
	}
	for alias := range c.Hosts {
		if err := walk(alias, map[string]bool{alias: true}); err != nil {
			return err
		}
	}
	return nil
}

// NeedsApproval reports whether a human must confirm this action, and why.
func (c *Config) NeedsApproval(h *Host, elevated bool) (bool, string) {
	mode := h.Approval
	if mode == "" {
		mode = c.Defaults.Approval
	}
	switch mode {
	case ApprovalAlways:
		return true, "approval policy: every action on this host"
	case ApprovalElevate:
		if elevated {
			return true, "approval policy: privileged commands"
		}
	}
	return false, ""
}

// NeedsAIApproval applies ai.policy.approval to a request that arrived from an
// AI source. Humans keep using NeedsApproval, so the two policies never leak
// into each other.
func (c *Config) NeedsAIApproval(elevated bool) (bool, string) {
	mode := ApprovalAuto
	if c.AI != nil && c.AI.Policy.Approval != "" {
		mode = c.AI.Policy.Approval
	}
	switch mode {
	case ApprovalAlways:
		return true, "AI approval policy: every action"
	case ApprovalElevate:
		if elevated {
			return true, "AI approval policy: privileged commands"
		}
	}
	return false, ""
}

// DialTimeout resolves the TCP connect budget.
func (c *Config) DialTimeout(h *Host) time.Duration {
	if h != nil && h.DialTimeout != 0 {
		return h.DialTimeout.Or(DefaultDialTimeout)
	}
	return c.Defaults.DialTimeout.Or(DefaultDialTimeout)
}

// HandshakeTimeout resolves the SSH version exchange and key exchange budget.
func (c *Config) HandshakeTimeout(h *Host) time.Duration {
	if h != nil && h.HandshakeTimeout != 0 {
		return h.HandshakeTimeout.Or(DefaultHandshakeTimeout)
	}
	return c.Defaults.HandshakeTimeout.Or(DefaultHandshakeTimeout)
}

// AuthTimeout bounds authentication; it may not outlive the handshake budget.
func (c *Config) AuthTimeout(h *Host) time.Duration {
	if h != nil && h.AuthTimeout != 0 {
		return h.AuthTimeout.Or(DefaultAuthTimeout)
	}
	return c.Defaults.AuthTimeout.Or(DefaultAuthTimeout)
}

// KeepAlive resolves the keepalive interval. A negative value disables it.
func (c *Config) KeepAlive(h *Host) time.Duration {
	if h != nil && h.KeepAlive != 0 {
		if h.KeepAlive < 0 {
			return -1
		}
		return h.KeepAlive.Or(DefaultKeepAlive)
	}
	d := c.Defaults.KeepAlive
	if d == 0 {
		return DefaultKeepAlive
	}
	if d < 0 {
		return -1
	}
	return time.Duration(d)
}

// ReconnectSettings returns the configured reconnect policy with defaults.
func (c *Config) ReconnectSettings() Reconnect {
	return c.Defaults.Reconnect
}

// ApprovalWait is how long the daemon waits for a human decision.
func (c *Config) ApprovalWait() time.Duration {
	return c.Defaults.ApprovalTimeout.Or(DefaultApprovalTimeout)
}

// Timeout resolves the per-host timeout with fallbacks.
func (c *Config) Timeout(h *Host) time.Duration {
	return h.Timeout.Or(c.Defaults.Timeout.Or(DefaultTimeout))
}

func (c *Config) expand(p string) string {
	if p == "" {
		return ""
	}
	if p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		if home, err := os.UserHomeDir(); err == nil {
			p = filepath.Join(home, p[1:])
		}
	}
	if !filepath.IsAbs(p) && c.Dir != "" {
		p = filepath.Join(c.Dir, p)
	}
	return filepath.Clean(p)
}

func (c *Config) expandAll(ps []string) []string {
	out := make([]string, 0, len(ps))
	for _, p := range ps {
		out = append(out, c.expand(p))
	}
	return out
}

// refOnly keeps "env:NAME" / "file:PATH" references and drops literal values.
func refOnly(v string) string {
	if IsSecretRef(v) {
		return v
	}
	return ""
}

// IsSecretRef reports whether a value is the "env:NAME" / "file:PATH" form a
// human wrote, rather than a literal secret.
func IsSecretRef(v string) bool {
	return strings.HasPrefix(v, "env:") || strings.HasPrefix(v, "file:")
}

// resolve turns "env:NAME" / "file:PATH" into the actual secret value.
func (c *Config) resolve(v string) (string, error) {
	switch {
	case strings.HasPrefix(v, "env:"):
		name := strings.TrimPrefix(v, "env:")
		val, ok := os.LookupEnv(name)
		if !ok {
			return "", fmt.Errorf("environment variable %s is not set", name)
		}
		return val, nil
	case strings.HasPrefix(v, "file:"):
		path := c.expand(strings.TrimPrefix(v, "file:"))
		b, err := os.ReadFile(path)
		if err != nil {
			return "", err
		}
		return strings.TrimRight(string(b), "\r\n"), nil
	default:
		return v, nil
	}
}

func (c *Config) addSecret(s string) {
	if len(s) < 4 {
		return
	}
	for _, existing := range c.secrets {
		if existing == s {
			return
		}
	}
	c.secrets = append(c.secrets, s)
}

// Secrets returns every literal secret the daemon must scrub from output.
func (c *Config) Secrets() []string { return c.secrets }

// Aliases returns the sorted set of host names.
func (c *Config) Aliases() []string {
	out := make([]string, 0, len(c.Hosts))
	for k := range c.Hosts {
		out = append(out, k)
	}
	return out
}

// Host resolves an alias.
func (c *Config) Host(alias string) (*Host, error) {
	h, ok := c.Hosts[alias]
	if !ok {
		return nil, fmt.Errorf("unknown host %q", alias)
	}
	return h, nil
}

// NotifyConfig is the outbound notification policy: one optional webhook a
// Fresh alert (firing or cleared) is POSTed to. Off unless enabled, and never
// writable by an op or an AI tool.
type NotifyConfig struct {
	Webhook *WebhookConfig `json:"webhook,omitempty"`
}

// WebhookConfig is the single webhook target.
type WebhookConfig struct {
	// URL is the target. A literal URL is registered as a secret (addSecret)
	// so it is scrubbed from logs, audit and exports; env:NAME and file:PATH
	// are kept as written and never resolved here.
	URL string `json:"url,omitempty"`
	// Enabled turns delivery on (default off).
	Enabled bool `json:"enabled,omitempty"`
	// MinSeverity is the lowest severity that is sent: "warning" (default)
	// or "critical".
	MinSeverity string `json:"min_severity,omitempty"`
}

// WebhookEnabled reports whether a webhook should be delivered for this
// severity: enabled, a URL, and the severity at or above min_severity.
func (c *Config) WebhookEnabled(severity string) bool {
	if c == nil || c.Notify == nil || c.Notify.Webhook == nil {
		return false
	}
	w := c.Notify.Webhook
	if !w.Enabled || strings.TrimSpace(w.URL) == "" {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(w.MinSeverity), "critical") {
		return severity == "critical"
	}
	return true
}

// prepareNotify validates the notify block and registers a literal webhook URL
// as a secret (it usually carries a token in its query string).
func (c *Config) prepareNotify() error {
	if c.Notify == nil || c.Notify.Webhook == nil {
		return nil
	}
	w := c.Notify.Webhook
	w.URL = strings.TrimSpace(w.URL)
	if w.Enabled && w.URL == "" {
		return errors.New("notify.webhook.enabled needs notify.webhook.url")
	}
	if w.URL != "" && !hasSecretRef(w.URL) {
		if !strings.HasPrefix(w.URL, "http://") && !strings.HasPrefix(w.URL, "https://") {
			return fmt.Errorf("notify.webhook.url must start with http:// or https:// (got %q)", w.URL)
		}
		// Never let the URL (and the token inside it) reach a log, an audit
		// row, an export or an AI-readable reply.
		c.addSecret(w.URL)
	}
	switch strings.ToLower(strings.TrimSpace(w.MinSeverity)) {
	case "", "warning", "critical":
	default:
		return fmt.Errorf("notify.webhook.min_severity must be warning or critical (got %q)", w.MinSeverity)
	}
	return nil
}

// hasSecretRef reports whether s uses the env:/file: reference form.
func hasSecretRef(s string) bool {
	return strings.HasPrefix(s, "env:") || strings.HasPrefix(s, "file:")
}
