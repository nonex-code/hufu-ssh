package daemon

import (
	"context"
	"fmt"
	"log"
	"strconv"
	"strings"
)

// Structured log levels. The daemon writes key=value records so an operator
// can grep or stream them without parsing prose:
//
//	level=info module=daemon req=8f3a1c2d9e0b msg="request" op="exec" ...
const (
	logDebug = "debug"
	logInfo  = "info"
	logWarn  = "warn"
	logError = "error"
)

// logEvent writes one structured line. msg is quoted so spaces stay readable;
// every key/value pair is appended as key="value". A request id, when present,
// lets one model turn or CLI call be followed across log lines.
func logEvent(lg *log.Logger, level, module, requestID, msg string, kv ...any) {
	if lg == nil {
		return
	}
	var b strings.Builder
	b.WriteString("level=")
	b.WriteString(level)
	b.WriteString(" module=")
	if module == "" {
		module = "daemon"
	}
	b.WriteString(quoteField(module))
	if requestID != "" {
		b.WriteString(" req=")
		b.WriteString(quoteField(requestID))
	}
	b.WriteString(" msg=")
	b.WriteString(strconv.Quote(msg))
	for i := 0; i+1 < len(kv); i += 2 {
		key := logKey(fmt.Sprint(kv[i]))
		if key == "" {
			continue
		}
		b.WriteString(" ")
		b.WriteString(key)
		b.WriteString("=")
		b.WriteString(strconv.Quote(fmt.Sprint(kv[i+1])))
	}
	lg.Print(b.String())
}

// serverLogEvent is logEvent with the server's secret scrubber applied to every
// value. A command, path or remote error must never reach the log verbatim.
func (s *Server) serverLogEvent(level, module, requestID, msg string, kv ...any) {
	if s == nil || s.log == nil {
		return
	}
	clean := make([]any, len(kv))
	copy(clean, kv)
	for i := 1; i < len(clean); i += 2 {
		clean[i] = s.redact(fmt.Sprint(clean[i]))
	}
	logEvent(s.log, level, module, requestID, s.redact(msg), clean...)
}

func logKey(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '-', r == '.':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	return b.String()
}

func quoteField(s string) string {
	if s == "" {
		return `""`
	}
	if strings.IndexFunc(s, func(r rune) bool {
		return r == ' ' || r == '=' || r == '"' || r == '\t' || r == '\n'
	}) < 0 {
		return s
	}
	return strconv.Quote(s)
}

type requestIDContextKey struct{}

func withRequestID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, requestIDContextKey{}, id)
}

func requestIDFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	id, _ := ctx.Value(requestIDContextKey{}).(string)
	return id
}
