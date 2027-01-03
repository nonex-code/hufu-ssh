package daemon

// Server-side alerts: the alerts store (alerts-YYYY-MM-DD.jsonl.gz next to the
// host's monitor shards), the minimal webhook, and the alerts_query op.
//
// An alert state change is recorded once per Fresh event the Alerter reports:
// one row when a condition starts firing, one when it clears. Rows never carry
// the raw sample or a command's output — only the judgement — and the message
// is redacted with the same secret list the snapshots use.

import (
	"bufio"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/config"
	"github.com/nonex-code/hufu-ssh/internal/health"
	"github.com/nonex-code/hufu-ssh/internal/monitor"
	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/wire"
)

// Alert store file names: alerts-YYYY-MM-DD.jsonl.gz (one gzip member per
// append, like the sample shards, so a crash truncates at most the last one).
const (
	alertPrefix = "alerts-"
	alertSuffix = ".jsonl.gz"
	alertDay    = "2006-01-02"
)

// webhookAuditCode is the audit error code of a delivery that gave up.
const webhookAuditCode = "notify_failed"

// webhook backoff between attempts (3 attempts on 5xx / network errors).
var webhookBackoff = []time.Duration{200 * time.Millisecond, 500 * time.Millisecond}

// webhookClient is the HTTP client used for deliveries (tests replace it).
var webhookClient = &http.Client{Timeout: 10 * time.Second}

// alertRecord is one row of the alerts store: the alert fields plus who
// triggered the sample and where it came from.
type alertRecord struct {
	TS        string              `json:"ts"`
	Host      string              `json:"host"`
	Kind      string              `json:"kind"`
	Target    string              `json:"target,omitempty"`
	Severity  string              `json:"severity"`
	Value     float64             `json:"value,omitempty"`
	Message   string              `json:"message"`
	State     string              `json:"state"`
	FirstAt   string              `json:"first_at,omitempty"`
	ClearedAt *string             `json:"cleared_at"`
	Trigger   *proto.AlertTrigger `json:"trigger,omitempty"`
	Source    string              `json:"source,omitempty"`
}

// alertRecordOf turns one Fresh alert into the stored row. state is "cleared"
// for a recovery and "firing" otherwise. first_at is when the incident
// started (al.At for a firing alert); for a recovery the caller passes the
// incident start it saw when it fired (empty when unknown, e.g. after a
// daemon restart).
func alertRecordOf(host string, al health.Alert, firstAt time.Time, now time.Time, trigger *proto.AlertTrigger, source string, redact func(string) string) alertRecord {
	state := "firing"
	if al.Cleared {
		state = "cleared"
	}
	msg := al.Message
	if redact != nil {
		msg = redact(msg)
	}
	ts := now.UTC().Format(time.RFC3339Nano)
	rec := alertRecord{
		TS:       ts,
		Host:     host,
		Kind:     al.Kind,
		Target:   al.Target,
		Severity: al.Severity,
		Value:    al.Value,
		Message:  msg,
		State:    state,
		Trigger:  trigger,
		Source:   source,
	}
	if state == "firing" {
		start := al.At
		if start.IsZero() {
			start = now
		}
		rec.FirstAt = start.UTC().Format(time.RFC3339Nano)
		rec.ClearedAt = nil
	} else {
		rec.ClearedAt = &ts
		if !firstAt.IsZero() {
			rec.FirstAt = firstAt.UTC().Format(time.RFC3339Nano)
		}
	}
	return rec
}

// alertDir is the host's monitor directory (<root>/<hostKey>).
func alertDir(policy config.ResolvedMonitor, alias string) string {
	if policy.Dir == "" {
		return ""
	}
	return filepath.Join(policy.Dir, monitor.SanitizeHostKey(alias))
}

