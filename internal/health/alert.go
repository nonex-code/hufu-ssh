package health

import (
	"sort"
	"strings"
	"sync"
	"time"
)

// Alert kinds. The window turns these into localized text; the message here is
// a stable technical summary for tools and logs.
const (
	AlertDisk       = "disk"
	AlertMemory     = "memory"
	AlertService    = "service"
	AlertConnection = "connection"
)

// Severity levels.
const (
	SeverityWarning  = "warning"
	SeverityCritical = "critical"
)

// DefaultCooldown keeps one incident from re-notifying on every sample.
const DefaultCooldown = 5 * time.Minute

// DefaultServices are the names worth checking on a server: distributions
// call the SSH daemon either sshd (RHEL/openEuler) or ssh (Debian/Ubuntu),
// and modern systemd may run it behind ssh.socket.
//
// The names are aliases of ONE daemon, not independent checks. Evaluate
// judges a family as a whole (see serviceFamily): any member reporting
// active -- the .socket included -- means the daemon is up and nothing
// alerts; a name the host does not know (unit not found, no systemd) is no
// evidence either way and never alerts; only a member that exists and is
// inactive/failed, with no active sibling in the family, fires AlertService.
//
// A host's own services list (HealthSettings.Services) is grouped the same
// way: names that are not aliases of the SSH daemon keep one condition each.
var DefaultServices = []string{"sshd", "ssh"}

// Alert is one condition the four fixed checks found.
type Alert struct {
	Kind            string    `json:"kind"`
	Severity        string    `json:"severity"`
	Target          string    `json:"target,omitempty"`
	Message         string    `json:"message"`
	Value           float64   `json:"value,omitempty"`
	At              time.Time `json:"at"`
	SampleTime      time.Time `json:"sample_ts,omitempty"`
	ConnectionState string    `json:"connection_state,omitempty"`
	Source          string    `json:"source,omitempty"`
	// Fresh marks an alert that has just fired (or just recovered): the
	// window notifies for these and only for these.
	Fresh bool `json:"fresh,omitempty"`
	// Cleared marks the recovery of a condition that had fired.
	Cleared bool `json:"cleared,omitempty"`
}

// Key identifies one alert kind and target.
func Key(kind, target string) string { return alertKey(kind, target) }

func alertKey(kind, target string) string {
	if target == "" {
		return kind
	}
	return kind + "/" + target
}

// Alerter evaluates the four fixed checks (disk over 90%, memory over 90%, a
// critical service down, the connection dropped), applies the cooldown and
// reports recoveries.
type Alerter struct {
	Cooldown time.Duration
	Services []string
	Now      func() time.Time
	// Crit is the danger threshold (90 by default); Warn is accepted for the
	// message but only Crit fires.
	Crit float64
	Warn float64

	mu     sync.Mutex
	last   map[string]time.Time
	active map[string]Alert
}

// NewAlerter builds an alerter with the default cooldown and services.
func NewAlerter(cooldown time.Duration, services []string) *Alerter {
	if cooldown <= 0 {
		cooldown = DefaultCooldown
	}
	if len(services) == 0 {
		services = DefaultServices
	}
	return &Alerter{
		Cooldown: cooldown,
		Services: append([]string{}, services...),
		Now:      time.Now,
		Crit:     DefaultCrit,
		Warn:     DefaultWarn,
		last:     map[string]time.Time{},
		active:   map[string]Alert{},
	}
}

// WithThresholds applies the configured warn/crit pair and returns the alerter,
// so a host that raised crit to 95%% (or lowered it to 85%%) alerts at that
// number instead of the built-in 90. Zero means "keep the default".
func (a *Alerter) WithThresholds(warn, crit float64) *Alerter {
	if a == nil {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if crit > 0 {
		a.Crit = crit
	}
	if warn > 0 {
		a.Warn = warn
	}
	return a
}

// Evaluate runs the checks on one sample. state is the connection state and
// source says where the data came from; both are copied onto the alert so the
// window can show provenance.
//
// Services are judged per daemon family, not per name: DefaultServices lists
// sshd and ssh because two distributions ship the same daemon under two
// names, so the question is "is the SSH daemon running under any of its
// names?" -- one active alias (or its .socket) answers yes and nothing
// alerts, an alias the host does not have (unknown) is not evidence, and
// only a daemon whose existing units are all inactive/failed alerts. See
// serviceAlerts.
func (a *Alerter) Evaluate(s Sample, state, source string) []Alert {
	found := map[string]Alert{}
	for _, d := range s.Disks {
		if d.Pct >= a.crit() {
			found[alertKey(AlertDisk, d.Mount)] = Alert{
				Kind: AlertDisk, Severity: SeverityCritical, Target: d.Mount,
				Value: d.Pct, Message: "disk usage is critical", SampleTime: s.Time,
			}
		}
	}
	if s.MemTotalKB > 0 && s.MemPct >= a.crit() {
		found[alertKey(AlertMemory, "")] = Alert{
			Kind: AlertMemory, Severity: SeverityCritical, Value: s.MemPct,
			Message: "memory usage is critical", SampleTime: s.Time,
		}
	}
	for _, al := range a.serviceAlerts(s) {
		found[alertKey(al.Kind, al.Target)] = al
	}
	if state == StateDisconnected {
		found[alertKey(AlertConnection, "")] = Alert{
			Kind: AlertConnection, Severity: SeverityCritical,
			Message: "the SSH connection dropped", SampleTime: s.Time,
		}
	}
	return a.apply(found, state, source)
}

// ConnectionLost reports the connection check on its own, for the moment the
// sampler notices the session is gone.
func (a *Alerter) ConnectionLost(ts time.Time, source string) []Alert {
	return a.apply(map[string]Alert{
		alertKey(AlertConnection, ""): {
			Kind: AlertConnection, Severity: SeverityCritical,
			Message: "the SSH connection dropped", SampleTime: ts,
		},
	}, StateDisconnected, source)
}

// Active copies the conditions currently firing, without the freshness flags.
func (a *Alerter) Active() []Alert {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]Alert, 0, len(a.active))
	for _, al := range a.active {
		out = append(out, al)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Kind != out[j].Kind {
			return out[i].Kind < out[j].Kind
		}
		return out[i].Target < out[j].Target
	})
	return out
}

