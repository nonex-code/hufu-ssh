package daemon

import (
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/config"
	"github.com/nonex-code/hufu-ssh/internal/health"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

const oneHostDoc = `{"hosts": {"web1": {"addr": "10.0.0.1:22", "user": "u", "auth": {"type": "key", "key": "/k"}}}}`

// monitor.mode: default while_session, explicit always / off, Enabled=false is
// off, an unknown mode fails at load.
func TestMonitorModeResolution(t *testing.T) {
	dir := t.TempDir()
	parse := func(doc string) (*config.Config, error) { return config.Parse([]byte(doc), dir) }

	cfg, err := parse(oneHostDoc)
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.MonitorFor("web1").Mode; got != config.MonitorModeWhileSession {
		t.Fatalf("default mode = %q, want while_session", got)
	}
	if !cfg.MonitorFor("web1").Enabled {
		t.Fatal("while_session must keep Enabled true")
	}

	always := `{"hosts": {"web1": {"addr": "10.0.0.1:22", "user": "u", "auth": {"type": "key", "key": "/k"}}},` +
		`"defaults": {"health": {"monitor": {"mode": "always", "save": true}}}}`
	cfg, err = parse(always)
	if err != nil {
		t.Fatal(err)
	}
	if m := cfg.MonitorFor("web1"); m.Mode != config.MonitorModeAlways || !m.Enabled || !m.Save {
		t.Fatalf("always host = %+v", m)
	}

	off := `{"hosts": {"web1": {"addr": "10.0.0.1:22", "user": "u", "auth": {"type": "key", "key": "/k"}}},` +
		`"defaults": {"health": {"monitor": {"enabled": false}}}}`
	cfg, err = parse(off)
	if err != nil {
		t.Fatal(err)
	}
	if m := cfg.MonitorFor("web1"); m.Mode != config.MonitorModeOff || m.Enabled {
		t.Fatalf("enabled=false host = %+v, want mode off", m)
	}

	bad := `{"hosts": {}, "defaults": {"health": {"monitor": {"mode": "sometimes"}}}}`
	if _, err := parse(bad); err == nil {
		t.Fatal("an unknown monitor.mode must fail at load")
	}
}

// The alert row carries the agreed fields, the message is redacted, and the
// store round-trips firing and cleared rows.
func TestAlertRecordShapeRedactionAndStore(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	redact := func(s string) string { return strings.ReplaceAll(s, "SECRET123", "***") }
	firing := alertRecordOf("web1", health.Alert{
		Kind: health.AlertDisk, Target: "/var", Severity: health.SeverityCritical, Value: 92.5,
		Message: "disk usage critical token=SECRET123", At: now.Add(-time.Minute),
	}, time.Time{}, now, monitorWorkerTrigger, monitorWorkerSource, redact)
	if firing.State != "firing" || firing.ClearedAt != nil || firing.FirstAt == "" {
		t.Fatalf("firing row = %+v", firing)
	}
	if strings.Contains(firing.Message, "SECRET123") {
		t.Fatalf("message was not redacted: %q", firing.Message)
	}
	if firing.Trigger == nil || firing.Trigger.ClientID != "server-monitor" || firing.Trigger.User != "system" {
		t.Fatalf("trigger = %+v, want the server monitor worker", firing.Trigger)
	}
	if err := appendAlert(dir, firing); err != nil {
		t.Fatal(err)
	}

	cleared := alertRecordOf("web1", health.Alert{
		Kind: health.AlertDisk, Target: "/var", Severity: health.SeverityCritical,
		Message: "disk usage critical (recovered)", At: now, Cleared: true,
	}, now.Add(-time.Minute), now.Add(time.Second), monitorWorkerTrigger, monitorWorkerSource, redact)
	if cleared.State != "cleared" || cleared.ClearedAt == nil || cleared.FirstAt == "" {
		t.Fatalf("cleared row = %+v", cleared)
	}
	if err := appendAlert(dir, cleared); err != nil {
		t.Fatal(err)
	}

	rows, err := readAlerts(dir)
	if err != nil || len(rows) != 2 {
		t.Fatalf("readAlerts = %d rows, err %v", len(rows), err)
	}
	if rows[0].State != "firing" || rows[1].State != "cleared" {
		t.Fatalf("rows out of order: %+v", rows)
	}
	if rows[1].FirstAt != rows[0].FirstAt {
		t.Fatalf("cleared first_at = %q, want the firing one %q", rows[1].FirstAt, rows[0].FirstAt)
	}
	// The stored row carries the judgement, never the raw sample or a command.
	raw, _ := json.Marshal(rows[0])
	low := strings.ToLower(string(raw))
	for _, banned := range []string{"\"raw\"", "stdout", "stderr", "command"} {
		if strings.Contains(low, banned) {
			t.Fatalf("alert row carries %s: %s", banned, raw)
		}
	}
	for _, key := range []string{"ts", "host", "kind", "target", "severity", "value", "message", "state", "first_at", "cleared_at", "trigger", "source"} {
		if !strings.Contains(low, "\""+key+"\"") {
			t.Fatalf("alert row lacks %q: %s", key, raw)
		}
	}
}

// The worker records one row per Fresh alert only: a non-Fresh repeat is not
// stored, and the cleared row inherits the incident start.
func TestWorkerAlertsRespectFreshAndCarryFirstAt(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HUFU_MONITOR_DIR", dir)
	s, _ := configEditServer(t, `{"hosts": {"web1": {"addr": "10.0.0.1:22", "user": "u", "auth": {"type": "key", "key": "/k"}}},`+
		`"defaults": {"health": {"monitor": {"mode": "always", "save": true}}}}`)

	t0 := time.Now().Add(-2 * time.Minute)
	firstAt := map[string]time.Time{}
	s.recordWorkerAlerts("web1", []health.Alert{{
		Kind: health.AlertDisk, Target: "/", Severity: health.SeverityCritical, Value: 95,
		Message: "disk usage critical", At: t0, Fresh: true,
	}}, firstAt, t0)
	// The same condition on the next round (not Fresh: inside the cooldown).
	s.recordWorkerAlerts("web1", []health.Alert{{
		Kind: health.AlertDisk, Target: "/", Severity: health.SeverityCritical, Value: 96,
		Message: "disk usage critical", At: t0.Add(time.Second),
	}}, firstAt, t0.Add(time.Second))
	clearedAt := t0.Add(2 * time.Minute)
	s.recordWorkerAlerts("web1", []health.Alert{{
		Kind: health.AlertDisk, Target: "/", Severity: health.SeverityCritical,
		Message: "disk usage critical (recovered)", At: clearedAt, Fresh: true, Cleared: true,
	}}, firstAt, clearedAt)

	rows, err := readAlerts(alertDir(s.config().MonitorFor("web1"), "web1"))
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("rows = %d, want 2 (firing + cleared; the non-Fresh repeat is not stored)", len(rows))
	}
	if rows[0].State != "firing" || rows[1].State != "cleared" {
		t.Fatalf("states = %q/%q", rows[0].State, rows[1].State)
	}
	if rows[1].FirstAt != rows[0].FirstAt {
		t.Fatalf("cleared first_at = %q, want %q", rows[1].FirstAt, rows[0].FirstAt)
	}
}