// appendAlert writes one row to the day's alerts file. Each append is its own
// gzip member, so two writers append safely and a crash loses at most the last
// row.
func appendAlert(dir string, rec alertRecord) error {
	if dir == "" {
		return errors.New("alerts: empty directory")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	line, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	line = append(line, '\n')
	day := time.Now()
	if t, perr := time.Parse(time.RFC3339Nano, rec.TS); perr == nil {
		day = t
	}
	path := filepath.Join(dir, alertPrefix+day.UTC().Format(alertDay)+alertSuffix)
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return fmt.Errorf("alerts: open %s: %w", path, err)
	}
	zw := gzip.NewWriter(f)
	if _, err := zw.Write(line); err != nil {
		zw.Close()
		f.Close()
		return err
	}
	if err := zw.Close(); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// publishAlert tells the alerts subscription topic about one row that was just
// written to the alerts store: the row itself (plus the seq and epoch the bus
// adds), the same fields the file got. A daemon without a bus (a bare Server
// in a unit test) says nothing.
func (s *Server) publishAlert(rec alertRecord) {
	if s.bus == nil {
		return
	}
	s.bus.publishValue(wire.TopicAlerts, rec)
}

// readAlerts reads every alerts file of one host directory.
func readAlerts(dir string) ([]alertRecord, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []alertRecord
	for _, e := range entries {
		if e.IsDir() || !strings.HasPrefix(e.Name(), alertPrefix) || !strings.HasSuffix(e.Name(), alertSuffix) {
			continue
		}
		f, err := os.Open(filepath.Join(dir, e.Name()))
		if err != nil {
			continue
		}
		zr, err := gzip.NewReader(f)
		if err != nil {
			f.Close()
			continue
		}
		zr.Multistream(true)
		sc := bufio.NewScanner(zr)
		sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
		for sc.Scan() {
			var rec alertRecord
			if json.Unmarshal(sc.Bytes(), &rec) == nil {
				out = append(out, rec)
			}
		}
		zr.Close()
		f.Close()
	}
	sort.Slice(out, func(i, j int) bool { return out[i].TS < out[j].TS })
	return out, nil
}

// alertFilter selects the rows alerts_query returns.
type alertFilter struct {
	host     string
	severity string
	state    string
	since    time.Time
	until    time.Time
}

func (f alertFilter) match(rec alertRecord) bool {
	if f.host != "" && !strings.EqualFold(rec.Host, f.host) {
		return false
	}
	if f.severity != "" && !strings.EqualFold(rec.Severity, f.severity) {
		return false
	}
	if f.state != "" && !strings.EqualFold(rec.State, f.state) {
		return false
	}
	if !f.since.IsZero() || !f.until.IsZero() {
		t, err := time.Parse(time.RFC3339Nano, rec.TS)
		if err != nil {
			return false
		}
		if !f.since.IsZero() && t.Before(f.since) {
			return false
		}
		if !f.until.IsZero() && t.After(f.until) {
			return false
		}
	}
	return true
}

// handleAlertsQuery answers the alerts_query op (read capability): the
// recorded alert state changes, oldest first, filtered by host / severity /
// state and by time, capped at limit (default 200, at most 1000).
func (s *Server) handleAlertsQuery(req proto.Request) proto.Response {
	cfg := s.config()
	f := alertFilter{
		host:     strings.TrimSpace(req.Host),
		severity: strings.TrimSpace(req.Severity),
		state:    strings.TrimSpace(req.State),
	}
	if f.severity != "" && f.severity != health.SeverityWarning && f.severity != health.SeverityCritical {
		return fail(proto.ErrUsage, "severity must be warning or critical", req.Host)
	}
	if f.state != "" && f.state != "firing" && f.state != "cleared" {
		return fail(proto.ErrUsage, "state must be firing or cleared", req.Host)
	}
	if req.SinceS > 0 {
		f.since = time.Unix(req.SinceS, 0)
	}
	if req.UntilS > 0 {
		f.until = time.Unix(req.UntilS, 0)
	}
	limit := req.Limit
	if limit <= 0 {
		limit = 200
	}
	if limit > 1000 {
		limit = 1000
	}
	var hosts []string
	if f.host != "" {
		if _, err := s.hostFor(f.host); err != nil {
			return fail(proto.ErrUnknownHost, err.Error(), req.Host)
		}
		hosts = []string{f.host}
	} else {
		hosts = cfg.Aliases()
	}
	var rows []proto.AlertEvent
	for _, alias := range hosts {
		dir := alertDir(cfg.MonitorFor(alias), alias)
		if dir == "" {
			continue
		}
		recs, err := readAlerts(dir)
		if err != nil {
			continue
		}
		for _, rec := range recs {
			if !f.match(rec) {
				continue
			}
			rows = append(rows, alertEventOf(rec))
		}
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].TS < rows[j].TS })
	if len(rows) > limit {
		rows = rows[len(rows)-limit:] // the newest rows win
	}
	return proto.Response{OK: true, Host: req.Host, Alerts: rows}
}