// apply diffs the checks against the active set, firing fresh alerts, carrying
// still-firing ones and reporting recoveries.
func (a *Alerter) apply(found map[string]Alert, state, source string) []Alert {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.now()
	var out []Alert

	for key, al := range found {
		prev, was := a.active[key]
		al.ConnectionState = state
		al.Source = source
		lastAt, notified := a.last[key]
		cooling := notified && !now.After(lastAt.Add(a.Cooldown))
		switch {
		case was:
			// Still firing: carry the incident; inside the cooldown it is
			// not a new notification.
			al.At = prev.At
			if !cooling {
				al.Fresh = true
				a.last[key] = now
			}
		case cooling:
			// A new incident, but the same check notified recently: activate
			// silently so recovery still reports.
			al.At = now
		default:
			al.At = now
			al.Fresh = true
			a.last[key] = now
		}
		a.active[key] = al
		if al.Fresh {
			out = append(out, al)
		}
	}

	for key, prev := range a.active {
		if _, still := found[key]; still {
			continue
		}
		delete(a.active, key)
		recovered := prev
		recovered.Fresh = true
		recovered.Cleared = true
		recovered.At = now
		recovered.ConnectionState = state
		recovered.Source = source
		recovered.Message = prev.Message + " (recovered)"
		// last keeps the timestamp on purpose: letting go of it would make a
		// flapping metric notify on every recovery.
		out = append(out, recovered)
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].Kind != out[j].Kind {
			return out[i].Kind < out[j].Kind
		}
		return out[i].Target < out[j].Target
	})
	return out
}

// serviceFamily maps a unit name to the daemon it runs, so one daemon is one
// condition however many names the distribution gives it. sshd and ssh are
// the same SSH daemon; a .service or .socket suffix names the same daemon
// again. Every other name is its own family, so a custom list such as
// {nginx, postgresql} still checks two independent services.
func serviceFamily(name string) string {
	n := strings.TrimSpace(name)
	n = strings.TrimSuffix(n, ".service")
	n = strings.TrimSuffix(n, ".socket")
	if n == "ssh" || n == "sshd" {
		return "ssh"
	}
	return n
}

// serviceAlerts judges the configured services family by family and returns
// at most one AlertService per family.
//
// A family is in trouble only when both hold:
//   - at least one of its units exists and reports inactive or failed, and
//   - no member of the family reports active.
//
// A member the host does not know -- "unknown" because LoadState said
// not-found, or because there is no systemd at all -- is not evidence and
// never alerts (issue #21: is-active prints "inactive" for a unit that does
// not exist, so openEuler hosts raised "ssh is not running" while sshd was
// the daemon running them). A .socket unit is a member of its family, so
// socket-activated ssh counts as the daemon being up.
//
// The alert Target is the first configured unit name that is actually down
// (falling back to the first down unit the host reported), so the message
// names a unit the host really has.
func (a *Alerter) serviceAlerts(s Sample) []Alert {
	var order []string
	families := map[string][]string{}
	for _, raw := range a.Services {
		name := strings.TrimSpace(raw)
		if name == "" {
			continue
		}
		fam := serviceFamily(name)
		if _, seen := families[fam]; !seen {
			order = append(order, fam)
		}
		families[fam] = append(families[fam], name)
	}

	var out []Alert
	for _, fam := range order {
		active := false
		var down []string
		for _, sv := range s.Services {
			if serviceFamily(sv.Name) != fam {
				continue
			}
			switch sv.State {
			case "active":
				active = true
			case "inactive", "failed":
				down = append(down, sv.Name)
			}
		}
		if active || len(down) == 0 {
			continue
		}
		out = append(out, Alert{
			Kind: AlertService, Severity: SeverityCritical,
			Target:  firstConfigured(down, families[fam]),
			Message: "critical service is not running", SampleTime: s.Time,
		})
	}
	return out
}

// firstConfigured returns the first name of down that the user configured,
// or the first down name when the host answered with a name the configured
// list did not spell out (ssh.socket, say).
func firstConfigured(down, configured []string) string {
	for _, name := range configured {
		for _, d := range down {
			if d == name {
				return d
			}
		}
	}
	return down[0]
}

func (a *Alerter) crit() float64 {
	if a.Crit > 0 {
		return a.Crit
	}
	return DefaultCrit
}

func (a *Alerter) now() time.Time {
	if a.Now != nil {
		return a.Now()
	}
	return time.Now()
}