// The webhook: 2xx is delivered silently; 4xx is final and audited once; 5xx is
// retried (3 attempts) and then audited once; min_severity and enabled are
// honoured; the URL (and the token in it) never reaches the audit trail.
func TestWebhookDeliveryRetriesAndAudit(t *testing.T) {
	oldBackoff := webhookBackoff
	webhookBackoff = []time.Duration{time.Millisecond, time.Millisecond}
	t.Cleanup(func() { webhookBackoff = oldBackoff })

	type result struct {
		status int
		calls  atomic.Int64
		body   []byte
	}
	var mu sync.Mutex
	var res *result
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		res.calls.Add(1)
		mu.Lock()
		res.body = b
		mu.Unlock()
		w.WriteHeader(res.status)
	}))
	defer srv.Close()

	doc := func(minSev string) string {
		return `{"hosts": {"web1": {"addr": "10.0.0.1:22", "user": "u", "auth": {"type": "key", "key": "/k"}}},` +
			`"notify": {"webhook": {"url": "` + srv.URL + `/hook?token=SECRET123", "enabled": true, "min_severity": "` + minSev + `"}}}`
	}
	al := health.Alert{Kind: health.AlertDisk, Target: "/", Severity: health.SeverityWarning, Value: 91, Message: "disk usage warning"}

	// 200: delivered once, no audit row.
	res = &result{status: 200}
	s, _ := configEditServer(t, doc("warning"))
	s.deliverWebhook("web1", al, time.Now())
	if res.calls.Load() != 1 {
		t.Fatalf("2xx calls = %d, want 1", res.calls.Load())
	}
	if n := countAuditOp(t, s, "notify"); n != 0 {
		t.Fatalf("2xx wrote %d audit rows, want 0", n)
	}
	// Payload: the fixed fields, no raw sample.
	var p map[string]any
	if err := json.Unmarshal(res.body, &p); err != nil {
		t.Fatalf("payload: %v", err)
	}
	for _, k := range []string{"host", "kind", "target", "severity", "value", "message", "at", "cleared"} {
		if _, ok := p[k]; !ok {
			t.Fatalf("payload lacks %q: %s", k, res.body)
		}
	}

	// 400: no retry, exactly one audit row, and the URL/token is not in it.
	res = &result{status: 400}
	s400, _ := configEditServer(t, doc("warning"))
	s400.deliverWebhook("web1", al, time.Now())
	if res.calls.Load() != 1 {
		t.Fatalf("4xx calls = %d, want 1 (no retry)", res.calls.Load())
	}
	row := lastAuditRow(t, s400)
	if row["op"] != "notify" || row["tool"] != "webhook" || row["actor"] != "system" || row["source"] != "server" {
		t.Fatalf("audit row = %v", row)
	}
	if row["error_code"] != "notify_failed" {
		t.Fatalf("error_code = %v, want notify_failed", row["error_code"])
	}
	detail, _ := row["detail"].(string)
	if strings.Contains(detail, "SECRET123") || strings.Contains(detail, srv.URL) {
		t.Fatalf("the audit row leaked the webhook URL: %q", detail)
	}
	if strings.Contains(strings.ToLower(row["error_code"].(string)), "400") {
		t.Fatal("error_code must be notify_failed")
	}

	// 500: three attempts, one audit row.
	res = &result{status: 500}
	s500, _ := configEditServer(t, doc("warning"))
	s500.deliverWebhook("web1", al, time.Now())
	if res.calls.Load() != 3 {
		t.Fatalf("5xx calls = %d, want 3 attempts", res.calls.Load())
	}
	if n := countAuditOp(t, s500, "notify"); n != 1 {
		t.Fatalf("5xx gave up with %d audit rows, want 1", n)
	}

	// min_severity=critical does not send a warning.
	res = &result{status: 200}
	scrit, _ := configEditServer(t, doc("critical"))
	scrit.deliverWebhook("web1", al, time.Now())
	if res.calls.Load() != 0 {
		t.Fatalf("a warning was sent to a critical-only webhook (%d calls)", res.calls.Load())
	}

	// The URL is a secret: masked in Redacted(), scrubbed from logs/audit.
	cfg := scrit.config()
	if got := cfg.Redacted().Notify.Webhook.URL; got != "***" {
		t.Fatalf("redacted webhook url = %q, want ***", got)
	}
	found := false
	for _, sec := range cfg.Secrets() {
		if strings.Contains(sec, "SECRET123") {
			found = true
		}
	}
	if !found {
		t.Fatal("the literal webhook url is not in Secrets()")
	}
}