func alertEventOf(rec alertRecord) proto.AlertEvent {
	return proto.AlertEvent{
		TS: rec.TS, Host: rec.Host, Kind: rec.Kind, Target: rec.Target,
		Severity: rec.Severity, Value: rec.Value, Message: rec.Message,
		State: rec.State, FirstAt: rec.FirstAt, ClearedAt: rec.ClearedAt,
		Trigger: rec.Trigger, Source: rec.Source,
	}
}

// ── the minimal webhook ─────────────────────────────────────────────────────

// webhookPayload is the fixed body a delivery carries.
type webhookPayload struct {
	Host     string  `json:"host"`
	Kind     string  `json:"kind"`
	Target   string  `json:"target"`
	Severity string  `json:"severity"`
	Value    float64 `json:"value"`
	Message  string  `json:"message"`
	At       string  `json:"at"`
	Cleared  bool    `json:"cleared"`
}

// deliverWebhook posts one alert to the configured webhook, if notifications
// are on and its severity passes min_severity. A 4xx is final (the server
// refused the request; retrying will not help); 5xx and transport errors are
// retried up to three attempts with backoff; giving up writes exactly one
// audit row (never the URL).
func (s *Server) deliverWebhook(host string, al health.Alert, at time.Time) {
	cfg := s.config()
	if !cfg.WebhookEnabled(al.Severity) {
		return
	}
	url := cfg.Notify.Webhook.URL
	if strings.HasPrefix(url, "env:") || strings.HasPrefix(url, "file:") {
		// A reference only the window process resolves; the daemon does not
		// read secret files on its own. Treat it as not configured.
		s.serverLogEvent(logWarn, "notify", "", "webhook url is a reference; delivery needs a literal url", "host", host)
		return
	}
	msg := s.redact(al.Message)
	payload := webhookPayload{
		Host: host, Kind: al.Kind, Target: al.Target, Severity: al.Severity,
		Value: al.Value, Message: msg, At: at.UTC().Format(time.RFC3339), Cleared: al.Cleared,
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return
	}
	attempts := 1 + len(webhookBackoff)
	for i := 0; i < attempts; i++ {
		if i > 0 {
			select {
			case <-s.closed:
				return
			case <-time.After(webhookBackoff[i-1]):
			}
		}
		status, derr := s.postWebhook(url, body)
		if derr == nil && status >= 200 && status < 300 {
			return // delivered
		}
		if derr == nil && status >= 400 && status < 500 {
			// The receiver refused the request: retrying changes nothing.
			s.auditWebhookFailure(host, al, status, "http 4xx, not retried")
			return
		}
		// 5xx or a transport error: try again until the budget is spent.
	}
	s.auditWebhookFailure(host, al, 0, "gave up after retries")
}

func (s *Server) postWebhook(url string, body []byte) (int, error) {
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, url, strings.NewReader(string(body)))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := webhookClient.Do(req)
	if err != nil {
		return 0, err
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	resp.Body.Close()
	return resp.StatusCode, nil
}

// auditWebhookFailure records the one audit row a failed delivery leaves.
// The URL is never written: a webhook URL usually carries its own token.
func (s *Server) auditWebhookFailure(host string, al health.Alert, status int, why string) {
	detail := fmt.Sprintf("webhook delivery failed for %s/%s (%s): %s", al.Kind, al.Target, al.Severity, why)
	if status > 0 {
		detail = fmt.Sprintf("webhook delivery failed for %s/%s (%s): http %d", al.Kind, al.Target, al.Severity, status)
	}
	s.audit.write(auditEntry{
		Time:      time.Now().UTC().Format(time.RFC3339Nano),
		Op:        "notify",
		Actor:     "system",
		Source:    proto.SourceServer,
		Tool:      "webhook",
		Host:      host,
		Detail:    s.redact(detail),
		OK:        false,
		ErrorCode: webhookAuditCode,
	})
	s.serverLogEvent(logWarn, "notify", "", "webhook delivery failed", "host", host, "kind", al.Kind, "why", why)
}