// alerts_query filters by host / severity / state / time and caps at limit.
func TestAlertsQueryFilters(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HUFU_MONITOR_DIR", dir)
	doc := `{"hosts": {` +
		`"web1": {"addr": "10.0.0.1:22", "user": "u", "auth": {"type": "key", "key": "/k"}},` +
		`"web2": {"addr": "10.0.0.2:22", "user": "u", "auth": {"type": "key", "key": "/k"}}}}`
	s, _ := configEditServer(t, doc)

	base := time.Now().Add(-time.Hour).UTC()
	add := func(host, kind string, sev string, state string, at time.Time, msg string) {
		al := health.Alert{Kind: kind, Target: "/", Severity: sev, Value: 91, Message: msg, At: at, Fresh: true, Cleared: state == "cleared"}
		rec := alertRecordOf(host, al, at, at, monitorWorkerTrigger, monitorWorkerSource, nil)
		if err := appendAlert(alertDir(s.config().MonitorFor(host), host), rec); err != nil {
			t.Fatal(err)
		}
	}
	add("web1", health.AlertDisk, health.SeverityCritical, "firing", base, "disk critical")
	add("web1", health.AlertMemory, health.SeverityWarning, "firing", base.Add(time.Minute), "memory warning")
	add("web1", health.AlertDisk, health.SeverityCritical, "cleared", base.Add(2*time.Minute), "disk recovered")
	add("web2", health.AlertService, health.SeverityCritical, "firing", base.Add(3*time.Minute), "sshd down")

	// All hosts.
	resp := s.handleAlertsQuery(proto.Request{Op: proto.OpAlertsQuery, Severity: "", State: ""})
	if !resp.OK || len(resp.Alerts) != 4 {
		t.Fatalf("all alerts = %d (%+v)", len(resp.Alerts), resp.Error)
	}
	if resp.Alerts[0].TS > resp.Alerts[3].TS {
		t.Fatalf("rows not oldest first: %+v", resp.Alerts)
	}
	// One host.
	resp = s.handleAlertsQuery(proto.Request{Op: proto.OpAlertsQuery, Host: "web1"})
	if len(resp.Alerts) != 3 {
		t.Fatalf("web1 alerts = %d, want 3", len(resp.Alerts))
	}
	// State filter.
	resp = s.handleAlertsQuery(proto.Request{Op: proto.OpAlertsQuery, State: "cleared"})
	if len(resp.Alerts) != 1 || resp.Alerts[0].State != "cleared" {
		t.Fatalf("cleared filter = %+v", resp.Alerts)
	}
	// Severity filter.
	resp = s.handleAlertsQuery(proto.Request{Op: proto.OpAlertsQuery, Severity: health.SeverityWarning})
	if len(resp.Alerts) != 1 || resp.Alerts[0].Severity != health.SeverityWarning {
		t.Fatalf("warning filter = %+v", resp.Alerts)
	}
	// Time filter + limit (newest win).
	resp = s.handleAlertsQuery(proto.Request{Op: proto.OpAlertsQuery, SinceS: base.Add(90 * time.Second).Unix()})
	if len(resp.Alerts) != 2 {
		t.Fatalf("since filter = %d rows, want 2", len(resp.Alerts))
	}
	resp = s.handleAlertsQuery(proto.Request{Op: proto.OpAlertsQuery, Limit: 2})
	if len(resp.Alerts) != 2 {
		t.Fatalf("limit = %d rows, want 2", len(resp.Alerts))
	}
	// Bad filters and an unknown host.
	if r := s.handleAlertsQuery(proto.Request{Op: proto.OpAlertsQuery, State: "weird"}); r.Error == nil || r.Error.Code != proto.ErrUsage {
		t.Fatalf("bad state filter = %+v", r.Error)
	}
	if r := s.handleAlertsQuery(proto.Request{Op: proto.OpAlertsQuery, Host: "nope"}); r.Error == nil || r.Error.Code != proto.ErrUnknownHost {
		t.Fatalf("unknown host = %+v", r.Error)
	}
}

// retain_days prunes raw shards and alert files of older days and keeps today's.
func TestPruneHostMonitorByRetainDays(t *testing.T) {
	root := t.TempDir()
	dir := alertDir(config.ResolvedMonitor{Dir: root}, "web1")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	oldDay := now.AddDate(0, 0, -10).Format("2006-01-02")
	today := now.Format("2006-01-02")
	for _, name := range []string{
		"raw-" + oldDay + ".123.jsonl.gz",
		"alerts-" + oldDay + ".jsonl.gz",
		"raw-" + today + ".123.jsonl.gz",
		"alerts-" + today + ".jsonl.gz",
		"meta.json",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	s := &Server{log: log.New(io.Discard, "", 0)}
	if n := s.pruneHostMonitor(root, "web1", 3, now); n != 2 {
		t.Fatalf("pruned %d files, want 2 (the old raw and alert shards)", n)
	}
	left, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(left))
	for _, e := range left {
		names = append(names, e.Name())
	}
	for _, want := range []string{"raw-" + today + ".123.jsonl.gz", "alerts-" + today + ".jsonl.gz", "meta.json"} {
		found := false
		for _, n := range names {
			if n == want {
				found = true
			}
		}
		if !found {
			t.Fatalf("%s was pruned: %v", want, names)
		}
	}
	// retain_days = 0 prunes nothing.
	if n := s.pruneHostMonitor(root, "web1", 0, now); n != 0 {
		t.Fatalf("retain_days=0 pruned %d files", n)
	}
}

// countAuditOp counts the audit rows with the given op.
func countAuditOp(t *testing.T, s *Server, op string) int {
	t.Helper()
	rows := readAuditRows(t, s)
	n := 0
	for _, row := range rows {
		if row["op"] == op {
			n++
		}
	}
	return n
}

func lastAuditRow(t *testing.T, s *Server) map[string]any {
	t.Helper()
	rows := readAuditRows(t, s)
	if len(rows) == 0 {
		t.Fatal("no audit rows")
	}
	return rows[len(rows)-1]
}

func readAuditRows(t *testing.T, s *Server) []map[string]any {
	t.Helper()
	if s.audit == nil || s.audit.path == "" {
		t.Fatal("server has no audit log")
	}
	data, err := os.ReadFile(s.audit.path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		t.Fatal(err)
	}
	var out []map[string]any
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var row map[string]any
		if json.Unmarshal([]byte(line), &row) == nil {
			out = append(out, row)
		}
	}
	return out
}
